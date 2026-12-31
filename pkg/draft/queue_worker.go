package draft

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"go.uber.org/zap"
)

// Run works the queue every queueTick, and as soon as a message is queued,
// until ctx ends.
func (q *Queue) Run(ctx context.Context) {
	go q.watchFront(ctx)
	t := time.NewTicker(queueTick)
	defer t.Stop()
	for {
		q.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-q.wake:
		}
	}
}

// watchFront asks which app is frontmost every frontWatchEvery while any
// message is pending, until ctx ends, so a visit to WhatsApp between two
// ticks is seen and saveSettle counts from when it really ended. Sending
// refuses until this watch has run without a break for saveSettle.
func (q *Queue) watchFront(ctx context.Context) {
	t := time.NewTicker(frontWatchEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if q.pending.Load() {
				q.env.inFront()
			}
		}
	}
}

// Tick samples whether WhatsApp is in use, then, if any message is pending and
// no other process is working the queue: fails messages a stopped server left
// mid-send before pressing, expires stale ones, confirms messages whose send
// button was pressed, and, if none is still being confirmed, makes at most one
// send attempt.
func (q *Queue) Tick(ctx context.Context) {
	if err := q.tick(ctx); err != nil && ctx.Err() == nil {
		zap.L().Warn("send queue", zap.Error(err))
	}
}

func (q *Queue) tick(ctx context.Context) error {
	if _, err := q.db.ExecContext(ctx, `DELETE FROM messages WHERE resolved_at > 0 AND resolved_at < ?`,
		millis(q.now().Add(-keepResolved))); err != nil {
		return fmt.Errorf("prune finished messages: %w", err)
	}
	var pending int
	if err := q.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM messages WHERE state IN (?, ?)`,
		StateQueued, StateSending).Scan(&pending); err != nil {
		return fmt.Errorf("count pending messages: %w", err)
	}
	q.pending.Store(pending > 0)
	if pending > 0 || q.sampleDue() {
		q.sample()
	}
	if pending == 0 {
		return nil
	}
	// Before the lock: in HTTP mode the first open of WhatsApp's data can
	// wait on a macOS permission prompt, which must not hold up other processes.
	s, err := q.sender()
	if err != nil {
		return nil // WhatsApp's data cannot be read yet; the tools say why
	}
	unlock, err := acquire(ctx, q.lockPath, 0, q.env.PollEvery, "send queue pass")
	if errors.Is(err, ErrBusy) {
		return nil // another process is at it
	}
	if err != nil {
		return err
	}
	defer unlock()
	if err := q.recoverSending(ctx); err != nil {
		return err
	}
	if err := q.expire(ctx); err != nil {
		return err
	}
	inFlight, err := q.confirm(ctx, s)
	if err != nil || inFlight {
		return err // one send at a time: the next waits for this one's outcome
	}
	return q.sendNext(ctx, s)
}

// recoverSending fails every message left sending with no press recorded.
// Called with the queue lock held, when no attempt can be under way, so any
// such message belongs to a server that stopped mid-send: its text may be in
// a message box, so it is never sent again. A message whose press was
// recorded is left to confirm, which never sends it again either.
func (q *Queue) recoverSending(ctx context.Context) error {
	entries, err := q.list(ctx, `state = ? AND pressed_at = 0`, StateSending)
	if err != nil {
		return err
	}
	for i := range entries {
		if err := q.resolve(ctx, &entries[i], StateFailed, reasonStopped); err != nil {
			return err
		}
	}
	return nil
}

// expire ends messages queued for longer than queuedExpiry.
func (q *Queue) expire(ctx context.Context) error {
	entries, err := q.list(ctx, `state = ? AND queued_at < ?`, StateQueued, millis(q.now().Add(-queuedExpiry)))
	if err != nil {
		return err
	}
	for i := range entries {
		if err := q.resolve(ctx, &entries[i], StateExpired, reasonExpired); err != nil {
			return err
		}
	}
	return nil
}

// confirm looks for each pressed message in WhatsApp's database: a message
// from the user in that chat, after the baseline, with the queued text, makes
// it sent. One not seen within confirmTimeout of the press (or of its text
// leaving the box) is unconfirmed.
// Neither is ever sent again. It reports whether any is still being confirmed.
func (q *Queue) confirm(ctx context.Context, s *Sender) (bool, error) {
	entries, err := q.list(ctx, `state = ?`, StateSending)
	if err != nil {
		return false, err
	}
	inFlight := false
	for i := range entries {
		e := &entries[i]
		sent, rerr := s.chats.OutgoingTexts(ctx, e.chatID, e.baseline)
		found := false
		for _, t := range sent {
			found = found || sameText(t, e.text)
		}
		switch {
		case found:
			err = q.resolve(ctx, e, StateSent, "")
		case q.now().Sub(e.pressedAt) >= confirmTimeout:
			reason := reasonUnconfirmed
			if rerr != nil {
				reason += fmt.Sprintf(" (the chat's messages could not be read: %v)", rerr)
			}
			err = q.resolve(ctx, e, StateUnconfirmed, reason)
		default:
			inFlight = true
		}
		if err != nil {
			return true, err
		}
	}
	return inFlight, nil
}

// pacing returns why no message may be sent yet, "" if one may: the last
// press was under minSendGap ago, or maxSendsPerHour presses were made in the
// last sendWindow. It counts every recorded press, whatever became of it.
func (q *Queue) pacing(ctx context.Context) (string, error) {
	now := q.now()
	var last, inWindow, oldest int64
	if err := q.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(pressed_at), 0),
		COUNT(CASE WHEN pressed_at > ? THEN 1 END), COALESCE(MIN(CASE WHEN pressed_at > ? THEN pressed_at END), 0)
		FROM messages WHERE pressed_at > 0`, millis(now.Add(-sendWindow)), millis(now.Add(-sendWindow))).Scan(
		&last, &inWindow, &oldest); err != nil {
		return "", fmt.Errorf("read recent sends: %w", err)
	}
	if last > 0 && now.Sub(fromMillis(last)) < minSendGap {
		return fmt.Sprintf("waiting so that sends are at least %s apart", minSendGap), nil
	}
	if inWindow >= maxSendsPerHour {
		next := fromMillis(oldest).Add(sendWindow).Sub(now).Round(time.Second)
		return fmt.Sprintf("waiting: %d messages were sent in the last hour, the most allowed; the next can go out in "+
			"about %s", inWindow, next), nil
	}
	return "", nil
}

