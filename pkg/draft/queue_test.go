package draft

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swade1987/whatsapp-mcp/pkg/draft/ax"
	"github.com/swade1987/whatsapp-mcp/pkg/store"
	"github.com/swade1987/whatsapp-mcp/pkg/store/storetest"
)

// clock is a settable time for the queue's expiry, pacing and hint rules.
type clock struct{ t time.Time }

func (c *clock) now() time.Time          { return c.t }
func (c *clock) advance(d time.Duration) { c.t = c.t.Add(d) }
func newClock() *clock                   { return &clock{t: time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)} }
func (h *harness) useWhatsApp()          { h.front, h.idle = ax.BundleID, 1 }
func (h *harness) leaveWhatsApp()        { h.front, h.idle = otherApp, 1 }
func (h *harness) presses() int          { return countOp(h.app.ops(), opSend) }

// queueHarness is a Queue over the fake WhatsApp, with its own state dir and clock.
type queueHarness struct {
	*harness
	q     *Queue
	clock *clock
	dir   string
}

func newQueueHarness(t *testing.T) *queueHarness {
	t.Helper()
	qh := &queueHarness{harness: newHarness(t), clock: newClock(), dir: filepath.Join(t.TempDir(), "state")}
	qh.env.front.now = qh.clock.now
	qh.reopen(t)
	return qh
}

// reopen opens the queue afresh on the same state dir, as a restarted server does.
func (qh *queueHarness) reopen(t *testing.T) {
	t.Helper()
	if qh.q != nil {
		require.NoError(t, qh.q.Close())
	}
	q, err := OpenQueue(qh.dir, qh.env, func() (*Sender, error) {
		qh.d.env = *qh.env
		return qh.d, nil
	})
	require.NoError(t, err)
	q.now = qh.clock.now
	t.Cleanup(func() { _ = q.Close() })
	qh.q = q
}

func (qh *queueHarness) submit(t *testing.T, id int64, text string) Status {
	t.Helper()
	st, err := qh.q.Submit(context.Background(), id, text)
	require.NoError(t, err)
	return st
}

func (qh *queueHarness) status(t *testing.T, id int64) Status {
	t.Helper()
	st, err := qh.q.Status(context.Background(), id)
	require.NoError(t, err)
	return st
}

func (qh *queueHarness) tick() { qh.q.Tick(context.Background()) }

// next lets the minimum gap between sends pass, then ticks.
func (qh *queueHarness) next() {
	qh.clock.advance(minSendGap)
	qh.tick()
}

// leaveAndSettle has the user leave WhatsApp, and lets saveSettle pass, after
// which a send may go ahead.
func (qh *queueHarness) leaveAndSettle() {
	qh.leaveWhatsApp()
	qh.clock.advance(saveSettle)
}

// exec runs a statement on the queue database, as a test's way to set up a state.
func (qh *queueHarness) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	_, err := qh.q.db.ExecContext(context.Background(), query, args...)
	require.NoError(t, err)
}

func TestQueueSubmitOnlyQueues(t *testing.T) {
	qh := newQueueHarness(t)
	st := qh.submit(t, idAlice, "hello Alice")
	assert.Equal(t, StateQueued, st.State)
	assert.Equal(t, reasonQueued, st.Reason)
	assert.Equal(t, nameAlice, st.ChatName)
	assert.Equal(t, minRetryAfter, st.RetryAfter)
	assert.False(t, qh.app.called("HasWindow"), "submitting never touches WhatsApp")
	select {
	case <-qh.q.wake:
	default:
		t.Fatal("submitting does not wake the worker")
	}
}

func TestQueueSendsToTheUsersOwnChat(t *testing.T) {
	qh := newQueueHarness(t)
	qh.addOwnChat(ownSaved, ownTitle)
	qh.app.onSend = func(title, text string) {
		require.Equal(t, ownTitle, title)
		qh.chats.receive(idOwn, true, text)
	}
	st := qh.submit(t, idOwn, "note to self")
	assert.Equal(t, ownTitle, st.ChatName, "the status names the chat as WhatsApp shows it")
	qh.tick()
	qh.clock.advance(time.Second)
	qh.tick()
	assert.Equal(t, StateSent, qh.status(t, st.ID).State)
	assert.Equal(t, 1, qh.presses(), "sent once")
}

