package draft

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/swade1987/whatsapp-mcp/pkg/store"
)

// State is where a draft is in its life. A draft moves queued → placed →
// sent, sent_edited, cleared or expired; a queued draft can also become
// expired, canceled or failed.
type State string

const (
	// StateQueued: waiting to be placed.
	StateQueued State = "queued"
	// statePlacing: a placement is under way. It is never shown (a status
	// reads it as queued); one found when no placement can be under way means
	// the server stopped mid-draft, and the draft fails rather than risk being
	// placed twice.
	statePlacing State = "placing"
	// StatePlaced: in the chat's message box, verified, waiting for the user.
	StatePlaced State = "placed"
	// StateSent: the user sent a message with the draft's text.
	StateSent State = "sent"
	// StateSentEdited: the user sent a message with other text and the box
	// emptied, most likely an edited draft.
	StateSentEdited State = "sent_edited"
	// StateCleared: the box emptied and the user sent nothing.
	StateCleared State = "cleared"
	// StateExpired: not placed within queuedExpiry, or no outcome seen within
	// placedExpiry of being placed.
	StateExpired State = "expired"
	// StateCanceled: canceled with cancel_draft while still queued.
	StateCanceled State = "canceled"
	// StateFailed: drafting refused for a reason waiting cannot fix, or the
	// draft was set but did not verify. Reason says why.
	StateFailed State = "failed"
)

const (
	// queueTick is how often the worker looks at the queue and samples
	// whether WhatsApp is in use.
	queueTick = 5 * time.Second
	// queuedExpiry: a reply that has waited a day to be placed has probably
	// been overtaken by the conversation; the assistant can queue it again.
	queuedExpiry = 24 * time.Hour
	// placedExpiry: how long a placed draft is watched for an outcome. The
	// draft stays in the box after; only the watching stops.
	placedExpiry = 72 * time.Hour
	// emptyFor is how long a placed draft's box must keep reading empty
	// before it counts as emptied, because WhatsApp may save a chat's draft a
	// moment after the user leaves the chat.
	emptyFor = 15 * time.Second
	// recentResolved is how long a finished draft is listed by list_drafts.
	recentResolved = 24 * time.Hour
	// keepResolved is how long a finished draft is kept at all; the database
	// holds draft text, so it is not kept for ever.
	keepResolved = 7 * 24 * time.Hour
	// minRetryAfter and maxRetryAfter bound the check-back hint.
	minRetryAfter = time.Minute
	maxRetryAfter = 30 * time.Minute
)

// Why a draft is still queued.
const (
	reasonInUse = "the user is using WhatsApp; the draft is placed once they are not"
	reasonBox   = "a message box holds text that may be the user's or an earlier draft (in this chat, or in the chat " +
		"open in WhatsApp); the draft is placed once it is sent or cleared"
	reasonBusy    = "another draft is being placed; this one follows"
	reasonEarlier = "waiting for an earlier draft in this chat to be sent or cleared"
	reasonPlacing = "being placed now"
)

const queueSchema = `CREATE TABLE IF NOT EXISTS drafts (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	chat_id     INTEGER NOT NULL,
	chat_name   TEXT NOT NULL,
	text        TEXT NOT NULL,
	state       TEXT NOT NULL,
	reason      TEXT NOT NULL DEFAULT '',
	queued_at   INTEGER NOT NULL,           -- Unix milliseconds
	placed_at   INTEGER NOT NULL DEFAULT 0, -- 0: not placed
	resolved_at INTEGER NOT NULL DEFAULT 0, -- 0: still pending
	baseline    INTEGER NOT NULL DEFAULT 0, -- the chat's newest message ID just before placing
	empty_since INTEGER NOT NULL DEFAULT 0  -- when a placed draft's box was first seen empty, 0 if not
)`

// queueBusyTimeout is how long a query waits for another server process's
// lock on the queue database.
const queueBusyTimeout = "5000" // milliseconds

// Status is what an assistant sees of a draft.
type Status struct {
	ID         int64
	ChatID     int64
	ChatName   string
	Text       string
	State      State
	Reason     string
	QueuedAt   time.Time
	PlacedAt   time.Time // zero until placed
	ResolvedAt time.Time // zero while pending
	// WhatsAppActiveFor is how long WhatsApp has been continuously in use
	// (frontmost, with the Mac used within the idle threshold), as this
	// process has seen it; zero when not in use. Set only for a pending draft.
	WhatsAppActiveFor time.Duration
	// RetryAfter is when to check back on a pending draft; zero once it is
	// finished.
	RetryAfter time.Duration
}

