package draft

import (
	"context"
	"errors"
	"fmt"

	"go.uber.org/zap"
)

// Submit queues a draft and, unless an earlier draft for the same chat is
// still pending, tries to place it at once. It returns the draft's status:
// placed, or queued when it must wait for the user to stop using WhatsApp,
// for a message box to empty, or for another draft. Any other refusal is
// returned as an error, as Drafter.Draft returns it, and nothing is queued.
func (q *Queue) Submit(ctx context.Context, chatID int64, text string) (Status, error) {
	d, err := q.drafter()
	if err != nil {
		return Status{}, err
	}
	chat, err := d.check(ctx, chatID, text)
	if err != nil {
		return Status{}, err
	}
	q.sample()
	id, err := q.insert(ctx, &chat, text)
	if err != nil {
		return Status{}, err
	}
	zap.L().Info("draft queued", zap.Int64("draft_id", id), zap.Int64("chat_id", chat.ID))
	unlock, err := acquire(ctx, q.lockPath, q.lockWait, q.env.PollEvery, "draft placement")
	switch {
	case errors.Is(err, ErrBusy):
		if err := q.setReason(ctx, id, reasonBusy); err != nil {
			return Status{}, err
		}
		return q.Status(ctx, id)
	case err != nil:
		// Only a row still queued is ours to withdraw: without the lock, a
		// worker may already have picked it up.
		return Status{}, errors.Join(err, q.remove(id, StateQueued))
	}
	defer unlock()
	e, err := q.get(ctx, id)
	if err != nil {
		return Status{}, err
	}
	if e.state == StateQueued {
		earlier, err := q.earlierPending(ctx, e)
		if err != nil {
			return Status{}, err
		}
		if earlier {
			if err := q.setReason(ctx, id, reasonEarlier); err != nil {
				return Status{}, err
			}
		} else if err := q.attempt(ctx, d, e, true); err != nil && !waitsAtCall(err) {
			// Refused as drafting always has: nothing is queued. A draft that
			// may have been set (ErrUnverified) keeps its row, so it can be
			// traced.
			if errors.Is(err, ErrUnverified) {
				return Status{}, err
			}
			return Status{}, errors.Join(err, q.remove(id, StateQueued, StateFailed))
		}
	}
	return q.Status(ctx, id)
}

// Update changes a draft's text. A queued draft keeps its place in the queue.
// A placed draft has its text replaced in the message box, through the same
// checks as placing it, but only while the box (or the chat's saved draft)
// still holds exactly the text this server placed; if the user is using
// WhatsApp, the replacement is queued. Anything else is refused: text the
// user wrote is never overwritten, and a finished draft cannot change.
func (q *Queue) Update(ctx context.Context, id int64, text string) (Status, error) {
	if text == "" {
		return Status{}, errors.New("nothing to draft: the text is empty; to withdraw a draft, use cancel_draft")
	}
	d, derr := q.drafter() // before the lock: opening the store can wait on a permission prompt
	unlock, err := acquire(ctx, q.lockPath, q.lockWait, q.env.PollEvery, "draft placement")
	if errors.Is(err, ErrBusy) {
		return q.updateUnlocked(ctx, id, text)
	}
	if err != nil {
		return Status{}, err
	}
	defer unlock()
	e, err := q.get(ctx, id)
	if err != nil {
		return Status{}, err
	}
	if e.state != StatePlaced {
		return q.updateNotPlaced(ctx, e, text)
	}
	if derr != nil {
		return Status{}, derr
	}
	if sent, err := q.sentAlready(ctx, d, e); err != nil || sent {
		return Status{}, errors.Join(err, fmt.Errorf("draft %d was already sent, so it can no longer be changed; "+
			"create a new draft with draft_message if one is still wanted", id))
	}
	now := q.now()
	if _, err := q.db.ExecContext(ctx, `UPDATE drafts SET state = ?, text = ?, queued_at = ?, attempts = 0, reason = '' WHERE id = ?`,
		StateQueued, text, millis(now), id); err != nil {
		return Status{}, fmt.Errorf("update draft %d: %w", id, err)
	}
	e.state, e.text, e.queuedAt, e.attempts = StateQueued, text, now, 0
	zap.L().Info("draft update queued", zap.Int64("draft_id", id), zap.Int64("chat_id", e.chatID))
	q.sample()
	if err := q.attempt(ctx, d, e, true); err != nil && !waitsAtCall(err) {
		// An attempt interrupted before anything was set is put back in the
		// queue and placed later: report that, not a refusal.
		if cur, gerr := q.get(context.WithoutCancel(ctx), id); gerr == nil && cur.state == StateQueued {
			return q.Status(context.WithoutCancel(ctx), id)
		}
		return Status{}, fmt.Errorf("draft %d was not changed: %w", id, err)
	}
	return q.Status(ctx, id)
}