func TestQueueSendsAndConfirms(t *testing.T) {
	qh := newQueueHarness(t)
	qh.chats.receive(idAlice, true, "see you then") // sent before: not this message
	st := qh.submit(t, idAlice, "see you then")
	qh.tick()
	got := qh.status(t, st.ID)
	assert.Equal(t, StateSending, got.State)
	assert.Equal(t, reasonConfirming, got.Reason)
	assert.WithinDuration(t, qh.clock.t, got.PressedAt, 0)
	assert.Equal(t, minRetryAfter, got.RetryAfter)
	assert.Equal(t, []string{"see you then", "see you then"}, qh.sentTexts(idAlice))

	qh.clock.advance(time.Second)
	qh.tick()
	got = qh.status(t, st.ID)
	assert.Equal(t, StateSent, got.State)
	assert.WithinDuration(t, qh.clock.t, got.ResolvedAt, 0)
	assert.Zero(t, got.RetryAfter, "a finished message has no check-back hint")
	assert.Equal(t, 1, qh.presses(), "sent once")
	qh.next()
	assert.Equal(t, 1, qh.presses(), "never sent again")
}

func TestQueueConfirmIgnoresTheOtherSideAndEarlierMessages(t *testing.T) {
	qh := newQueueHarness(t)
	qh.chats.receive(idAlice, true, "ok")
	qh.app.sendIgnored = true // pressed, but nothing goes out
	st := qh.submit(t, idAlice, "ok")
	qh.tick()
	qh.chats.receive(idAlice, false, "ok") // the other side's message is not the user's
	qh.clock.advance(confirmTimeout - time.Second)
	qh.tick()
	assert.Equal(t, StateSending, qh.status(t, st.ID).State)
	qh.clock.advance(time.Second)
	qh.tick()
	got := qh.status(t, st.ID)
	assert.Equal(t, StateUnconfirmed, got.State)
	assert.Contains(t, got.Reason, "ask the user to check the chat")
	assert.Equal(t, 1, qh.presses(), "never sent again")
}

func TestQueueConfirmToleratesSurroundingSpaceAndLineEndings(t *testing.T) {
	assert.True(t, sameText("  hi\r\nthere \n", "hi\nthere"))
	assert.False(t, sameText("hi there", "hi  there"))
	assert.False(t, sameText("Hi", "hi"))
}

func TestQueueWaitsWhileWhatsAppIsInFront(t *testing.T) {
	qh := newQueueHarness(t)
	qh.useWhatsApp()
	first := qh.submit(t, idAlice, "one")
	second := qh.submit(t, idTeam, "two")
	qh.tick()
	for _, id := range []int64{first.ID, second.ID} {
		got := qh.status(t, id)
		assert.Equal(t, StateQueued, got.State)
		assert.Equal(t, reasonInUse, got.Reason)
	}
	assert.False(t, qh.navigated(), "nothing navigated while the user is in WhatsApp")

	assert.Zero(t, qh.presses())

	// Just after the user leaves, nothing is sent yet.
	qh.leaveWhatsApp()
	qh.clock.advance(queueTick)
	qh.tick()
	assert.Equal(t, StateQueued, qh.status(t, first.ID).State, "WhatsApp left only %s ago", queueTick)
	assert.False(t, qh.navigated())

	qh.clock.advance(saveSettle)
	qh.tick()
	assert.Equal(t, StateSending, qh.status(t, first.ID).State)
	assert.Equal(t, StateQueued, qh.status(t, second.ID).State, "one attempt per pass")
}

func TestQueueIsFirstInFirstOutWithinAChat(t *testing.T) {
	qh := newQueueHarness(t)
	first := qh.submit(t, idTeam, "first")
	second := qh.submit(t, idTeam, "second")
	other := qh.submit(t, idMarked, "other chat")
	for range 6 {
		qh.next()
	}
	for _, id := range []int64{first.ID, second.ID, other.ID} {
		assert.Equal(t, StateSent, qh.status(t, id).State)
	}
	var order []string
	for _, m := range qh.chats.msgs {
		order = append(order, m.text)
	}
	assert.Equal(t, []string{"first", "second", "other chat"}, order, "sent in the order queued")
}