// sendNext makes at most one send attempt: on the oldest queued message of
// the first chat whose head may go. Messages to one chat go strictly in the
// order queued. A head held up for a reason of its own chat's alone
// (onlyItsChatWaits: text in that chat's box, say) lets later messages to other
// chats go ahead; any other wait holds up the whole queue.
func (q *Queue) sendNext(ctx context.Context, s *Sender) error {
	queued, err := q.list(ctx, `state = ?`, StateQueued)
	if err != nil || len(queued) == 0 {
		return err
	}
	if wait, err := q.pacing(ctx); err != nil || wait != "" {
		return errors.Join(err, q.setReasons(ctx, queued, nil, wait))
	}
	held := map[int64]bool{}
	for i := range queued {
		e := &queued[i]
		if held[e.chatID] {
			if err := q.setReason(ctx, e.id, reasonEarlier); err != nil {
				return err
			}
			continue
		}
		held[e.chatID] = true
		err := q.attempt(ctx, s, e)
		switch {
		case ctx.Err() != nil:
			return nil
		case errors.Is(err, errGone):
			continue // canceled meanwhile
		case onlyItsChatWaits(err):
			continue
		case err != nil && waits(err):
			return q.setReasons(ctx, queued[i+1:], held, waitReason(err))
		}
		return nil // one attempt per pass
	}
	return nil
}

// setReasons sets reason on each of entries, except reasonEarlier on those
// whose chat is in held.
func (q *Queue) setReasons(ctx context.Context, entries []entry, held map[int64]bool, reason string) error {
	for i := range entries {
		r := reason
		if held[entries[i].chatID] {
			r = reasonEarlier
		}
		if err := q.setReason(ctx, entries[i].id, r); err != nil {
			return err
		}
	}
	return nil
}

// errGone: the message was no longer queued when its attempt began.
var errGone = errors.New("the message is no longer queued")