// updateNotPlaced is Update, with the lock held, for a draft that is not
// placed: a queued draft (or a placed draft whose update is queued) has only
// the text wanted changed, and keeps its place; any other is refused.
func (q *Queue) updateNotPlaced(ctx context.Context, e *entry, text string) (Status, error) {
	switch e.state {
	case statePlacing:
		return Status{}, interrupted(e.id)
	case StateQueued:
		// Conditional: a call that found the lock busy may have canceled it
		// meanwhile (cancelUnlocked).
		res, err := q.db.ExecContext(ctx, `UPDATE drafts SET text = ? WHERE id = ? AND state = ?`, text, e.id, StateQueued)
		if err != nil {
			return Status{}, fmt.Errorf("update draft %d: %w", e.id, err)
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			cur, gerr := q.get(ctx, e.id)
			if jerr := errors.Join(err, gerr); jerr != nil {
				return Status{}, jerr
			}
			return Status{}, finishedNoChange(e.id, cur.state)
		}
		zap.L().Info("draft updated", zap.Int64("draft_id", e.id), zap.String("state", string(e.state)))
		return q.Status(ctx, e.id)
	}
	return Status{}, finishedNoChange(e.id, e.state)
}

// sentAlready resolves e as sent, and reports so, if the user sent its placed
// text since it was placed.
func (q *Queue) sentAlready(ctx context.Context, d *Drafter, e *entry) (bool, error) {
	sent, err := d.chats.OutgoingTexts(ctx, e.chatID, e.baseline)
	if err != nil {
		return false, fmt.Errorf("read chat %d's sent messages: %w", e.chatID, err)
	}
	for _, s := range sent {
		if sameText(s, e.placedText) {
			return true, q.resolve(ctx, e, StateSent, "")
		}
	}
	return false, nil
}

// Cancel cancels a draft. A queued draft is never placed. A placed draft has
// its message box emptied, through the same checks as placing it, but only
// while the box (or the chat's saved draft) still holds exactly the text this
// server placed; otherwise the box is left alone and the draft is only marked
// canceled. If the user is using WhatsApp, the box is emptied later.
func (q *Queue) Cancel(ctx context.Context, id int64) (Status, error) {
	d, derr := q.drafter() // before the lock: opening the store can wait on a permission prompt
	unlock, err := acquire(ctx, q.lockPath, q.lockWait, q.env.PollEvery, "draft placement")
	if errors.Is(err, ErrBusy) {
		return q.cancelUnlocked(ctx, id)
	}
	if err != nil {
		return Status{}, err
	}
	defer unlock()
	e, err := q.get(ctx, id)
	if err != nil {
		return Status{}, err
	}
	if e.placedText == "" || (e.state != StatePlaced && e.state != StateQueued) {
		return q.cancelNotPlaced(ctx, e)
	}
	// In the message box, perhaps with an update queued.
	if derr != nil {
		return Status{}, derr
	}
	if sent, err := q.sentAlready(ctx, d, e); err != nil || sent {
		return Status{}, errors.Join(err, fmt.Errorf("draft %d was already sent, so it cannot be canceled", id))
	}
	if _, err := q.db.ExecContext(ctx, `UPDATE drafts SET clear_pending = 1 WHERE id = ?`, id); err != nil {
		return Status{}, fmt.Errorf("cancel draft %d: %w", id, err)
	}
	if err := q.resolve(ctx, e, StateCanceled, "canceled; emptying the message box"); err != nil {
		return Status{}, err
	}
	q.sample()
	if err := q.clearBox(ctx, d, e); err != nil {
		return Status{}, err
	}
	return q.Status(ctx, id)
}