// TestQueueHeadHeldByItsOwnChatLetsOtherChatsGo: a head waiting only on text in its own chat's box
// or saved draft holds that chat alone; later messages to other chats go ahead, in order.
func TestQueueHeadHeldByItsOwnChatLetsOtherChatsGo(t *testing.T) {
	qh := newQueueHarness(t)
	qh.chats.drafts[idTeam] = "the user's half-written reply"
	head := qh.submit(t, idTeam, "a")
	behind := qh.submit(t, idTeam, "b")
	other := qh.submit(t, idAlice, "c")
	qh.tick()
	assert.Equal(t, StateQueued, qh.status(t, head.ID).State)
	assert.Equal(t, reasonOwnText, qh.status(t, head.ID).Reason)
	assert.Equal(t, reasonEarlier, qh.status(t, behind.ID).Reason)
	assert.Equal(t, StateSending, qh.status(t, other.ID).State, "another chat is not held up")
	assert.Equal(t, "the user's half-written reply", qh.chats.drafts[idTeam])

	delete(qh.chats.drafts, idTeam) // the user sent or cleared it
	for range 4 {
		qh.next()
	}
	assert.Equal(t, []string{"a", "b"}, qh.sentTexts(idTeam))
}

// TestQueueGlobalWaitsHoldEveryMessage: text in another chat's open box holds up every message,
// as WhatsApp being in front does.
func TestQueueGlobalWaitsHoldEveryMessage(t *testing.T) {
	qh := newQueueHarness(t)
	qh.app.composers[nameSomebody] = usersWords
	a := qh.submit(t, idAlice, "a")
	b := qh.submit(t, idTeam, "b")
	b2 := qh.submit(t, idTeam, "b2")
	qh.tick()
	assert.Contains(t, qh.status(t, a.ID).Reason, "every message waits")
	assert.Contains(t, qh.status(t, b.ID).Reason, "every message waits")
	assert.Contains(t, qh.status(t, b2.ID).Reason, "every message waits")
	assert.False(t, qh.navigated())
	assert.Zero(t, qh.presses())
	assert.Equal(t, usersWords, qh.app.composers[nameSomebody])

	qh.app.composers[nameSomebody] = ""
	qh.next()
	assert.Equal(t, StateSending, qh.status(t, a.ID).State)
}

func TestQueueWaitsForAnUnreachableWhatsApp(t *testing.T) {
	qh := newQueueHarness(t)
	qh.app.window = false
	st := qh.submit(t, idAlice, "hi")
	qh.tick()
	got := qh.status(t, st.ID)
	assert.Equal(t, StateQueued, got.State)
	assert.Contains(t, got.Reason, "open a WhatsApp window")
	qh.app.window = true
	qh.tick()
	assert.Equal(t, StateSending, qh.status(t, st.ID).State)
}

func TestQueueSubmitRefusesWhatCanNeverBeSent(t *testing.T) {
	qh := newQueueHarness(t)
	for _, c := range []struct {
		id   int64
		text string
		want string
	}{
		{idTwinA, "x", "refusing rather than guessing"},
		{999, "x", "list_chats"},
		{idAlice, "  \n", "empty"},
	} {
		_, err := qh.q.Submit(context.Background(), c.id, c.text)
		require.ErrorIs(t, err, ErrCannotSend)
		assert.Contains(t, err.Error(), c.want)
	}
	all, err := qh.q.List(context.Background())
	require.NoError(t, err)
	assert.Empty(t, all, "a refused message is not queued")
}

func TestQueueSurvivesARestart(t *testing.T) {
	qh := newQueueHarness(t)
	qh.useWhatsApp()
	st := qh.submit(t, idAlice, "after restart")
	qh.reopen(t)
	qh.leaveAndSettle()
	qh.tick()
	assert.Equal(t, StateSending, qh.status(t, st.ID).State)
	// A pressed message is still confirmed after another restart.
	qh.reopen(t)
	qh.tick()
	assert.Equal(t, StateSent, qh.status(t, st.ID).State)
	assert.Equal(t, 1, qh.presses())
}