// attempt sends e, which must be queued, with the queue lock held, and records
// the result. It returns Send's error, nil once the send button is pressed.
func (q *Queue) attempt(ctx context.Context, s *Sender, e *entry) error {
	baseline, err := s.chats.LatestMessageID(ctx, e.chatID)
	if err != nil {
		// Without a baseline the send cannot be confirmed; try again later.
		werr := mark(ErrBusy, fmt.Errorf("read chat %d's newest message: %w", e.chatID, err))
		return errors.Join(werr, q.setReason(ctx, e.id, "waiting to read the chat: "+err.Error()))
	}
	// Only a message still queued is sent. Update and Cancel change a queued
	// message without the lock, so the text is read only once the message is
	// marked sending, when nothing else writes it.
	res, err := q.db.ExecContext(ctx, `UPDATE messages SET state = ?, reason = ?, baseline = ?,
		first_baseline = CASE WHEN first_baseline < 0 THEN ? ELSE first_baseline END WHERE id = ? AND state = ?`,
		StateSending, reasonSending, baseline, baseline, e.id, StateQueued)
	if err != nil {
		return fmt.Errorf("mark message %d as sending: %w", e.id, err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.Join(err, errGone)
	}
	cur, err := q.get(ctx, e.id)
	if err != nil {
		return errors.Join(err, q.requeue(context.WithoutCancel(ctx), e, "the message could not be read; it is tried again",
			e.attempts))
	}
	if found, err := q.sentEarlier(ctx, s, cur); found || err != nil {
		return err
	}
	pressed := false
	try := &sendTry{backgroundOnly: q.frontStops[cur.id] >= maxFrontStops, textTries: q.textTries[cur.id]}
	sendErr := s.sendAs(ctx, try, cur.chatID, cur.text, q.pressRecord(ctx, cur.id, &pressed))
	stoppedByUser := try.stoppedByUser(sendErr)
	switch {
	case stoppedByUser:
		q.frontStops[cur.id]++
	case try.inFront && errors.Is(sendErr, ErrNoSendButton):
		q.frontStops[cur.id] = maxFrontStops
	}
	if try.put && errors.Is(sendErr, errRemoved) && !waits(sendErr) {
		q.textTries[cur.id]++
	}
	// Record the result even if ctx has ended, so the row is never left
	// mid-send by a server that is stopping.
	if err := q.record(context.WithoutCancel(ctx), cur, sendErr, pressed, ctx.Err() != nil, stoppedByUser); err != nil {
		return errors.Join(sendErr, fmt.Errorf("record message %d's send: %w", cur.id, err))
	}
	return sendErr
}

// pressRecord records the press of message id, which must be sending, in the
// queue, and keeps pressed at whether that record stands. It works even if ctx
// has ended.
func (q *Queue) pressRecord(ctx context.Context, id int64, pressed *bool) PressRecord {
	ctx = context.WithoutCancel(ctx)
	return PressRecord{
		Record: func() error {
			res, err := q.db.ExecContext(ctx, `UPDATE messages SET pressed_at = ?
				WHERE id = ? AND state = ? AND pressed_at = 0`, millis(q.now()), id, StateSending)
			if err != nil {
				return err
			}
			if n, err := res.RowsAffected(); err != nil || n != 1 {
				return errors.Join(err, fmt.Errorf("message %d was not found sending, so the press was not recorded", id))
			}
			*pressed = true
			return nil
		},
		// Nothing was pressed after all: the message may be tried again.
		Undo: func() error {
			res, err := q.db.ExecContext(ctx, `UPDATE messages SET pressed_at = 0
				WHERE id = ? AND state = ?`, id, StateSending)
			if err != nil {
				return err
			}
			if n, err := res.RowsAffected(); err != nil || n != 1 {
				return errors.Join(err, fmt.Errorf("message %d was not found sending", id))
			}
			*pressed = false
			return nil
		},
	}
}

// sentEarlier is the backstop against sending twice across tries. A message
// tried before may have had its text in a message box, and the user may have
// sent it from there in a moment no check could catch (between the server's
// last read of the box and its emptying it). So before each later try, a
// message from the user with the text, after the baseline of the first try,
// makes cur sent, and it is not sent again. cur must be sending.
func (q *Queue) sentEarlier(ctx context.Context, s *Sender, cur *entry) (bool, error) {
	if cur.firstBaseline < 0 || cur.firstBaseline == cur.baseline {
		return false, nil // the first try, or nothing new in the chat since it
	}
	sent, err := s.chats.OutgoingTexts(ctx, cur.chatID, cur.firstBaseline)
	if err != nil {
		werr := mark(ErrBusy, fmt.Errorf("read chat %d's messages since the first try: %w", cur.chatID, err))
		return false, errors.Join(werr, q.requeue(context.WithoutCancel(ctx), cur, "waiting to read the chat: "+err.Error(),
			cur.attempts))
	}
	if !slices.ContainsFunc(sent, func(t string) bool { return sameText(t, cur.text) }) {
		return false, nil
	}
	zap.L().Warn("message found in the chat before a later try", zap.Int64("message_id", cur.id),
		zap.Int64("chat_id", cur.chatID))
	return true, q.resolve(context.WithoutCancel(ctx), cur, StateSent, reasonFound)
}

// record stores the result of sending e. pressed is whether a press record
// stands (Send takes it back only when nothing was pressed): while it does,
// the message is never tried again, whatever the error. stopped is whether the
// server is stopping, and stoppedByUser whether the user interrupted the send
// in front of them (maxFrontStops bounds those).
func (q *Queue) record(ctx context.Context, e *entry, sendErr error, pressed, stopped, stoppedByUser bool) error {
	switch {
	case sendErr == nil:
		_, err := q.db.ExecContext(ctx, `UPDATE messages SET reason = ? WHERE id = ?`, reasonConfirming, e.id)
		zap.L().Info("message send pressed", zap.Int64("message_id", e.id), zap.Int64("chat_id", e.chatID),
			zap.Duration("queued_for", q.now().Sub(e.queuedAt)))
		return err
	case errors.Is(sendErr, errLeftBox):
		// The text left the box without a press of the server's: the user may
		// have sent it. A press record stands, or is written now, so it is
		// confirmed like a press and never sent again.
		_, err := q.db.ExecContext(ctx, `UPDATE messages SET reason = ?,
			pressed_at = CASE WHEN pressed_at = 0 THEN ? ELSE pressed_at END WHERE id = ?`,
			sendErr.Error()+"; "+reasonChecking, millis(q.now()), e.id)
		zap.L().Warn("message text left the box before the press", zap.Int64("message_id", e.id),
			zap.Int64("chat_id", e.chatID))
		return err
	case errors.Is(sendErr, ErrMaybeSent):
		_, err := q.db.ExecContext(ctx, `UPDATE messages SET reason = ? WHERE id = ?`,
			sendErr.Error()+"; "+reasonConfirming, e.id)
		zap.L().Warn("message send press returned an error", zap.Int64("message_id", e.id), zap.Int64("chat_id", e.chatID))
		return err
	case errors.Is(sendErr, ErrTextLeft), errors.Is(sendErr, ErrCannotSend), pressed:
		return q.resolve(ctx, e, StateFailed, sendErr.Error())
	}
	// Nothing was pressed and no text of this server's is left in a box, so
	// the message can be tried again: a send button that did not show among
	// them, since it showed on other tries. A try counts towards
	// maxSendAttempts when it failed for a reason other than waiting, or when
	// it set the text and removed it, so the box is not written over and over.
	// One the user interrupted in front does not count: they were only there.
	attempts := e.attempts
	if !stoppedByUser && (errors.Is(sendErr, errRemoved) || (!waits(sendErr) && !stopped)) {
		attempts++
	}
	switch {
	case attempts >= maxSendAttempts:
		return q.resolve(ctx, e, StateFailed, fmt.Sprintf("gave up after %d tries: %v", attempts, sendErr))
	case waits(sendErr):
		return q.requeue(ctx, e, waitReason(sendErr), attempts)
	case stopped:
		return q.requeue(ctx, e, "the send was interrupted before anything was sent; it is tried again", attempts)
	}
	return q.requeue(ctx, e, fmt.Sprintf("try %d of %d failed, and it is tried again: %v", attempts, maxSendAttempts,
		sendErr), attempts)
}

// requeue puts a message that was being sent back in the queue.
func (q *Queue) requeue(ctx context.Context, e *entry, reason string, attempts int) error {
	_, err := q.db.ExecContext(ctx, `UPDATE messages SET state = ?, reason = ?, attempts = ? WHERE id = ? AND state = ?`,
		StateQueued, reason, attempts, e.id, StateSending)
	return err
}

// resolve finishes e in state s and logs how long it took. It never logs the
// text, the chat's name or the reason.
func (q *Queue) resolve(ctx context.Context, e *entry, s State, reason string) error {
	now := q.now()
	if _, err := q.db.ExecContext(ctx, `UPDATE messages SET state = ?, reason = ?, resolved_at = ? WHERE id = ?`,
		s, reason, millis(now), e.id); err != nil {
		return fmt.Errorf("record message %d's outcome: %w", e.id, err)
	}
	fields := []zap.Field{zap.Int64("message_id", e.id), zap.Int64("chat_id", e.chatID), zap.String("state", string(s)),
		zap.Duration("queued_for", now.Sub(e.queuedAt))}
	if !e.pressedAt.IsZero() {
		fields = append(fields, zap.Duration("pressed_for", now.Sub(e.pressedAt)))
	}
	zap.L().Info("message resolved", fields...)
	return nil
}