// cancelNotPlaced is Cancel, with the lock held, for a draft whose text is
// in no message box: a queued draft never placed is canceled; any other is
// refused.
func (q *Queue) cancelNotPlaced(ctx context.Context, e *entry) (Status, error) {
	switch e.state {
	case statePlacing:
		return Status{}, interrupted(e.id)
	case StateQueued:
		if err := q.resolve(ctx, e, StateCanceled, reasonCanceled); err != nil {
			return Status{}, err
		}
		return q.Status(ctx, e.id)
	}
	return Status{}, notCancelable(e.id, e.state)
}

// interrupted explains a draft found mid-placement while holding the lock that
// every placement takes: the server placing it stopped, and the queue is
// about to mark it failed, so it is never set twice.
func interrupted(id int64) error {
	return fmt.Errorf("draft %d was being placed when a server stopped, so its text may be in the message box; the queue "+
		"is recovering it and marks it failed within about %.0f s. Check it with draft_status shortly; it cannot be changed "+
		"or canceled, and the user should check the chat before sending anything", id, queueTick.Seconds()*2)
}

// finishedNoChange refuses to change a draft that is finished.
func finishedNoChange(id int64, s State) error {
	return fmt.Errorf("draft %d is %s, so it can no longer be changed; create a new draft with draft_message "+
		"if one is still wanted", id, s)
}

// notCancelable refuses to cancel a draft that is finished.
func notCancelable(id int64, s State) error {
	return fmt.Errorf("draft %d is %s; only a queued or placed draft can be canceled", id, s)
}