// entry is one row of the queue.
type entry struct {
	id, chatID         int64
	chatName, text     string
	state              State
	reason             string
	queuedAt, placedAt time.Time
	resolvedAt         time.Time
	baseline           int64
	emptySince         time.Time
}

// Queue holds drafts until they can be placed, places them through the same
// Drafter.Draft path (same lock, same checks), and watches each placed draft
// to learn whether the user sent it. It persists in <state dir>/drafts.sqlite,
// so it survives a restart, and several server processes can share it: one
// placement runs at a time across all of them, under draft-queue.lock.
type Queue struct {
	db       *sql.DB
	lockPath string
	env      Env
	drafter  func() (*Drafter, error)
	now      func() time.Time
	active   activity
}

// OpenQueue opens, creating if needed, the queue in stateDir. drafter returns
// the Drafter to place with; it may fail until WhatsApp's data can be read.
func OpenQueue(stateDir string, env *Env, drafter func() (*Drafter, error)) (*Queue, error) {
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, fmt.Errorf("create state dir: %w", err)
	}
	path := filepath.Join(stateDir, "drafts.sqlite")
	// SQLite creates the file with the umask's mode; create it first so it
	// is never readable by others: it holds draft text.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create draft queue: %w", err)
	}
	if err := errors.Join(f.Chmod(0o600), f.Close()); err != nil {
		return nil, fmt.Errorf("make draft queue private: %w", err)
	}
	dsn := (&url.URL{Scheme: "file", Path: path, RawQuery: "_pragma=busy_timeout(" + queueBusyTimeout + ")"}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open draft queue: %w", err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(context.Background(), queueSchema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("create draft queue: %w", err)
	}
	return &Queue{
		db:       db,
		lockPath: filepath.Join(stateDir, "draft-queue.lock"),
		env:      *env,
		drafter:  drafter,
		now:      time.Now,
	}, nil
}

// Close closes the queue's database. Stop Run first.
func (q *Queue) Close() error { return q.db.Close() }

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
	unlock, err := acquire(ctx, q.lockPath, lockWait, q.env.PollEvery, "draft placement")
	switch {
	case errors.Is(err, ErrBusy):
		if err := q.setReason(ctx, id, reasonBusy); err != nil {
			return Status{}, err
		}
		return q.Status(ctx, id)
	case err != nil:
		return Status{}, errors.Join(err, q.remove(id))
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
			err = q.setReason(ctx, id, reasonEarlier)
		} else if placeErr := q.attempt(ctx, d, e, waitsAtCall); placeErr != nil && !waitsAtCall(placeErr) {
			// Refused as drafting always has: nothing is queued.
			return Status{}, errors.Join(placeErr, q.remove(id))
		}
		if err != nil {
			return Status{}, err
		}
	}
	return q.Status(ctx, id)
}

// waitsAtCall says which refusals queue a draft when draft_message is called:
// the user using WhatsApp, text in a message box, and another draft in progress.
// Every other refusal is returned to the caller.
func waitsAtCall(err error) bool {
	return errors.Is(err, ErrInUse) || errors.Is(err, ErrBoxHasText) || errors.Is(err, ErrBusy)
}

// waitsInWorker says which refusals keep a queued draft queued once the worker
// tries it. WhatsApp being out of reach also waits: the assistant was told the
// draft is queued, and the user may simply have quit WhatsApp for a while.
func waitsInWorker(err error) bool {
	return waitsAtCall(err) || errors.Is(err, ErrUnavailable)
}

// waitReason is the reason shown for a draft that waits after err.
func waitReason(err error) string {
	switch {
	case errors.Is(err, ErrInUse):
		return reasonInUse
	case errors.Is(err, ErrBoxHasText):
		return reasonBox
	case errors.Is(err, ErrBusy):
		return reasonBusy
	}
	return "waiting for WhatsApp: " + err.Error()
}

