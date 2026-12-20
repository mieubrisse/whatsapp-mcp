package draft

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"go.uber.org/zap"
)

// Submit queues a message and returns at once with its status, queued. The
// worker sends it when its turn comes and every check passes. A message that
// can never be sent (an empty text, no such chat, a name that cannot identify
// the chat) is refused here and nothing is queued.
func (q *Queue) Submit(ctx context.Context, chatID int64, text string) (Status, error) {
	s, err := q.sender()
	if err != nil {
		return Status{}, err
	}
	chat, err := s.Check(ctx, chatID, text)
	if err != nil {
		return Status{}, err
	}
	q.pending.Store(true)
	q.sample()
	id, err := q.insert(ctx, &chat, text)
	if err != nil {
		return Status{}, err
	}
	zap.L().Info("message queued", zap.Int64("message_id", id), zap.Int64("chat_id", chat.ID))
	select {
	case q.wake <- struct{}{}:
	default:
	}
	return q.Status(ctx, id)
}

// Update changes the text of a message that is still queued; it keeps its
// place in the queue. Once sending has started, or the message is finished,
// it is refused and nothing changes. The write applies only while the message
// is queued, and a send attempt marks it sending before it reads the text, so
// an update can never change text being sent.
func (q *Queue) Update(ctx context.Context, id int64, text string) (Status, error) {
	if strings.TrimSpace(text) == "" {
		return Status{}, errors.New("nothing to send: the text is empty; to withdraw a message, use cancel_message")
	}
	res, err := q.db.ExecContext(ctx, `UPDATE messages SET text = ? WHERE id = ? AND state = ?`, text, id, StateQueued)
	if err != nil {
		return Status{}, fmt.Errorf("update message %d: %w", id, err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return Status{}, errors.Join(err, q.notQueued(ctx, id, "changed"))
	}
	zap.L().Info("message updated", zap.Int64("message_id", id))
	return q.Status(ctx, id)
}

// Cancel withdraws a message that is still queued, so it is never sent. Once
// sending has started, or the message is finished, it is refused and nothing
// changes.
func (q *Queue) Cancel(ctx context.Context, id int64) (Status, error) {
	res, err := q.db.ExecContext(ctx, `UPDATE messages SET state = ?, reason = ?, resolved_at = ? WHERE id = ? AND state = ?`,
		StateCanceled, reasonCanceled, millis(q.now()), id, StateQueued)
	if err != nil {
		return Status{}, fmt.Errorf("cancel message %d: %w", id, err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return Status{}, errors.Join(err, q.notQueued(ctx, id, "canceled"))
	}
	zap.L().Info("message resolved", zap.Int64("message_id", id), zap.String("state", string(StateCanceled)))
	return q.Status(ctx, id)
}

// notQueued explains why message id, no longer queued, was not changed.
func (q *Queue) notQueued(ctx context.Context, id int64, what string) error {
	e, err := q.get(ctx, id)
	if err != nil {
		return err
	}
	if e.state == StateSending {
		return fmt.Errorf("message %d is being sent now, so it can no longer be %s; check it with message_status", id, what)
	}
	return fmt.Errorf("message %d is %s, so it can no longer be %s; queue a new one with send_message if one is "+
		"still wanted", id, e.state, what)
}

// Status returns message id's status, with the check-back hint while pending.
func (q *Queue) Status(ctx context.Context, id int64) (Status, error) {
	e, err := q.get(ctx, id)
	if err != nil {
		return Status{}, err
	}
	return q.status(e), nil
}

// List returns every pending message and every message finished in the last
// recentResolved, oldest first.
func (q *Queue) List(ctx context.Context) ([]Status, error) {
	entries, err := q.list(ctx, `state IN (?, ?) OR resolved_at >= ?`,
		StateQueued, StateSending, millis(q.now().Add(-recentResolved)))
	if err != nil {
		return nil, err
	}
	out := make([]Status, 0, len(entries))
	for i := range entries {
		out = append(out, q.status(&entries[i]))
	}
	return out, nil
}
