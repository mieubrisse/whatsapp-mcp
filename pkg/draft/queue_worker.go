package draft

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.uber.org/zap"
)

// Run works the queue every queueTick until ctx ends.
func (q *Queue) Run(ctx context.Context) {
	t := time.NewTicker(queueTick)
	defer t.Stop()
	for {
		q.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Tick samples whether WhatsApp is in use, then, if any draft is pending and
// no other process is placing one: fails drafts a stopped server left
// mid-placement, expires stale ones, resolves placed drafts whose outcome
// shows, empties the boxes of canceled drafts, and places what it can of the
// rest, oldest first, one chat's drafts strictly in order.
func (q *Queue) Tick(ctx context.Context) {
	if err := q.tick(ctx); err != nil && ctx.Err() == nil {
		zap.L().Warn("draft queue", zap.Error(err))
	}
}

func (q *Queue) tick(ctx context.Context) error {
	if _, err := q.db.ExecContext(ctx, `DELETE FROM drafts WHERE resolved_at > 0 AND resolved_at < ? AND clear_pending = 0`,
		millis(q.now().Add(-keepResolved))); err != nil {
		return fmt.Errorf("prune finished drafts: %w", err)
	}
	var pending int
	if err := q.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM drafts WHERE state IN (?, ?, ?) OR clear_pending = 1`,
		StateQueued, statePlacing, StatePlaced).Scan(&pending); err != nil {
		return fmt.Errorf("count pending drafts: %w", err)
	}
	if pending > 0 || q.sampleDue() {
		q.sample()
	}
	if pending == 0 {
		return nil
	}
	// Before the lock: in HTTP mode the first open of WhatsApp's data can
	// wait on a macOS permission prompt, which must not hold up other processes.
	d, err := q.drafter()
	if err != nil {
		return nil // WhatsApp's data cannot be read yet; the tools say why
	}
	unlock, err := acquire(ctx, q.lockPath, 0, q.env.PollEvery, "draft placement")
	if errors.Is(err, ErrBusy) {
		return nil // another process (or an assistant's call) is at it
	}
	if err != nil {
		return err
	}
	defer unlock()
	if err := q.recoverPlacing(ctx); err != nil {
		return err
	}
	if err := q.expire(ctx); err != nil {
		return err
	}
	if err := q.resolvePlaced(ctx, d); err != nil {
		return err
	}
	if err := q.clearCanceled(ctx, d); err != nil {
		return err
	}
	return q.placeQueued(ctx, d)
}

// recoverPlacing fails every draft left mid-placement. Called with the queue
// lock held, when no placement can be under way, so any such draft belongs to
// a server that stopped mid-draft: its text may be in a message box, so it is
// never placed again.
func (q *Queue) recoverPlacing(ctx context.Context) error {
	entries, err := q.list(ctx, `state = ?`, statePlacing)
	if err != nil {
		return err
	}
	for i := range entries {
		if err := q.fail(ctx, &entries[i], "the server stopped while placing this draft, so the text may be in the chat's "+
			"message box: ask the user to check the chat before sending anything"); err != nil {
			return err
		}
	}
	return nil
}

// expire ends drafts queued for longer than queuedExpiry, drafts placed for
// longer than placedExpiry with no outcome, and gives up emptying the box of a
// draft canceled more than queuedExpiry ago.
func (q *Queue) expire(ctx context.Context) error {
	now := q.now()
	entries, err := q.list(ctx, `(state = ? AND queued_at < ?) OR (state = ? AND placed_at < ?)`,
		StateQueued, millis(now.Add(-queuedExpiry)), StatePlaced, millis(now.Add(-placedExpiry)))
	if err != nil {
		return err
	}
	for i := range entries {
		e := &entries[i]
		var reason string
		switch {
		case e.state == StatePlaced:
			reason = fmt.Sprintf("no outcome seen within %s of placing it; it may still be in the message box", placedExpiry)
		case e.placedText != "":
			reason = fmt.Sprintf("the update was not placed within %s; the earlier text may still be in the message box",
				queuedExpiry)
		default:
			reason = fmt.Sprintf("not placed within %s; queue it again if it is still wanted", queuedExpiry)
		}
		if err := q.resolve(ctx, e, StateExpired, reason); err != nil {
			return err
		}
	}
	_, err = q.db.ExecContext(ctx, `UPDATE drafts SET clear_pending = 0,
		reason = 'canceled; the message box could not be emptied within a day, so it was left alone'
		WHERE clear_pending = 1 AND resolved_at < ?`, millis(now.Add(-queuedExpiry)))
	return err
}

// resolvePlaced looks for each placed draft's outcome in WhatsApp's database
// and, for the box, its live message box when the chat is open:
//   - a message the user sent after placing it, with the draft's text: sent;
//   - otherwise, once the box has read empty for emptyFor: sent_edited if the
//     user sent anything in the chat since, cleared if not.
func (q *Queue) resolvePlaced(ctx context.Context, d *Drafter) error {
	entries, err := q.list(ctx, `state = ?`, StatePlaced)
	if err != nil {
		return err
	}
	for i := range entries {
		if err := q.watch(ctx, d, &entries[i]); err != nil {
			return err
		}
	}
	return nil
}

func (q *Queue) watch(ctx context.Context, d *Drafter, e *entry) error {
	sent, err := d.chats.OutgoingTexts(ctx, e.chatID, e.baseline)
	if err != nil {
		return fmt.Errorf("read chat %d's sent messages: %w", e.chatID, err)
	}
	for _, s := range sent {
		if sameText(s, e.placedText) {
			return q.resolve(ctx, e, StateSent, "")
		}
	}
	box, known := d.boxText(ctx, e.chatID, e.chatName)
	switch {
	case !known:
		return nil
	case box != "":
		if e.emptySince.IsZero() {
			return nil
		}
		_, err := q.db.ExecContext(ctx, `UPDATE drafts SET empty_since = 0 WHERE id = ?`, e.id)
		return err
	case e.emptySince.IsZero():
		_, err := q.db.ExecContext(ctx, `UPDATE drafts SET empty_since = ? WHERE id = ?`, millis(q.now()), e.id)
		return err
	case q.now().Sub(e.emptySince) < emptyFor:
		return nil
	case len(sent) > 0:
		return q.resolve(ctx, e, StateSentEdited, "")
	default:
		return q.resolve(ctx, e, StateCleared, "")
	}
}

// clearCanceled empties the boxes of canceled drafts still holding this
// server's text, while the user is not using WhatsApp.
func (q *Queue) clearCanceled(ctx context.Context, d *Drafter) error {
	entries, err := q.list(ctx, `state = ? AND clear_pending = 1`, StateCanceled)
	if err != nil {
		return err
	}
	for i := range entries {
		if q.env.notInUse() != nil || ctx.Err() != nil {
			return nil
		}
		if err := q.clearBox(ctx, d, &entries[i]); err != nil {
			return err
		}
	}
	return nil
}

// placeQueued tries the oldest queued draft of each chat that has no draft
// placed, oldest first, until one finds WhatsApp in use. A draft that waits
// only because it would open another chat (mayNavigate) is passed over.
func (q *Queue) placeQueued(ctx context.Context, d *Drafter) error {
	held, err := q.list(ctx, `state IN (?, ?) OR clear_pending = 1`, StatePlaced, statePlacing)
	if err != nil {
		return err
	}
	busy := map[int64]bool{}
	for i := range held {
		busy[held[i].chatID] = true
	}
	queued, err := q.list(ctx, `state = ?`, StateQueued)
	if err != nil {
		return err
	}
	for i := range queued {
		e := &queued[i]
		if busy[e.chatID] {
			if err := q.setReason(ctx, e.id, reasonEarlier); err != nil {
				return err
			}
			continue
		}
		busy[e.chatID] = true
		if err := q.env.notInUse(); err != nil {
			return q.setReason(ctx, e.id, reasonInUse)
		}
		err := q.attempt(ctx, d, e, false)
		// A draft that waits only to open another chat does not hold up one
		// for the chat already open; one that finds the user in WhatsApp does.
		if ctx.Err() != nil || (errors.Is(err, ErrInUse) && !errors.Is(err, errNavigationWaits)) {
			return nil
		}
	}
	return nil
}