// attempt places e, which must be queued, with the queue lock held, and records
// the result. It returns Draft's error, nil once placed. waits says which
// errors leave the draft queued; any other marks it failed. A draft that may
// have been set (ErrUnverified) always fails: it is never set twice.
func (q *Queue) attempt(ctx context.Context, d *Drafter, e *entry, waits func(error) bool) error {
	baseline, err := d.chats.LatestMessageID(ctx, e.chatID)
	if err != nil {
		// Without a baseline the outcome cannot be watched; try again later.
		werr := mark(ErrBusy, fmt.Errorf("read chat %d's newest message: %w", e.chatID, err))
		return errors.Join(werr, q.setReason(ctx, e.id, "waiting to read the chat: "+err.Error()))
	}
	if _, err := q.db.ExecContext(ctx, `UPDATE drafts SET state = ?, baseline = ?, reason = '' WHERE id = ?`,
		statePlacing, baseline, e.id); err != nil {
		return fmt.Errorf("mark draft %d as being placed: %w", e.id, err)
	}
	_, draftErr := d.Draft(ctx, e.chatID, e.text)
	// Record the result even if ctx has ended, so the row is never left
	// mid-placement by a request or a server that is stopping.
	rctx := context.WithoutCancel(ctx)
	now := q.now()
	switch {
	case draftErr == nil:
		_, err = q.db.ExecContext(rctx, `UPDATE drafts SET state = ?, placed_at = ?, reason = '' WHERE id = ?`,
			StatePlaced, millis(now), e.id)
		zap.L().Info("draft placed", zap.Int64("draft_id", e.id), zap.Int64("chat_id", e.chatID),
			zap.Duration("queued_for", now.Sub(e.queuedAt)))
	case errors.Is(draftErr, ErrUnverified):
		err = q.fail(rctx, e, draftErr.Error())
	case waits(draftErr):
		err = q.requeue(rctx, e.id, waitReason(draftErr))
	case ctx.Err() != nil:
		// Stopped before the box was set: nothing was placed, so it can be
		// tried again.
		err = q.requeue(rctx, e.id, "placement was interrupted before anything was set; it is tried again")
	default:
		err = q.fail(rctx, e, draftErr.Error())
	}
	if err != nil {
		return errors.Join(draftErr, fmt.Errorf("record draft %d's placement: %w", e.id, err))
	}
	return draftErr
}

// requeue puts a draft that was being placed back in the queue.
func (q *Queue) requeue(ctx context.Context, id int64, reason string) error {
	_, err := q.db.ExecContext(ctx, `UPDATE drafts SET state = ?, reason = ? WHERE id = ?`, StateQueued, reason, id)
	return err
}

// fail marks e failed with reason.
func (q *Queue) fail(ctx context.Context, e *entry, reason string) error {
	_, err := q.db.ExecContext(ctx, `UPDATE drafts SET state = ?, reason = ?, resolved_at = ? WHERE id = ?`,
		StateFailed, reason, millis(q.now()), e.id)
	if err == nil {
		zap.L().Info("draft failed", zap.Int64("draft_id", e.id), zap.Int64("chat_id", e.chatID),
			zap.Duration("queued_for", q.now().Sub(e.queuedAt)))
	}
	return err
}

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
// shows, and places what it can of the rest, oldest first, one chat's drafts
// strictly in order.
func (q *Queue) Tick(ctx context.Context) {
	q.sample()
	if err := q.tick(ctx); err != nil && ctx.Err() == nil {
		zap.L().Warn("draft queue", zap.Error(err))
	}
}

