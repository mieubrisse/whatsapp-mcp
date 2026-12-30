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
	"sync/atomic"
	"time"

	"github.com/swade1987/whatsapp-mcp/pkg/store"
)

// State is where a message is in its life: queued → sending → sent,
// unconfirmed or failed; or canceled or expired while still queued.
type State string

const (
	// StateQueued: waiting its turn. Its text can be changed and it can be
	// canceled.
	StateQueued State = "queued"
	// StateSending: a send attempt is under way, or the send button was
	// pressed and the server is confirming the message went out. It can no
	// longer be changed or canceled.
	StateSending State = "sending"
	// StateSent: a message from the user with this text appeared in the
	// chat after the send button was pressed.
	StateSent State = "sent"
	// StateUnconfirmed: the send button was pressed (or may have been), or the
	// text left the box without a press so the user may have sent it, but no
	// matching message appeared within confirmTimeout. It may or may not
	// have gone out; it is never sent again.
	StateUnconfirmed State = "unconfirmed"
	// StateFailed: it could not be sent, for a reason waiting cannot fix, or
	// after maxSendAttempts tries. Reason says why, and whether the text may
	// be left in a message box.
	StateFailed State = "failed"
	// StateCanceled: canceled with cancel_message while queued.
	StateCanceled State = "canceled"
	// StateExpired: still queued queuedExpiry after it was queued.
	StateExpired State = "expired"
)

const (
	// queueTick is how often the worker looks at the queue.
	queueTick = 5 * time.Second
	// idleSampleEvery is how often the worker samples whether WhatsApp is in
	// use while nothing is pending, for the check-back hint. Each sample asks
	// macOS which app is frontmost in a new process, so it is not every tick.
	idleSampleEvery = 30 * time.Second
	// queuedExpiry: a message that has waited a day to be sent has probably
	// been overtaken by the conversation; the assistant can queue it again.
	queuedExpiry = 24 * time.Hour
	// confirmTimeout is how long after pressing send the server looks for
	// the message in WhatsApp's database before calling it unconfirmed.
	// Unmeasured: how long WhatsApp takes to write a sent message there.
	confirmTimeout = 60 * time.Second
	// minSendGap is the least time between two presses of the send button,
	// across every server process, so a burst of queued messages goes out at
	// a human pace (ban safety).
	minSendGap = 5 * time.Second
	// maxSendsPerHour caps presses of the send button in any rolling hour
	// (sendWindow), across every server process. Messages over the cap wait;
	// they are not refused.
	maxSendsPerHour = 30
	sendWindow      = time.Hour
	// maxSendAttempts is how many times the worker tries a message that fails
	// for a reason that may pass (WhatsApp slow to open the chat, its window
	// changing mid-send) before it gives up. A try is repeated only when
	// nothing was pressed and no text of this server's is left in a box.
	maxSendAttempts = 3
	// maxFrontStops is how many times the user may interrupt a message's send
	// in front of them. After that it waits for WhatsApp to be in the
	// background, so chats and text do not keep flickering while they work. It
	// does so at once when the send button did not show in front, where the wait
	// for it is short (frontButtonWait).
	maxFrontStops = 3
	// recentResolved is how long a finished message is listed by list_messages.
	recentResolved = 24 * time.Hour
	// keepResolved is how long a finished message is kept at all; the
	// database holds message text, so it is not kept for ever.
	keepResolved = 7 * 24 * time.Hour
	// minRetryAfter and maxRetryAfter bound the check-back hint.
	minRetryAfter = time.Minute
	maxRetryAfter = 30 * time.Minute
)

// Reasons shown with a message.
const (
	reasonQueued = "queued; the server sends it as soon as it safely can"
	reasonInUse  = "waiting because the user is, or just was, using WhatsApp; it is sent at a pause in their keyboard and " +
		"mouse use if no message box holds text, or once WhatsApp has been in the background for 10 seconds"
	reasonOffScreen = "waiting because WhatsApp is in front and this message's chat, or the one the user is reading, is not on " +
		"screen in the chat list, or shares its name with another chat; it is sent once that changes, or once WhatsApp is in the " +
		"background. Messages to other chats may go ahead"
	reasonMic = "waiting because WhatsApp is in front and an app is using the microphone, or macOS does not say whether one is: " +
		"the user may be dictating or recording a voice note. It is sent once that stops, or once WhatsApp is in the background"
	reasonBackground = "waiting for WhatsApp to be in the background, because earlier tries with WhatsApp in front were interrupted " +
		"three times, or did not find the send button. Messages to other chats may go ahead"
	reasonOwnText = "waiting because this chat's message box or saved draft holds text that may be the user's; it is sent once " +
		"the user sends or clears it. Messages to other chats may go ahead"
	reasonBusy       = "waiting for another send to finish"
	reasonEarlier    = "waiting for an earlier message to this chat to be sent"
	reasonSending    = "being sent now"
	reasonConfirming = "the send button was pressed; confirming in WhatsApp's database that the message went out"
	reasonChecking   = "checking WhatsApp's database for whether the message went out"
	reasonFound      = "a message from the user with this text appeared in the chat after an earlier try set it in the " +
		"message box, so it was not sent again"
	reasonCanceled = "canceled before it was sent"
	reasonExpired  = "not sent within 24 hours of being queued; queue it again if it is still wanted"
	reasonStopped  = "a server stopped while sending this message, before pressing send, so its text may be in the chat's " +
		"message box: ask the user to check the chat. It is never sent again"
	reasonUnconfirmed = "the message was sent, or may have been, but no message with this text appeared in the chat " +
		"within 60 seconds. " +
		"It may or may not have gone out: ask the user to check the chat. It is never sent again"
)

