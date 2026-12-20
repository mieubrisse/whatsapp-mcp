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
	"sync"
	"time"

	"github.com/swade1987/whatsapp-mcp/pkg/store"
)

// State is where a draft is in its life. A draft moves queued → placed →
// sent, sent_edited, cleared or expired; it can also end canceled or failed.
// A placed draft that is updated goes back to queued until its new text is
// placed.
type State string

const (
	// StateQueued: waiting to be placed, or, for a draft already placed, for
	// its update to be placed.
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
	// StateCanceled: canceled with cancel_draft. Reason says whether the
	// message box was emptied, will be, or was left alone.
	StateCanceled State = "canceled"
	// StateFailed: drafting refused for a reason waiting cannot fix, or the
	// draft was set but did not verify. Reason says why.
	StateFailed State = "failed"
)

const (
	// queueTick is how often the worker looks at the queue.
	queueTick = 5 * time.Second
	// idleSampleEvery is how often the worker samples whether WhatsApp is in
	// use while nothing is pending, for the check-back hint. Each sample asks
	// macOS which app is frontmost in a new process, so it is not every tick.
	idleSampleEvery = 30 * time.Second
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
	// maxPlaceAttempts is how many times the worker tries a draft that fails
	// for a reason that may pass (WhatsApp slow to open the chat, its window
	// changing mid-draft) before it gives up. Each try is made before any text
	// is set, so trying again cannot place it twice.
	maxPlaceAttempts = 3
	// recentResolved is how long a finished draft is listed by list_drafts.
	recentResolved = 24 * time.Hour
	// keepResolved is how long a finished draft is kept at all; the database
	// holds draft text, so it is not kept for ever.
	keepResolved = 7 * 24 * time.Hour
	// minRetryAfter and maxRetryAfter bound the check-back hint.
	minRetryAfter = time.Minute
	maxRetryAfter = 30 * time.Minute
)

// Reasons shown with a draft.
const (
	reasonInUse = "the user is using WhatsApp; the draft is placed once they are not"
	reasonFront = "placing it would open another chat while WhatsApp is, or just was, the frontmost app; the draft is " +
		"placed once WhatsApp has been in the background for a few seconds"
	reasonBox = "a message box holds text that may be the user's or an earlier draft (in this chat, or in the chat " +
		"open in WhatsApp); the draft is placed once it is sent or cleared"
	reasonBusy       = "another draft is being placed; this one follows"
	reasonEarlier    = "waiting for an earlier draft in this chat to be sent or cleared"
	reasonPlacing    = "being placed now"
	reasonUnverified = "the text was set but did not verify, so it may be in the chat's message box and is never set again: " +
		"ask the user to check the chat before sending anything, and do not draft the same text again until they have, " +
		"or it may be placed a second time once the box empties. "
	reasonCleared   = "canceled; the server emptied the message box"
	reasonNotOurs   = "canceled; the message box no longer held exactly the draft, so it was left alone"
	reasonCanceled  = "canceled before it was placed"
	reasonUpdateNot = "the update was not placed; the earlier text was left in the message box, unless opening the chat cleared it: "
)

const queueSchema = `CREATE TABLE IF NOT EXISTS drafts (
	id            INTEGER PRIMARY KEY AUTOINCREMENT,
	chat_id       INTEGER NOT NULL,
	chat_name     TEXT NOT NULL,
	text          TEXT NOT NULL,              -- the text wanted in the box
	placed_text   TEXT NOT NULL DEFAULT '',   -- the text this server last placed, '' if none
	state         TEXT NOT NULL,
	reason        TEXT NOT NULL DEFAULT '',
	queued_at     INTEGER NOT NULL,           -- Unix milliseconds
	placed_at     INTEGER NOT NULL DEFAULT 0, -- 0: not placed
	resolved_at   INTEGER NOT NULL DEFAULT 0, -- 0: still pending
	baseline      INTEGER NOT NULL DEFAULT 0, -- the chat's newest message ID just before placing
	empty_since   INTEGER NOT NULL DEFAULT 0, -- when a placed draft's box was first seen empty, 0 if not
	attempts      INTEGER NOT NULL DEFAULT 0, -- failed tries that may pass
	clear_pending INTEGER NOT NULL DEFAULT 0  -- canceled, and its box is still to be emptied
)`

// queueBusyTimeout is how long a query waits for another server process's
// lock on the queue database.
const queueBusyTimeout = "5000" // milliseconds

// Status is what an assistant sees of a draft.
type Status struct {
	ID       int64
	ChatID   int64
	ChatName string
	Text     string
	// PlacedText is the text this server last placed in the message box, ""
	// if none. It differs from Text while an update is queued.
	PlacedText string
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
	placedText         string
	state              State
	reason             string
	queuedAt, placedAt time.Time
	resolvedAt         time.Time
	baseline           int64
	emptySince         time.Time
	attempts           int
	clearPending       bool
}