// TestQueueNeverReadsTheDraftingQueue: drafts the drafting builds queued for the user to review
// are never sent.
func TestQueueNeverReadsTheDraftingQueue(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	db, err := sql.Open("sqlite", filepath.Join(dir, "drafts.sqlite"))
	require.NoError(t, err)
	_, err = db.ExecContext(context.Background(), `CREATE TABLE drafts (id INTEGER PRIMARY KEY, chat_id INTEGER, text TEXT,
		state TEXT); INSERT INTO drafts (chat_id, text, state) VALUES (1, 'old draft', 'queued')`)
	require.NoError(t, err)
	require.NoError(t, db.Close())

	qh := newQueueHarness(t)
	qh.dir = dir
	qh.reopen(t)
	qh.tick()
	all, err := qh.q.List(context.Background())
	require.NoError(t, err)
	assert.Empty(t, all)
	assert.Zero(t, qh.presses())
}

func TestQueueExpiryAndPruning(t *testing.T) {
	qh := newQueueHarness(t)
	qh.useWhatsApp()
	st := qh.submit(t, idTeam, "stale")
	qh.clock.advance(queuedExpiry - time.Minute)
	qh.tick()
	assert.Equal(t, StateQueued, qh.status(t, st.ID).State)
	qh.clock.advance(2 * time.Minute)
	qh.tick()
	got := qh.status(t, st.ID)
	assert.Equal(t, StateExpired, got.State)
	assert.Equal(t, reasonExpired, got.Reason)
	qh.leaveAndSettle()
	qh.tick()
	assert.Zero(t, qh.presses(), "an expired message is never sent")

	all, err := qh.q.List(context.Background())
	require.NoError(t, err)
	require.Len(t, all, 1, "a message finished in the last day is listed")
	qh.clock.advance(recentResolved)
	all, err = qh.q.List(context.Background())
	require.NoError(t, err)
	assert.Empty(t, all, "one finished over a day ago is not")
	qh.clock.advance(keepResolved)
	qh.tick()
	_, err = qh.q.Status(context.Background(), st.ID)
	require.Error(t, err, "old messages are deleted: the database holds their text")
}

func TestQueueUpdateAndCancelOnlyWhileQueued(t *testing.T) {
	ctx := context.Background()
	qh := newQueueHarness(t)
	qh.useWhatsApp()
	st := qh.submit(t, idAlice, "v1")
	later := qh.submit(t, idAlice, "after")
	got, err := qh.q.Update(ctx, st.ID, "v2")
	require.NoError(t, err)
	assert.Equal(t, "v2", got.Text)
	assert.Equal(t, StateQueued, got.State)
	_, err = qh.q.Update(ctx, st.ID, " ")
	require.Error(t, err, "an empty update is refused; cancel withdraws")

	qh.leaveAndSettle()
	qh.app.sendIgnored = true
	qh.tick()
	assert.Empty(t, qh.sentTexts(idAlice))
	assert.Equal(t, "v2", qh.setValues()[0], "the updated text is the one sent, in its place in the queue")
	assert.Equal(t, StateQueued, qh.status(t, later.ID).State)

	// Being sent: neither changes it.
	_, err = qh.q.Update(ctx, st.ID, "v3")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "being sent now")
	_, err = qh.q.Cancel(ctx, st.ID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "being sent now")
	assert.Equal(t, "v2", qh.status(t, st.ID).Text)
	assert.Equal(t, StateSending, qh.status(t, st.ID).State)

	// Canceled while queued: never sent.
	got, err = qh.q.Cancel(ctx, later.ID)
	require.NoError(t, err)
	assert.Equal(t, StateCanceled, got.State)
	qh.clock.advance(confirmTimeout)
	qh.tick()
	qh.next()
	assert.Equal(t, StateUnconfirmed, qh.status(t, st.ID).State)
	assert.Equal(t, StateCanceled, qh.status(t, later.ID).State)
	assert.Equal(t, []string{"v2"}, qh.setValues(), "the canceled message was never set")

	// Finished: refused, naming the state.
	_, err = qh.q.Cancel(ctx, later.ID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "is canceled")
	_, err = qh.q.Update(ctx, st.ID, "v4")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "is unconfirmed")
	_, err = qh.q.Cancel(ctx, 999)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no message has id 999")
}