const queueSchema = `CREATE TABLE IF NOT EXISTS messages (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	chat_id     INTEGER NOT NULL,
	chat_name   TEXT NOT NULL,
	text        TEXT NOT NULL,
	state       TEXT NOT NULL,
	reason      TEXT NOT NULL DEFAULT '',
	queued_at   INTEGER NOT NULL,           -- Unix milliseconds
	pressed_at  INTEGER NOT NULL DEFAULT 0, -- when the send button was (about to be) pressed; 0: never
	resolved_at INTEGER NOT NULL DEFAULT 0, -- 0: still pending
	baseline    INTEGER NOT NULL DEFAULT 0, -- the chat's newest message ID just before the send attempt
	first_baseline INTEGER NOT NULL DEFAULT -1, -- the same, before the first attempt; -1: none yet
	attempts    INTEGER NOT NULL DEFAULT 0  -- failed tries that may pass
)`

// queueFile is the queue database in the state directory. It is new with
// sending: the drafting builds' drafts.sqlite is never read, so no draft
// queued for the user to review is ever sent.
const queueFile = "outbox.sqlite"

// queueBusyTimeout is how long a query waits for another server process's
// lock on the queue database.
const queueBusyTimeout = "5000" // milliseconds

// Status is what an assistant sees of a message.
type Status struct {
	ID         int64
	ChatID     int64
	ChatName   string
	Text       string
	State      State
	Reason     string
	QueuedAt   time.Time
	PressedAt  time.Time // zero until the send button is pressed
	ResolvedAt time.Time // zero while pending
	// WhatsAppActiveFor is how long WhatsApp has been continuously in use
	// (frontmost, with the Mac used within the idle threshold), as this
	// process has seen it; zero when not in use. Set only while pending.
	WhatsAppActiveFor time.Duration
	// RetryAfter is when to check back on a pending message; zero once it
	// is finished.
	RetryAfter time.Duration
}

// entry is one row of the queue.
type entry struct {
	id, chatID          int64
	chatName, text      string
	state               State
	reason              string
	queuedAt, pressedAt time.Time
	resolvedAt          time.Time
	baseline            int64
	firstBaseline       int64 // baseline before the first attempt; -1: none yet
	attempts            int
}

// Queue holds messages until they can be sent, sends them one at a time
// through Sender (same lock, same checks), and confirms each from WhatsApp's
// database. It persists in <state dir>/outbox.sqlite, so it survives a
// restart, and several server processes can share it: one worker pass runs
// at a time across all of them, under send-queue.lock.
type Queue struct {
	db       *sql.DB
	lockPath string
	env      Env
	sender   func() (*Sender, error)
	now      func() time.Time
	active   activity
	// wake starts a worker pass early, when a message is queued.
	wake chan struct{}
	// pending says whether any message is queued or sending, for watchFront.
	pending atomic.Bool

	// frontStops counts, by message id, the sends that were stopped while
	// WhatsApp was in front of them. Used only with the queue lock held.
	frontStops map[int64]int
	// textTries counts, by message id, the tries that put the text in the box
	// and had to take it back out, other than for a wait (see pickWay). Like
	// frontStops, it starts again with the server.
	textTries map[int64]int

	sampleMu   sync.Mutex
	lastSample time.Time
}

// OpenQueue opens, creating if needed, the queue in stateDir. sender returns
// the Sender to send with; it may fail until WhatsApp's data can be read.
func OpenQueue(stateDir string, env *Env, sender func() (*Sender, error)) (*Queue, error) {
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, fmt.Errorf("create state dir: %w", err)
	}
	// MkdirAll leaves an existing directory's mode alone. SQLite creates the
	// queue's -journal file with the umask's mode, and it holds message text,
	// so the directory itself must keep others out.
	if err := os.Chmod(stateDir, 0o700); err != nil {
		return nil, fmt.Errorf("make state dir private: %w", err)
	}
	path := filepath.Join(stateDir, queueFile)
	// SQLite creates the file with the umask's mode; create it first so it
	// is never readable by others: it holds message text.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create send queue: %w", err)
	}
	if err := errors.Join(f.Chmod(0o600), f.Close()); err != nil {
		return nil, fmt.Errorf("make send queue private: %w", err)
	}
	dsn := (&url.URL{Scheme: "file", Path: path, RawQuery: "_pragma=busy_timeout(" + queueBusyTimeout + ")"}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open send queue: %w", err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(context.Background(), queueSchema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("create send queue: %w", err)
	}
	return &Queue{
		db:       db,
		lockPath: filepath.Join(stateDir, "send-queue.lock"),
		env:      *env,
		sender:   sender,
		now:      time.Now,
		wake:     make(chan struct{}, 1),

		frontStops: map[int64]int{},
		textTries:  map[int64]int{},
	}, nil
}

