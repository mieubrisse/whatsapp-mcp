package draft

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swade1987/whatsapp-mcp/pkg/draft/ax"
	"github.com/swade1987/whatsapp-mcp/pkg/store"
	"github.com/swade1987/whatsapp-mcp/pkg/store/storetest"
)

// clock is a settable time for the queue's expiry, emptiness and hint rules.
type clock struct{ t time.Time }

func (c *clock) now() time.Time          { return c.t }
func (c *clock) advance(d time.Duration) { c.t = c.t.Add(d) }
func newClock() *clock                   { return &clock{t: time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)} }
func (h *harness) useWhatsApp()          { h.front, h.idle = ax.BundleID, 1 }
func (h *harness) leaveWhatsApp()        { h.front, h.idle = otherApp, 1 }
func (h *harness) sets() (n int)         { return countOp(h.app.ops(), opSet) }
func countOp(ops []string, op string) (n int) {
	for _, o := range ops {
		if o == op {
			n++
		}
	}
	return n
}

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
	q, err := OpenQueue(qh.dir, qh.env, func() (*Drafter, error) {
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

// leaveAndSettle has the user leave WhatsApp, and lets saveSettle pass, after
// which drafting may open another chat.
func (qh *queueHarness) leaveAndSettle() {
	qh.leaveWhatsApp()
	qh.clock.advance(saveSettle)
}

func TestQueueQueuesWhileInUseThenPlacesOnceIdle(t *testing.T) {
	qh := newQueueHarness(t)
	qh.useWhatsApp()
	st := qh.submit(t, idAlice, "hello Alice")
	assert.Equal(t, StateQueued, st.State)
	assert.Equal(t, reasonInUse, st.Reason)
	assert.Equal(t, minRetryAfter, st.RetryAfter)
	assert.False(t, qh.navigated(), "nothing navigated while the user is in WhatsApp")
	assert.Zero(t, qh.sets())

	qh.clock.advance(queueTick)
	qh.tick()
	assert.Equal(t, StateQueued, qh.status(t, st.ID).State, "still in use")
	assert.Zero(t, qh.sets())

	// Just after the user leaves, WhatsApp may still be saving what they
	// wrote, so no chat is opened yet.
	qh.leaveWhatsApp()
	qh.clock.advance(queueTick)
	qh.tick()
	assert.Equal(t, StateQueued, qh.status(t, st.ID).State, "WhatsApp left only %s ago", queueTick)
	assert.Equal(t, reasonFront, qh.status(t, st.ID).Reason)
	assert.False(t, qh.navigated(), "no chat opened within saveSettle of leaving WhatsApp")

	qh.clock.advance(saveSettle - queueTick)
	qh.tick()
	got := qh.status(t, st.ID)
	assert.Equal(t, StatePlaced, got.State)
	assert.WithinDuration(t, qh.clock.t, got.PlacedAt, 0)
	assert.Equal(t, "hello Alice", qh.app.composers[nameAlice])
	assert.Equal(t, 1, qh.sets())
}

func TestQueuePlacesAtOnceWhenNotInUse(t *testing.T) {
	qh := newQueueHarness(t)
	st := qh.submit(t, idAlice, "hello")
	assert.Equal(t, StatePlaced, st.State)
	assert.Equal(t, "hello", qh.app.composers[nameAlice])
	assert.Equal(t, minRetryAfter, st.RetryAfter, "a placed draft still gets a check-back hint")
}

func TestQueueRefusalsOtherThanWaitingAreReturned(t *testing.T) {
	qh := newQueueHarness(t)
	_, err := qh.q.Submit(context.Background(), idTwinA, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "refusing rather than guessing")
	qh.app.window = false
	_, err = qh.q.Submit(context.Background(), idAlice, "x")
	require.Error(t, err, "no window refuses at call time, as it always has")
	assert.Contains(t, err.Error(), "open a WhatsApp window")
	all, err := qh.q.List(context.Background())
	require.NoError(t, err)
	assert.Empty(t, all, "a refused draft is not queued")
}

func TestQueueWaitsForANonEmptyBox(t *testing.T) {
	qh := newQueueHarness(t)
	qh.app.composers[nameTeam] = "the user's half-written reply"
	st := qh.submit(t, idTeam, "draft")
	assert.Equal(t, StateQueued, st.State)
	assert.Equal(t, reasonBox, st.Reason)

	qh.tick()
	assert.Equal(t, StateQueued, qh.status(t, st.ID).State)
	assert.Equal(t, "the user's half-written reply", qh.app.composers[nameTeam], "the user's text is left alone")

	qh.app.composers[nameTeam] = "" // the user sent or cleared it
	qh.tick()
	assert.Equal(t, StatePlaced, qh.status(t, st.ID).State)
	assert.Equal(t, "draft", qh.app.composers[nameTeam])
}

func TestQueueWaitsForASavedDraft(t *testing.T) {
	qh := newQueueHarness(t)
	st := qh.submit(t, idDave, "draft") // Dave has a saved draft
	assert.Equal(t, StateQueued, st.State)
	assert.Equal(t, reasonBox, st.Reason)
	delete(qh.chats.drafts, idDave)
	qh.tick()
	assert.Equal(t, StatePlaced, qh.status(t, st.ID).State)
}

func TestQueueIsFirstInFirstOutWithinAChat(t *testing.T) {
	qh := newQueueHarness(t)
	qh.useWhatsApp()
	first := qh.submit(t, idTeam, "first")
	second := qh.submit(t, idTeam, "second")
	other := qh.submit(t, idMarked, "other chat")
	assert.Equal(t, reasonEarlier, second.Reason)

	qh.leaveAndSettle()
	qh.tick()
	assert.Equal(t, StatePlaced, qh.status(t, first.ID).State)
	assert.Equal(t, StateQueued, qh.status(t, second.ID).State, "waits for the first to be sent or cleared")
	assert.Equal(t, reasonEarlier, qh.status(t, second.ID).Reason)
	assert.Equal(t, StatePlaced, qh.status(t, other.ID).State, "another chat is not held up")

	// A draft for a chat with one still pending queues behind it, even when nothing is in use.
	third := qh.submit(t, idTeam, "third")
	assert.Equal(t, StateQueued, third.State)
	assert.Equal(t, reasonEarlier, third.Reason)

	// The user sends the first: the second follows in the same pass.
	qh.app.title = nameTeam
	qh.app.composers[nameTeam] = ""
	qh.chats.receive(idTeam, true, "first")
	qh.tick()
	assert.Equal(t, StateSent, qh.status(t, first.ID).State)
	assert.Equal(t, StatePlaced, qh.status(t, second.ID).State)
	assert.Equal(t, "second", qh.app.composers[nameTeam])
	assert.Equal(t, StateQueued, qh.status(t, third.ID).State)
}

func TestQueueSurvivesARestart(t *testing.T) {
	qh := newQueueHarness(t)
	qh.useWhatsApp()
	st := qh.submit(t, idAlice, "after restart")
	qh.reopen(t)
	qh.leaveAndSettle()
	qh.tick()
	got := qh.status(t, st.ID)
	assert.Equal(t, StatePlaced, got.State)
	assert.Equal(t, "after restart", qh.app.composers[nameAlice])

	// A placed draft is still watched after another restart.
	qh.reopen(t)
	qh.app.composers[nameAlice] = ""
	qh.chats.receive(idAlice, true, "after restart")
	qh.tick()
	assert.Equal(t, StateSent, qh.status(t, st.ID).State)
}

// placed submits a draft to Alice, placed at once, and returns its id.
func (qh *queueHarness) placed(t *testing.T, text string) int64 {
	t.Helper()
	st := qh.submit(t, idAlice, text)
	require.Equal(t, StatePlaced, st.State)
	return st.ID
}

func TestQueueOutcomeSent(t *testing.T) {
	qh := newQueueHarness(t)
	qh.chats.receive(idAlice, true, "see you then") // sent before placing: not this draft
	id := qh.placed(t, "see you then")
	qh.tick()
	assert.Equal(t, StatePlaced, qh.status(t, id).State)
	qh.chats.receive(idAlice, false, "great") // a reply from the other side is not the user sending
	qh.tick()
	assert.Equal(t, StatePlaced, qh.status(t, id).State)

	qh.app.composers[nameAlice] = ""
	qh.chats.receive(idAlice, true, "see you then\n")
	qh.clock.advance(3 * time.Minute)
	qh.tick()
	got := qh.status(t, id)
	assert.Equal(t, StateSent, got.State)
	assert.WithinDuration(t, qh.clock.t, got.ResolvedAt, 0)
	assert.Zero(t, got.RetryAfter, "a finished draft has no check-back hint")
}

func TestQueueOutcomeSentEdited(t *testing.T) {
	qh := newQueueHarness(t)
	id := qh.placed(t, "see you at 5")
	qh.app.composers[nameAlice] = ""
	qh.chats.receive(idAlice, true, "see you at 6")
	qh.tick()
	assert.Equal(t, StatePlaced, qh.status(t, id).State, "an empty box must stay empty for a while first")
	qh.clock.advance(emptyFor)
	qh.tick()
	assert.Equal(t, StateSentEdited, qh.status(t, id).State)
}

func TestQueueOutcomeCleared(t *testing.T) {
	qh := newQueueHarness(t)
	id := qh.placed(t, "maybe not")
	qh.app.composers[nameAlice] = ""
	qh.tick()
	qh.clock.advance(emptyFor / 2)
	qh.app.composers[nameAlice] = "maybe" // the user is editing it: not empty after all
	qh.tick()
	qh.app.composers[nameAlice] = ""
	qh.clock.advance(emptyFor / 2)
	qh.tick()
	assert.Equal(t, StatePlaced, qh.status(t, id).State, "the emptiness clock restarted")
	qh.clock.advance(emptyFor)
	qh.tick()
	assert.Equal(t, StateCleared, qh.status(t, id).State)
}

func TestQueueOutcomeReadsTheSavedDraftWhenTheChatIsNotOpen(t *testing.T) {
	qh := newQueueHarness(t)
	id := qh.placed(t, "later")
	qh.app.title = nameSomebody // the user moved to another chat; WhatsApp saved the draft
	qh.chats.drafts[idAlice] = "later"
	qh.clock.advance(time.Hour)
	qh.tick()
	assert.Equal(t, StatePlaced, qh.status(t, id).State)

	qh.chats.dErrs[idAlice] = store.ErrUnreadableDraft
	qh.clock.advance(time.Hour)
	qh.tick()
	assert.Equal(t, StatePlaced, qh.status(t, id).State, "an unreadable draft is not an empty box")

	delete(qh.chats.dErrs, idAlice)
	delete(qh.chats.drafts, idAlice)
	qh.tick()
	qh.clock.advance(emptyFor)
	qh.tick()
	assert.Equal(t, StateCleared, qh.status(t, id).State)
}

func TestQueueExpiry(t *testing.T) {
	qh := newQueueHarness(t)
	placed := qh.placed(t, "placed")
	qh.useWhatsApp()
	queued := qh.submit(t, idTeam, "queued")
	qh.clock.advance(queuedExpiry + time.Minute)
	qh.tick()
	assert.Equal(t, StateExpired, qh.status(t, queued.ID).State)
	assert.Equal(t, StatePlaced, qh.status(t, placed).State)
	qh.clock.advance(placedExpiry)
	qh.tick()
	assert.Equal(t, StateExpired, qh.status(t, placed).State)
	assert.Equal(t, "placed", qh.app.composers[nameAlice], "expiry never touches the box")

	all, err := qh.q.List(context.Background())
	require.NoError(t, err)
	require.Len(t, all, 1, "a draft finished in the last day is listed; one finished days ago is not")
	assert.Equal(t, placed, all[0].ID)
	qh.clock.advance(keepResolved)
	qh.tick()
	all, err = qh.q.List(context.Background())
	require.NoError(t, err)
	assert.Empty(t, all, "old drafts are deleted")
}

func TestQueueCancel(t *testing.T) {
	qh := newQueueHarness(t)
	qh.useWhatsApp()
	st := qh.submit(t, idTeam, "never mind")
	got, err := qh.q.Cancel(context.Background(), st.ID)
	require.NoError(t, err)
	assert.Equal(t, StateCanceled, got.State)
	qh.leaveAndSettle()
	qh.tick()
	assert.Equal(t, StateCanceled, qh.status(t, st.ID).State)
	assert.Zero(t, qh.sets(), "a canceled draft is never placed")

	_, err = qh.q.Cancel(context.Background(), st.ID)
	require.Error(t, err, "a canceled draft cannot be canceled again")
	_, err = qh.q.Cancel(context.Background(), 999)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no draft has id 999")
}

func TestQueueUnverifiedDraftIsNeverSetTwice(t *testing.T) {
	qh := newQueueHarness(t)
	qh.useWhatsApp()
	st := qh.submit(t, idTeam, "hello")
	qh.leaveAndSettle()
	qh.app.setFilter = func(s string) string { return s[:len(s)-1] }
	qh.tick()
	got := qh.status(t, st.ID)
	assert.Equal(t, StateFailed, got.State)
	assert.Contains(t, got.Reason, "did not verify")
	qh.tick()
	assert.Equal(t, 1, qh.sets())
}

func TestQueueWorkerWaitsForAnUnreachableWhatsApp(t *testing.T) {
	qh := newQueueHarness(t)
	qh.useWhatsApp()
	st := qh.submit(t, idAlice, "hi")
	qh.leaveAndSettle()
	qh.app.window = false
	qh.tick()
	got := qh.status(t, st.ID)
	assert.Equal(t, StateQueued, got.State)
	assert.Contains(t, got.Reason, "open a WhatsApp window")
	qh.app.window = true
	qh.tick()
	assert.Equal(t, StatePlaced, qh.status(t, st.ID).State)
}

func TestQueueWorkerFailsWhatWaitingCannotFix(t *testing.T) {
	qh := newQueueHarness(t)
	qh.useWhatsApp()
	st := qh.submit(t, idHidden, "hi") // its row is nowhere in the chat list
	qh.leaveAndSettle()
	qh.tick()
	got := qh.status(t, st.ID)
	assert.Equal(t, StateFailed, got.State)
	assert.Contains(t, got.Reason, "not visible")
}

func TestQueueFailsADraftLeftMidPlacement(t *testing.T) {
	qh := newQueueHarness(t)
	qh.useWhatsApp()
	st := qh.submit(t, idAlice, "hi")
	_, err := qh.q.db.ExecContext(context.Background(), `UPDATE drafts SET state = ? WHERE id = ?`, statePlacing, st.ID)
	require.NoError(t, err)
	assert.Equal(t, StateQueued, qh.status(t, st.ID).State, "mid-placement reads as queued")
	assert.Equal(t, reasonPlacing, qh.status(t, st.ID).Reason)
	qh.reopen(t) // the server stopped mid-draft
	qh.leaveAndSettle()
	qh.tick()
	got := qh.status(t, st.ID)
	assert.Equal(t, StateFailed, got.State)
	assert.Contains(t, got.Reason, "check the chat")
	assert.Zero(t, qh.sets(), "never placed again")
}

func TestQueueWaitsForAnotherPlacement(t *testing.T) {
	qh := newQueueHarness(t)
	qh.useWhatsApp()
	st := qh.submit(t, idAlice, "hi")
	// Another process holds the lock: a worker tick does not wait for it.
	unlock, err := acquire(context.Background(), qh.q.lockPath, 0, time.Millisecond, "test")
	require.NoError(t, err)
	qh.leaveAndSettle()
	qh.tick()
	assert.Equal(t, StateQueued, qh.status(t, st.ID).State, "the tick left it to the lock's holder")
	unlock()
	qh.tick()
	assert.Equal(t, StatePlaced, qh.status(t, st.ID).State)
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

	// A pause in use restarts the stretch; the hint then follows how long the draft has waited.
	qh.front = otherApp
	qh.q.sample()
	qh.useWhatsApp()
	qh.tick()
	got = qh.status(t, st.ID)
	assert.Zero(t, got.WhatsAppActiveFor)
	assert.Equal(t, maxRetryAfter, got.RetryAfter)
}

func TestQueueWithRealStoreWatchesTheFixture(t *testing.T) {
	s, err := store.Open(storetest.Build(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	qh := newQueueHarness(t)
	qh.d = New(s, *qh.env)
	st := qh.submit(t, storetest.ChatDirect, "hi")
	assert.Equal(t, StatePlaced, st.State)
	qh.tick()
	assert.Equal(t, StatePlaced, qh.status(t, st.ID).State, "the fixture's own messages predate the draft")
}

// A request that gives up waiting for the lock withdraws its draft only while
// the draft is still queued: one a worker picked up, or placed, is kept.
func TestQueueWithdrawsOnlyADraftStillQueued(t *testing.T) {
	qh := newQueueHarness(t)
	qh.useWhatsApp()
	ctx := context.Background()
	for _, s := range []State{statePlacing, StatePlaced} {
		st := qh.submit(t, idAlice, "hi")
		placedAt := map[State]int64{StatePlaced: 1}[s]
		_, err := qh.q.db.ExecContext(ctx, `UPDATE drafts SET state = ?, placed_at = ? WHERE id = ?`, s, placedAt, st.ID)
		require.NoError(t, err)
		require.NoError(t, qh.q.remove(st.ID, StateQueued))
		_, err = qh.q.get(ctx, st.ID)
		assert.NoError(t, err, "a %s draft is kept", s)
	}
	st := qh.submit(t, idAlice, "hi again")
	require.NoError(t, qh.q.remove(st.ID, StateQueued))
	_, err := qh.q.get(ctx, st.ID)
	assert.Error(t, err, "a queued draft is withdrawn")
}