// setValues returns every non-empty text set in a message box.
func (h *harness) setValues() []string {
	h.app.mu.Lock()
	defer h.app.mu.Unlock()
	var out []string
	for _, c := range h.app.log {
		if c.op == opSet && c.arg != "" {
			out = append(out, c.arg)
		}
	}
	return out
}

func TestSetReasonLeavesAFinishedMessageAlone(t *testing.T) {
	ctx := context.Background()
	qh := newQueueHarness(t)
	st := qh.submit(t, idAlice, "hi")
	qh.exec(t, `UPDATE messages SET state = ?, reason = ? WHERE id = ?`, StateFailed, reasonStopped, st.ID)
	require.NoError(t, qh.q.setReason(ctx, st.ID, reasonBusy))
	assert.Equal(t, reasonStopped, qh.status(t, st.ID).Reason)
}

func TestOpenQueueIsPrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	require.NoError(t, os.Mkdir(dir, 0o755))
	require.NoError(t, os.Chmod(dir, 0o755)) // whatever the umask
	h := newHarness(t)
	q, err := OpenQueue(dir, h.env, func() (*Sender, error) { return h.d, nil })
	require.NoError(t, err)
	t.Cleanup(func() { _ = q.Close() })
	info, err := os.Stat(dir)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())
	info, err = os.Stat(filepath.Join(dir, queueFile))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

func TestRetryAfterIsClamped(t *testing.T) {
	assert.Equal(t, time.Minute, retryAfter(0))
	assert.Equal(t, time.Minute, retryAfter(20*time.Second))
	assert.Equal(t, 7*time.Minute, retryAfter(7*time.Minute))
	assert.Equal(t, 30*time.Minute, retryAfter(3*time.Hour))
}

func TestQueueHintFollowsHowLongWhatsAppHasBeenInUse(t *testing.T) {
	qh := newQueueHarness(t)
	qh.useWhatsApp()
	qh.tick() // the worker samples even with nothing queued
	qh.clock.advance(5 * time.Minute)
	st := qh.submit(t, idAlice, "hi")
	assert.Equal(t, 5*time.Minute, st.WhatsAppActiveFor)
	assert.Equal(t, 5*time.Minute, st.RetryAfter)

	qh.clock.advance(2 * time.Hour)
	qh.tick()
	got := qh.status(t, st.ID)
	assert.Equal(t, 2*time.Hour+5*time.Minute, got.WhatsAppActiveFor)
	assert.Equal(t, maxRetryAfter, got.RetryAfter)

	// A pause in use restarts the stretch; the hint then follows how long the message has waited.
	qh.front = otherApp
	qh.q.sample()
	qh.useWhatsApp()
	qh.tick()
	got = qh.status(t, st.ID)
	assert.Zero(t, got.WhatsAppActiveFor)
	assert.Equal(t, maxRetryAfter, got.RetryAfter)
}

func TestQueueWithRealStoreUsesABaseline(t *testing.T) {
	s, err := store.Open(storetest.Build(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	qh := newQueueHarness(t)
	qh.d = New(s, *qh.env)
	st := qh.submit(t, storetest.ChatDirect, "hi")
	qh.tick()
	require.Equal(t, StateSending, qh.status(t, st.ID).State)
	qh.clock.advance(time.Second)
	qh.tick()
	assert.Equal(t, StateSending, qh.status(t, st.ID).State, "the fixture's own messages predate the send")
}

func TestQueueRunStopsOnCancel(t *testing.T) {
	qh := newQueueHarness(t)
	qh.useWhatsApp()
	qh.submit(t, idAlice, "hi")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		qh.q.Run(ctx)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop")
	}
}