// Close closes the queue's database. Stop Run first.
func (q *Queue) Close() error { return q.db.Close() }

// waits says which refusals keep a message queued: WhatsApp in use, a chat
// not on screen, text in a message box, another send in progress, and WhatsApp
// out of reach (the user may simply have quit it for a while).
func waits(err error) bool {
	return onlyItsChatWaits(err) || errors.Is(err, ErrInUse) || errors.Is(err, ErrBoxHasText) || errors.Is(err, ErrBusy) ||
		errors.Is(err, ErrUnavailable)
}

// onlyItsChatWaits says which of those refusals hold up only the messages to
// the refused message's own chat. Each comes before the try changes anything.
func onlyItsChatWaits(err error) bool {
	return errors.Is(err, ErrChatHasText) || errors.Is(err, ErrRowOffScreen) || errors.Is(err, ErrBackgroundOnly)
}

// waitReason is the reason shown for a message that waits after err.
func waitReason(err error) string {
	switch {
	case errors.Is(err, ErrChatHasText):
		return reasonOwnText
	case errors.Is(err, ErrMicInUse):
		return reasonMic
	case errors.Is(err, ErrInUse):
		return reasonInUse
	case errors.Is(err, ErrRowOffScreen):
		return reasonOffScreen
	case errors.Is(err, ErrBackgroundOnly):
		return reasonBackground
	case errors.Is(err, ErrBoxHasText):
		return "waiting: " + err.Error()
	case errors.Is(err, ErrBusy):
		return reasonBusy
	}
	return "waiting for WhatsApp: " + err.Error()
}

// sameText compares a sent message with the text queued, ignoring surrounding
// space and line-ending style.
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

// status builds a Status from e. A queued message gets the check-back hint
// from the time WhatsApp has been in use or the message has waited, whichever
// is longer; one being sent, the shortest hint, since it is confirmed within
// confirmTimeout.
func (q *Queue) status(e *entry) Status {
	s := Status{ID: e.id, ChatID: e.chatID, ChatName: e.chatName, Text: e.text, State: e.state, Reason: e.reason,
		QueuedAt: e.queuedAt, PressedAt: e.pressedAt, ResolvedAt: e.resolvedAt}
	now := q.now()
	switch e.state {
	case StateQueued:
		s.WhatsAppActiveFor = q.active.activeFor(now)
		s.RetryAfter = retryAfter(max(s.WhatsAppActiveFor, now.Sub(e.queuedAt)))
	case StateSending:
		s.WhatsAppActiveFor = q.active.activeFor(now)
		s.RetryAfter = retryAfter(0)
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
	res, err := q.db.ExecContext(ctx, `INSERT INTO messages (chat_id, chat_name, text, state, reason, queued_at)
		VALUES (?, ?, ?, ?, ?, ?)`, chat.ID, chat.Name, text, StateQueued, reasonQueued, millis(q.now()))
	if err != nil {
		return 0, fmt.Errorf("queue the message: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("queue the message: %w", err)
	}
	return id, nil
}

// setReason sets the reason shown for a message that is still queued. A
// message that has moved on keeps its own reason, which may be a warning to
// check the chat.
func (q *Queue) setReason(ctx context.Context, id int64, reason string) error {
	_, err := q.db.ExecContext(ctx, `UPDATE messages SET reason = ? WHERE id = ? AND state = ?`, reason, id, StateQueued)
	return err
}

const entryCols = `id, chat_id, chat_name, text, state, reason, queued_at, pressed_at, resolved_at, baseline,
	first_baseline, attempts`

func (q *Queue) get(ctx context.Context, id int64) (*entry, error) {
	entries, err := q.list(ctx, `id = ?`, id)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("no message has id %d; list_messages shows the messages there are", id)
	}
	return &entries[0], nil
}

func (q *Queue) list(ctx context.Context, where string, args ...any) ([]entry, error) {
	// where is always a constant in this package; every value is a bound argument.
	rows, err := q.db.QueryContext(ctx, `SELECT `+entryCols+` FROM messages WHERE `+where+` ORDER BY id`, args...) //nolint:gosec
	if err != nil {
		return nil, fmt.Errorf("read the send queue: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []entry
	for rows.Next() {
		var (
			e                         entry
			queued, pressed, resolved int64
		)
		if err := rows.Scan(&e.id, &e.chatID, &e.chatName, &e.text, &e.state, &e.reason,
			&queued, &pressed, &resolved, &e.baseline, &e.firstBaseline, &e.attempts); err != nil {
			return nil, fmt.Errorf("read the send queue: %w", err)
		}
		e.queuedAt, e.pressedAt, e.resolvedAt = fromMillis(queued), fromMillis(pressed), fromMillis(resolved)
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