func (q *Queue) tick(ctx context.Context) error {
	if _, err := q.db.ExecContext(ctx, `DELETE FROM drafts WHERE resolved_at > 0 AND resolved_at < ?`,
		millis(q.now().Add(-keepResolved))); err != nil {
		return fmt.Errorf("prune finished drafts: %w", err)
	}
	var pending int
	if err := q.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM drafts WHERE state IN (?, ?, ?)`,
		StateQueued, statePlacing, StatePlaced).Scan(&pending); err != nil {
		return fmt.Errorf("count pending drafts: %w", err)
	}
	if pending == 0 {
		return nil
	}
	unlock, err := acquire(ctx, q.lockPath, 0, q.env.PollEvery, "draft placement")
	if errors.Is(err, ErrBusy) {
		return nil // another process (or a draft_message call) is at it
	}
	if err != nil {
		return err
	}
	defer unlock()
	d, err := q.drafter()
	if err != nil {
		return nil // WhatsApp's data cannot be read yet; the tools say why
	}
	if err := q.recoverPlacing(ctx); err != nil {
		return err
	}
	if err := q.expire(ctx); err != nil {
		return err
	}
	if err := q.resolvePlaced(ctx, d); err != nil {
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

// expire ends drafts queued for longer than queuedExpiry, or placed for longer
// than placedExpiry with no outcome.
func (q *Queue) expire(ctx context.Context) error {
	now := q.now()
	entries, err := q.list(ctx, `(state = ? AND queued_at < ?) OR (state = ? AND placed_at < ?)`,
		StateQueued, millis(now.Add(-queuedExpiry)), StatePlaced, millis(now.Add(-placedExpiry)))
	if err != nil {
		return err
	}
	for i := range entries {
		e := &entries[i]
		reason := fmt.Sprintf("not placed within %s; queue it again if it is still wanted", queuedExpiry)
		if e.state == StatePlaced {
			reason = fmt.Sprintf("no outcome seen within %s of placing it; it may still be in the message box", placedExpiry)
		}
		if err := q.resolve(ctx, e, StateExpired, reason); err != nil {
			return err
		}
	}
	return nil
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
		if sameText(s, e.text) {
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

// sameText compares a sent message with a draft, ignoring surrounding space
// and line-ending style.
func sameText(a, b string) bool {
	norm := func(s string) string { return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n")) }
	return norm(a) == norm(b)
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
		fields = append(fields, zap.Duration("queued_for", e.placedAt.Sub(e.queuedAt)), zap.Duration("placed_for", now.Sub(e.placedAt)))
	} else {
		fields = append(fields, zap.Duration("queued_for", now.Sub(e.queuedAt)))
	}
	zap.L().Info("draft resolved", fields...)
	return nil
}

// placeQueued tries the oldest queued draft of each chat that has no draft
// placed, oldest first, until one finds WhatsApp in use.
func (q *Queue) placeQueued(ctx context.Context, d *Drafter) error {
	placed, err := q.list(ctx, `state IN (?, ?)`, StatePlaced, statePlacing)
	if err != nil {
		return err
	}
	busy := map[int64]bool{}
	for i := range placed {
		busy[placed[i].chatID] = true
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
		err := q.attempt(ctx, d, e, waitsInWorker)
		if ctx.Err() != nil || errors.Is(err, ErrInUse) {
			return nil
		}
	}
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
	q.sample()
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

// Cancel removes a queued draft from the queue. It never touches WhatsApp: a
// draft already placed is in the message box, and only the user clears it.
func (q *Queue) Cancel(ctx context.Context, id int64) (Status, error) {
	unlock, err := acquire(ctx, q.lockPath, lockWait, q.env.PollEvery, "draft placement")
	if err != nil {
		return Status{}, err
	}
	defer unlock()
	res, err := q.db.ExecContext(ctx, `UPDATE drafts SET state = ?, reason = ?, resolved_at = ? WHERE id = ? AND state = ?`,
		StateCanceled, "canceled before it was placed", millis(q.now()), id, StateQueued)
	if err != nil {
		return Status{}, fmt.Errorf("cancel draft %d: %w", id, err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		e, gerr := q.get(ctx, id)
		switch {
		case gerr != nil:
			return Status{}, gerr
		case e.state == StatePlaced:
			return Status{}, fmt.Errorf("draft %d is already placed in WhatsApp's message box, and cancel_draft never touches "+
				"the box; ask the user to clear it if it should not be sent", id)
		default:
			return Status{}, fmt.Errorf("draft %d is %s; only a queued draft can be canceled", id, q.status(e).State)
		}
	}
	zap.L().Info("draft canceled", zap.Int64("draft_id", id))
	return q.Status(ctx, id)
}

// status builds a Status from e. A pending draft gets the check-back hint:
// by the Copernican (Lindy) rule, a wait is likely to last about as long again
// as it already has, so the hint is the time WhatsApp has been in use or the
// draft has waited, whichever is longer, kept between minRetryAfter and
// maxRetryAfter.
func (q *Queue) status(e *entry) Status {
	s := Status{ID: e.id, ChatID: e.chatID, ChatName: e.chatName, Text: e.text, State: e.state, Reason: e.reason,
		QueuedAt: e.queuedAt, PlacedAt: e.placedAt, ResolvedAt: e.resolvedAt}
	now := q.now()
	switch e.state {
	case StateQueued, statePlacing:
		if e.state == statePlacing {
			s.State, s.Reason = StateQueued, reasonPlacing
		}
		s.WhatsAppActiveFor = q.active.activeFor(now)
		s.RetryAfter = retryAfter(max(s.WhatsAppActiveFor, now.Sub(e.queuedAt)))
	case StatePlaced:
		s.WhatsAppActiveFor = q.active.activeFor(now)
		s.RetryAfter = retryAfter(now.Sub(e.placedAt))
	}
	return s
}

// retryAfter is the check-back hint for a wait that has lasted waited.
func retryAfter(waited time.Duration) time.Duration {
	return min(max(waited, minRetryAfter), maxRetryAfter)
}

// sample records whether WhatsApp is in use now.
func (q *Queue) sample() {
	q.active.observe(errors.Is(q.env.notInUse(), ErrInUse), q.now())
}

func (q *Queue) insert(ctx context.Context, chat *store.Chat, text string) (int64, error) {
	res, err := q.db.ExecContext(ctx, `INSERT INTO drafts (chat_id, chat_name, text, state, queued_at) VALUES (?, ?, ?, ?, ?)`,
		chat.ID, chat.Name, text, StateQueued, millis(q.now()))
	if err != nil {
		return 0, fmt.Errorf("queue the draft: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("queue the draft: %w", err)
	}
	zap.L().Info("draft queued", zap.Int64("draft_id", id), zap.Int64("chat_id", chat.ID))
	return id, nil
}

// remove deletes a draft that was refused at once and so never queued.
func (q *Queue) remove(id int64) error {
	_, err := q.db.ExecContext(context.Background(), `DELETE FROM drafts WHERE id = ?`, id)
	return err
}

func (q *Queue) setReason(ctx context.Context, id int64, reason string) error {
	_, err := q.db.ExecContext(ctx, `UPDATE drafts SET reason = ? WHERE id = ?`, reason, id)
	return err
}

// earlierPending reports whether an earlier draft for e's chat is still pending.
func (q *Queue) earlierPending(ctx context.Context, e *entry) (bool, error) {
	var n int
	err := q.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM drafts WHERE chat_id = ? AND id < ? AND state IN (?, ?, ?)`,
		e.chatID, e.id, StateQueued, statePlacing, StatePlaced).Scan(&n)
	return n > 0, err
}