// Queue holds drafts until they can be placed, places them through the same
// Drafter path (same lock, same checks), and watches each placed draft to
// learn whether the user sent it. It persists in <state dir>/drafts.sqlite, so
// it survives a restart, and several server processes can share it: one
// placement runs at a time across all of them, under draft-queue.lock.
type Queue struct {
	db       *sql.DB
	lockPath string
	env      Env
	drafter  func() (*Drafter, error)
	now      func() time.Time
	active   activity
	// lockWait is how long a call waits for another placement; lockWait,
	// except in tests.
	lockWait time.Duration

	sampleMu   sync.Mutex
	lastSample time.Time
}

// OpenQueue opens, creating if needed, the queue in stateDir. drafter returns
// the Drafter to place with; it may fail until WhatsApp's data can be read.
func OpenQueue(stateDir string, env *Env, drafter func() (*Drafter, error)) (*Queue, error) {
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, fmt.Errorf("create state dir: %w", err)
	}
	// MkdirAll leaves an existing directory's mode alone. SQLite creates the
	// queue's -journal file with the umask's mode, and it holds draft text, so
	// the directory itself must keep others out.
	if err := os.Chmod(stateDir, 0o700); err != nil {
		return nil, fmt.Errorf("make state dir private: %w", err)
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
		lockWait: lockWait,
	}, nil
}

// Close closes the queue's database. Stop Run first.
func (q *Queue) Close() error { return q.db.Close() }

// waitsAtCall says which refusals queue a draft when draft_message or
// update_draft is called: the user using WhatsApp, text in a message box, and
// another draft in progress. Every other refusal is returned to the caller.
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
	case errors.Is(err, errNavigationWaits):
		return reasonFront
	case errors.Is(err, ErrInUse):
		return reasonInUse
	case errors.Is(err, ErrBoxHasText):
		return reasonBox
	case errors.Is(err, ErrBusy):
		return reasonBusy
	}
	return "waiting for WhatsApp: " + err.Error()
}

// sameText compares a sent message with a draft, ignoring surrounding space
// and line-ending style.
func sameText(a, b string) bool {
	norm := func(s string) string { return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n")) }
	return norm(a) == norm(b)
}

// retryAfter is the check-back hint for a wait that has lasted waited: by the
// Copernican (Lindy) rule, a wait is likely to last about as long again as it
// already has, kept between minRetryAfter and maxRetryAfter.
func retryAfter(waited time.Duration) time.Duration {
	return min(max(waited, minRetryAfter), maxRetryAfter)
}

// status builds a Status from e. A pending draft gets the check-back hint,
// from the time WhatsApp has been in use or the draft has waited, whichever
// is longer; for a placed draft, from the time since it was placed.
func (q *Queue) status(e *entry) Status {
	s := Status{ID: e.id, ChatID: e.chatID, ChatName: e.chatName, Text: e.text, PlacedText: e.placedText, State: e.state,
		Reason:   e.reason,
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

// sample records whether WhatsApp is in use now.
func (q *Queue) sample() {
	now := q.now()
	q.active.observe(errors.Is(q.env.notInUse(), ErrInUse), now)
	q.sampleMu.Lock()
	q.lastSample = now
	q.sampleMu.Unlock()
}

// sampleDue reports whether the idle-time sample is due.
func (q *Queue) sampleDue() bool {
	q.sampleMu.Lock()
	defer q.sampleMu.Unlock()
	return q.lastSample.IsZero() || q.now().Sub(q.lastSample) >= idleSampleEvery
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
	return id, nil
}

// remove deletes a draft that was refused at once and so never queued. It
// deletes only a row that is still in one of states and was never placed, so
// a row another lock holder picked up, placed, or left mid-placement is kept
// and stays visible to draft_status.
func (q *Queue) remove(id int64, states ...State) error {
	for _, st := range states {
		if _, err := q.db.ExecContext(context.Background(),
			`DELETE FROM drafts WHERE id = ? AND placed_at = 0 AND state = ?`, id, st); err != nil {
			return err
		}
	}
	return nil
}

// setReason sets the reason shown for a draft that is still queued. A draft
// that has moved on (placed, failed, canceled) keeps its own reason, which may
// be a warning to check the chat.
func (q *Queue) setReason(ctx context.Context, id int64, reason string) error {
	_, err := q.db.ExecContext(ctx, `UPDATE drafts SET reason = ? WHERE id = ? AND state = ?`, reason, id, StateQueued)
	return err
}

// earlierPending reports whether an earlier draft for e's chat is still
// pending, or canceled with its box still to be emptied.
func (q *Queue) earlierPending(ctx context.Context, e *entry) (bool, error) {
	var n int
	err := q.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM drafts WHERE chat_id = ? AND id < ?
		AND (state IN (?, ?, ?) OR clear_pending = 1)`,
		e.chatID, e.id, StateQueued, statePlacing, StatePlaced).Scan(&n)
	return n > 0, err
}

const entryCols = `id, chat_id, chat_name, text, placed_text, state, reason, queued_at, placed_at, resolved_at, baseline,
	empty_since, attempts, clear_pending`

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
	// where is always a constant in this package; every value is a bound argument.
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
		if err := rows.Scan(&e.id, &e.chatID, &e.chatName, &e.text, &e.placedText, &e.state, &e.reason,
			&queued, &placed, &resolved, &e.baseline, &emptySince, &e.attempts, &e.clearPending); err != nil {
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