// updateUnlocked is Update when the placement lock stayed busy: it changes
// the wanted text of a draft that is still queued, which needs no message
// box, in one conditional write. A placement marks the draft placing before
// it reads the text to place (attempt), so this can never change text being
// placed. Any other draft needs the lock: the caller is told to try again.
func (q *Queue) updateUnlocked(ctx context.Context, id int64, text string) (Status, error) {
	res, err := q.db.ExecContext(ctx, `UPDATE drafts SET text = ? WHERE id = ? AND state = ?`, text, id, StateQueued)
	if err != nil {
		return Status{}, fmt.Errorf("update draft %d: %w", id, err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return Status{}, errors.Join(err, q.busyError(ctx, id, "changed"))
	}
	zap.L().Info("draft updated", zap.Int64("draft_id", id), zap.String("state", string(StateQueued)), zap.Bool("locked", false))
	return q.Status(ctx, id)
}

// cancelUnlocked is Cancel when the placement lock stayed busy: it cancels a
// draft that is still queued and was never placed, which needs no message
// box, in one conditional write. Any other draft needs the lock.
func (q *Queue) cancelUnlocked(ctx context.Context, id int64) (Status, error) {
	res, err := q.db.ExecContext(ctx, `UPDATE drafts SET state = ?, reason = ?, resolved_at = ?
		WHERE id = ? AND state = ? AND placed_text = ''`, StateCanceled, reasonCanceled, millis(q.now()), id, StateQueued)
	if err != nil {
		return Status{}, fmt.Errorf("cancel draft %d: %w", id, err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return Status{}, errors.Join(err, q.busyError(ctx, id, "canceled"))
	}
	zap.L().Info("draft resolved", zap.Int64("draft_id", id), zap.String("state", string(StateCanceled)), zap.Bool("locked", false))
	return q.Status(ctx, id)
}

// busyError says why draft id was not changed while another placement held
// the lock: it is finished, or changing it needs the message box.
func (q *Queue) busyError(ctx context.Context, id int64, what string) error {
	e, err := q.get(ctx, id)
	if err != nil {
		return err
	}
	switch e.state {
	case StateQueued, statePlacing, StatePlaced:
	default:
		if what == "canceled" {
			return notCancelable(id, e.state)
		}
		return finishedNoChange(id, e.state)
	}
	retry := int(retryAfter(q.lockWait).Seconds())
	return mark(ErrBusy, fmt.Errorf("draft %d was not %s: it is in, or being put in, the message box, and another draft "+
		"placement has been in progress for over %s. Nothing changed; try again in %d s (retry_after_s: %d)",
		id, what, q.lockWait, retry, retry))
}

// clearBox empties the message box of e, a canceled draft, if it still holds
// exactly the text this server placed, and records what happened. While that
// must wait, the box stays to be emptied by the worker.
func (q *Queue) clearBox(ctx context.Context, d *Drafter, e *entry) error {
	_, err := d.Replace(ctx, e.chatID, e.placedText, "")
	reason, pending := "", false
	switch {
	case err == nil:
		reason = reasonCleared
		zap.L().Info("draft box emptied", zap.Int64("draft_id", e.id), zap.Int64("chat_id", e.chatID))
	case errors.Is(err, ErrUnverified):
		reason = "canceled, but emptying the message box did not verify, so it is not tried again: ask the user to check " +
			"the chat before sending anything. " + err.Error()
	case waitsInWorker(err) || ctx.Err() != nil:
		reason, pending = "canceled; the server empties the message box once it safely can ("+waitReason(err)+")", true
	case errors.Is(err, ErrNotOurs):
		reason = reasonNotOurs
	default:
		reason = "canceled; the message box was left alone: " + err.Error()
	}
	_, uerr := q.db.ExecContext(context.WithoutCancel(ctx), `UPDATE drafts SET reason = ?, clear_pending = ? WHERE id = ?`,
		reason, pending, e.id)
	return uerr
}

// attempt places e, which must be queued, with the queue lock held, and records
// the result. It returns the Drafter's error, nil once placed. A draft that may
// have been set (ErrUnverified) always fails: it is never set twice. atCall is
// true when an assistant's call is waiting on the result.
func (q *Queue) attempt(ctx context.Context, d *Drafter, e *entry, atCall bool) error {
	baseline, err := d.chats.LatestMessageID(ctx, e.chatID)
	if err != nil {
		// Without a baseline the outcome cannot be watched; try again later.
		werr := mark(ErrBusy, fmt.Errorf("read chat %d's newest message: %w", e.chatID, err))
		return errors.Join(werr, q.setReason(ctx, e.id, "waiting to read the chat: "+err.Error()))
	}
	// Only a draft still queued is placed. Update and Cancel may change a
	// queued draft without the lock (updateUnlocked, cancelUnlocked), so the
	// text is read only once the draft is marked placing, when nothing else
	// writes it.
	res, err := q.db.ExecContext(ctx, `UPDATE drafts SET state = ?, reason = '' WHERE id = ? AND state = ?`,
		statePlacing, e.id, StateQueued)
	if err != nil {
		return fmt.Errorf("mark draft %d as being placed: %w", e.id, err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return err // canceled meanwhile: nothing to place
	}
	cur, err := q.get(ctx, e.id)
	if err != nil {
		return errors.Join(err, q.requeue(context.WithoutCancel(ctx), e.id, "the draft could not be read; it is tried again",
			e.attempts))
	}
	e.text, e.placedText, e.state = cur.text, cur.placedText, statePlacing
	var placeErr error
	if e.placedText != "" {
		_, placeErr = d.Replace(ctx, e.chatID, e.placedText, e.text)
	} else {
		_, placeErr = d.Draft(ctx, e.chatID, e.text)
	}
	// Record the result even if ctx has ended, so the row is never left
	// mid-placement by a request or a server that is stopping.
	if err := q.record(context.WithoutCancel(ctx), e, baseline, placeErr, atCall, ctx.Err() != nil); err != nil {
		return errors.Join(placeErr, fmt.Errorf("record draft %d's placement: %w", e.id, err))
	}
	return placeErr
}

// record stores the result of placing e.
func (q *Queue) record(ctx context.Context, e *entry, baseline int64, placeErr error, atCall, stopped bool) error {
	waits := waitsInWorker
	if atCall {
		waits = waitsAtCall
	}
	update := e.placedText != ""
	switch {
	case placeErr == nil:
		now := q.now()
		_, err := q.db.ExecContext(ctx, `UPDATE drafts SET state = ?, placed_text = text, placed_at = ?, baseline = ?,
			empty_since = 0, attempts = 0, reason = '' WHERE id = ?`, StatePlaced, millis(now), baseline, e.id)
		zap.L().Info("draft placed", zap.Int64("draft_id", e.id), zap.Int64("chat_id", e.chatID), zap.Bool("update", update),
			zap.Duration("queued_for", now.Sub(e.queuedAt)))
		return err
	case errors.Is(placeErr, ErrUnverified):
		return q.fail(ctx, e, reasonUnverified+placeErr.Error())
	case waits(placeErr):
		return q.requeue(ctx, e.id, waitReason(placeErr), e.attempts)
	case stopped:
		// Stopped before the box was set: nothing was placed, so it can be
		// tried again.
		return q.requeue(ctx, e.id, "placement was interrupted before anything was set; it is tried again", e.attempts)
	case update && (atCall || errors.Is(placeErr, ErrNotOurs) || errors.Is(placeErr, ErrCannotPlace) ||
		e.attempts+1 >= maxPlaceAttempts):
		// The earlier text stays where it is, and is watched as before.
		_, err := q.db.ExecContext(ctx, `UPDATE drafts SET state = ?, text = placed_text, reason = ? WHERE id = ?`,
			StatePlaced, reasonUpdateNot+placeErr.Error(), e.id)
		return err
	case atCall || errors.Is(placeErr, ErrCannotPlace) || e.attempts+1 >= maxPlaceAttempts:
		return q.fail(ctx, e, placeErr.Error())
	default:
		return q.requeue(ctx, e.id, fmt.Sprintf("try %d of %d failed, and it is tried again: %v",
			e.attempts+1, maxPlaceAttempts, placeErr), e.attempts+1)
	}
}

// requeue puts a draft that was being placed back in the queue.
func (q *Queue) requeue(ctx context.Context, id int64, reason string, attempts int) error {
	_, err := q.db.ExecContext(ctx, `UPDATE drafts SET state = ?, reason = ?, attempts = ? WHERE id = ?`,
		StateQueued, reason, attempts, id)
	return err
}

// fail marks e failed with reason.
func (q *Queue) fail(ctx context.Context, e *entry, reason string) error {
	return q.resolve(ctx, e, StateFailed, reason)
}

// resolve finishes e in state s and logs how long each wait took.
func (q *Queue) resolve(ctx context.Context, e *entry, s State, reason string) error {
	now := q.now()
	if _, err := q.db.ExecContext(ctx, `UPDATE drafts SET state = ?, reason = ?, resolved_at = ? WHERE id = ?`,
		s, reason, millis(now), e.id); err != nil {
		return fmt.Errorf("record draft %d's outcome: %w", e.id, err)
	}
	fields := []zap.Field{zap.Int64("draft_id", e.id), zap.Int64("chat_id", e.chatID), zap.String("state", string(s))}
	if !e.placedAt.IsZero() {
		fields = append(fields, zap.Duration("placed_for", now.Sub(e.placedAt)))
	} else {
		fields = append(fields, zap.Duration("queued_for", now.Sub(e.queuedAt)))
	}
	zap.L().Info("draft resolved", fields...)
	return nil
}

// Status returns draft id's status, with the check-back hint for a pending draft.
func (q *Queue) Status(ctx context.Context, id int64) (Status, error) {
	e, err := q.get(ctx, id)
	if err != nil {
		return Status{}, err
	}
	return q.status(e), nil
}

// List returns every pending draft and every draft finished in the last
// recentResolved, oldest first.
func (q *Queue) List(ctx context.Context) ([]Status, error) {
	entries, err := q.list(ctx, `state IN (?, ?, ?) OR resolved_at >= ?`,
		StateQueued, statePlacing, StatePlaced, millis(q.now().Add(-recentResolved)))
	if err != nil {
		return nil, err
	}
	out := make([]Status, 0, len(entries))
	for i := range entries {
		out = append(out, q.status(&entries[i]))
	}
	return out, nil
}