const entryCols = `id, chat_id, chat_name, text, state, reason, queued_at, placed_at, resolved_at, baseline, empty_since`

func (q *Queue) get(ctx context.Context, id int64) (*entry, error) {
	entries, err := q.list(ctx, `id = ?`, id)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("no draft has id %d; list_drafts shows the drafts there are", id)
	}
	return &entries[0], nil
}

func (q *Queue) list(ctx context.Context, where string, args ...any) ([]entry, error) {
	// where is always a constant in this file; every value is a bound argument.
	rows, err := q.db.QueryContext(ctx, `SELECT `+entryCols+` FROM drafts WHERE `+where+` ORDER BY id`, args...) //nolint:gosec
	if err != nil {
		return nil, fmt.Errorf("read the draft queue: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []entry
	for rows.Next() {
		var (
			e                                    entry
			queued, placed, resolved, emptySince int64
		)
		if err := rows.Scan(&e.id, &e.chatID, &e.chatName, &e.text, &e.state, &e.reason,
			&queued, &placed, &resolved, &e.baseline, &emptySince); err != nil {
			return nil, fmt.Errorf("read the draft queue: %w", err)
		}
		e.queuedAt, e.placedAt, e.resolvedAt, e.emptySince = fromMillis(queued), fromMillis(placed),
			fromMillis(resolved), fromMillis(emptySince)
		out = append(out, e)
	}
	return out, rows.Err()
}

func millis(t time.Time) int64 { return t.UnixMilli() }

// fromMillis reads a stored time; 0 is the zero time.
func fromMillis(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}
