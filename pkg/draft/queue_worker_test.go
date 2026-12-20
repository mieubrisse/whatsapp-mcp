package draft

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swade1987/whatsapp-mcp/pkg/draft/ax"
)

// TestQueueOneSendAtATime: while a pressed message is being confirmed, nothing else is sent; the
// next goes once it is confirmed or found unconfirmed.
func TestQueueOneSendAtATime(t *testing.T) {
	qh := newQueueHarness(t)
	qh.app.onSend = nil // sent, but never shows up in WhatsApp's database
	first := qh.submit(t, idAlice, "1")
	second := qh.submit(t, idTeam, "2")
	qh.tick()
	qh.clock.advance(confirmTimeout / 2)
	qh.tick()
	assert.Equal(t, StateSending, qh.status(t, first.ID).State)
	assert.Equal(t, StateQueued, qh.status(t, second.ID).State)
	assert.Equal(t, 1, qh.presses())

	qh.clock.advance(confirmTimeout / 2)
	qh.tick()
	assert.Equal(t, StateUnconfirmed, qh.status(t, first.ID).State)
	assert.Equal(t, StateSending, qh.status(t, second.ID).State, "the next goes in the same pass")
	assert.Equal(t, 2, qh.presses(), "the unconfirmed one is never pressed again")
}

func TestQueueKeepsAGapBetweenSends(t *testing.T) {
	qh := newQueueHarness(t)
	first := qh.submit(t, idAlice, "1")
	second := qh.submit(t, idTeam, "2")
	qh.tick()
	qh.clock.advance(time.Second)
	qh.tick()
	assert.Equal(t, StateSent, qh.status(t, first.ID).State)
	got := qh.status(t, second.ID)
	assert.Equal(t, StateQueued, got.State)
	assert.Contains(t, got.Reason, "at least 5s apart")
	qh.clock.advance(minSendGap - time.Second)
	qh.tick()
	assert.Equal(t, StateSending, qh.status(t, second.ID).State)
}

// TestQueueHourlyCapMakesMessagesWait: over the cap, messages wait rather than being refused,
// and go once the oldest press leaves the hour.
func TestQueueHourlyCapMakesMessagesWait(t *testing.T) {
	qh := newQueueHarness(t)
	start := qh.clock.t
	for i := range maxSendsPerHour {
		at := start.Add(-sendWindow + time.Duration(i+1)*time.Minute)
		qh.exec(t, `INSERT INTO messages (chat_id, chat_name, text, state, queued_at, pressed_at, resolved_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, idTeam, nameTeam, fmt.Sprint(i), StateSent, millis(at), millis(at), millis(at))
	}
	st := qh.submit(t, idAlice, "over the cap")
	qh.tick()
	got := qh.status(t, st.ID)
	assert.Equal(t, StateQueued, got.State)
	assert.Contains(t, got.Reason, "30 messages were sent in the last hour")
	assert.Zero(t, qh.presses())

	qh.clock.advance(time.Minute)
	qh.tick()
	assert.Equal(t, StateSending, qh.status(t, st.ID).State)
}

// TestQueueFailsAMessageLeftMidSend: a server that stopped between marking a message sending and
// recording the press may have left its text in a box; it is failed, never tried again.
func TestQueueFailsAMessageLeftMidSend(t *testing.T) {
	qh := newQueueHarness(t)
	st := qh.submit(t, idAlice, "hi")
	qh.exec(t, `UPDATE messages SET state = ?, reason = ? WHERE id = ?`, StateSending, reasonSending, st.ID)
	qh.reopen(t)
	qh.tick()
	got := qh.status(t, st.ID)
	assert.Equal(t, StateFailed, got.State)
	assert.Contains(t, got.Reason, "check the chat")
	assert.False(t, qh.app.called(opSet), "never tried again")
}

// TestQueueNeverPressesARecordedMessageAgain: a message whose press was recorded is only ever
// confirmed after a restart, never sent again, however it ends.
func TestQueueNeverPressesARecordedMessageAgain(t *testing.T) {
	qh := newQueueHarness(t)
	st := qh.submit(t, idAlice, "hi")
	qh.exec(t, `UPDATE messages SET state = ?, pressed_at = ? WHERE id = ?`, StateSending, millis(qh.clock.t), st.ID)
	qh.reopen(t)
	qh.tick()
	assert.Equal(t, StateSending, qh.status(t, st.ID).State)
	qh.clock.advance(confirmTimeout)
	qh.tick()
	assert.Equal(t, StateUnconfirmed, qh.status(t, st.ID).State)
	assert.Zero(t, qh.presses())
	assert.False(t, qh.app.called(opSet))
}

func TestQueueUncertainPressIsConfirmedNotRetried(t *testing.T) {
	for _, shows := range []bool{true, false} {
		qh := newQueueHarness(t)
		qh.app.errs[opSend] = fmt.Errorf("%w: %w", ax.ErrPressUncertain, ax.AXError(-25200))
		qh.app.sendIgnored = !shows
		st := qh.submit(t, idAlice, "hi")
		qh.tick()
		got := qh.status(t, st.ID)
		assert.Equal(t, StateSending, got.State)
		assert.Contains(t, got.Reason, "may have been sent")
		qh.clock.advance(confirmTimeout)
		qh.tick()
		want := StateUnconfirmed
		if shows {
			want = StateSent
		}
		assert.Equal(t, want, qh.status(t, st.ID).State)
		assert.Equal(t, 1, qh.presses())
	}
}

// TestQueueNoSendButtonRetriesThenFails: a send button that is not there presses nothing and takes
// the text back out, says so in the reason, and is tried again, since it showed on other tries,
// until the tries run out.
func TestQueueNoSendButtonRetriesThenFails(t *testing.T) {
	qh := newQueueHarness(t)
	qh.app.errs[opSend] = fmt.Errorf("%w: send button", ax.ErrNotFound)
	st := qh.submit(t, idAlice, "hi")
	qh.tick()
	got := qh.status(t, st.ID)
	assert.Equal(t, StateQueued, got.State)
	assert.Contains(t, got.Reason, "send button")
	assert.Contains(t, got.Reason, "taken back out of chat")
	assert.Empty(t, qh.app.composers[nameAlice], "our text was taken back out")
	for i := 0; i < maxSendAttempts; i++ {
		qh.next()
	}
	got = qh.status(t, st.ID)
	assert.Equal(t, StateFailed, got.State)
	assert.Contains(t, got.Reason, fmt.Sprintf("gave up after %d tries", maxSendAttempts))
	assert.Contains(t, got.Reason, "none of it is left there")
	assert.Equal(t, maxSendAttempts, qh.presses(), "one look for the button per try")
	assert.Empty(t, qh.sentTexts(idAlice))
}

func TestQueueRecordFailurePressesNothing(t *testing.T) {
	qh := newQueueHarness(t)
	st := qh.submit(t, idAlice, "hi")
	// The row vanishes before the press is recorded: the hook's update finds nothing.
	qh.app.afterRead = func(a *fakeApp) {
		for _, c := range a.log {
			if c.op == opSet {
				qh.exec(t, `UPDATE messages SET state = ? WHERE id = ?`, StateCanceled, st.ID)
				a.afterRead = nil
				return
			}
		}
	}
	qh.tick()
	assert.Zero(t, qh.presses())
	assert.Empty(t, qh.app.composers[nameAlice])
}

func TestQueueRetriesAFailureThatMayPassThenGivesUp(t *testing.T) {
	qh := newQueueHarness(t)
	qh.app.linkTitle["447700900001"] = nameElse // the link opens the wrong chat
	st := qh.submit(t, idAlice, "hi")
	qh.tick()
	got := qh.status(t, st.ID)
	assert.Equal(t, StateQueued, got.State)
	assert.Contains(t, got.Reason, "try 1 of 3 failed")
	qh.tick()
	assert.Contains(t, qh.status(t, st.ID).Reason, "try 2 of 3 failed")
	qh.tick()
	got = qh.status(t, st.ID)
	assert.Equal(t, StateFailed, got.State)
	assert.Contains(t, got.Reason, "gave up after 3 tries")
	assert.False(t, qh.app.called(opSet), "the box was never touched")
}

// TestQueueWaitsDoNotUseUpTries: waiting (WhatsApp in front) is not a failed try.
func TestQueueWaitsDoNotUseUpTries(t *testing.T) {
	qh := newQueueHarness(t)
	qh.useWhatsApp()
	st := qh.submit(t, idAlice, "hi")
	for range 2 * maxSendAttempts {
		qh.next()
	}
	assert.Equal(t, StateQueued, qh.status(t, st.ID).State)
	qh.leaveAndSettle()
	qh.tick()
	assert.Equal(t, StateSending, qh.status(t, st.ID).State)
}

// TestQueueTextLeftFailsAtOnce: a send stopped after the set, with the text not removable, fails
// for good with a warning, since the text may be in the box.
func TestQueueTextLeftFailsAtOnce(t *testing.T) {
	qh := newQueueHarness(t)
	qh.app.setFilter = func(s string) string { return s + "!" } // never reads back exactly
	st := qh.submit(t, idAlice, "hi")
	qh.tick()
	got := qh.status(t, st.ID)
	assert.Equal(t, StateFailed, got.State)
	assert.Contains(t, got.Reason, "ask the user to check the chat")
	qh.next()
	assert.Equal(t, 1, countOp(qh.app.ops(), opSet))
}

func TestQueueLeavesThePassToAnotherProcess(t *testing.T) {
	qh := newQueueHarness(t)
	st := qh.submit(t, idAlice, "hi")
	unlock, err := acquire(context.Background(), qh.q.lockPath, 0, time.Millisecond, "test")
	require.NoError(t, err)
	qh.tick()
	assert.Equal(t, StateQueued, qh.status(t, st.ID).State, "the tick left it to the lock's holder")
	assert.False(t, qh.app.called("HasWindow"))
	unlock()
	qh.tick()
	assert.Equal(t, StateSending, qh.status(t, st.ID).State)
}

// TestAttemptSendsTheTextCurrentWhenItStarts: the text is read after the message is marked
// sending, so an update that landed just before is the one sent, and one just after is refused.
func TestAttemptSendsTheTextCurrentWhenItStarts(t *testing.T) {
	ctx := context.Background()
	qh := newQueueHarness(t)
	st := qh.submit(t, idAlice, "v1")
	_, err := qh.q.Update(ctx, st.ID, "v2")
	require.NoError(t, err)
	var lateErr error
	qh.app.afterRead = func(a *fakeApp) {
		a.afterRead = nil
		_, lateErr = qh.q.Update(ctx, st.ID, "v3")
	}
	qh.tick()
	require.Error(t, lateErr)
	assert.Contains(t, lateErr.Error(), "being sent now")
	assert.Equal(t, []string{"v2"}, qh.sentTexts(idAlice))
}

// TestQueueTakesBackARecordedPressThatDidNotHappen: when the last checks fail after the press is
// recorded, the record is taken back, so the message is not counted as pressed.
func TestQueueTakesBackARecordedPressThatDidNotHappen(t *testing.T) {
	qh := newQueueHarness(t)
	afterSet := 0
	qh.env.Frontmost = func() string {
		qh.app.mu.Lock()
		set := slices.ContainsFunc(qh.app.log, func(c call) bool { return c.op == opSet })
		qh.app.mu.Unlock()
		if set {
			afterSet++
			if afterSet == 2 { // the checks repeated after the record
				return ax.BundleID
			}
		}
		return otherApp
	}
	st := qh.submit(t, idAlice, "hi")
	qh.tick()
	got := qh.status(t, st.ID)
	assert.Zero(t, qh.presses())
	assert.True(t, got.PressedAt.IsZero(), "the recorded press was taken back")
	assert.Equal(t, StateQueued, got.State, "nothing was pressed and our text was removed, so it waits and is tried again")
	assert.Equal(t, reasonInUse, got.Reason)
	assert.Empty(t, qh.app.composers[nameAlice])
}

// TestRunSendsWithTheWatchRequired: in the production configuration (the watch required, as
// DefaultEnv sets it), Run's watcher feeds the same record the send checks, so a queued message
// goes out without any tick-driven sampling.
func TestRunSendsWithTheWatchRequired(t *testing.T) {
	h := newHarness(t)
	h.env.front = newForeground(time.Now)
	h.env.SaveSettle = time.Second
	q, err := OpenQueue(t.TempDir(), h.env, func() (*Sender, error) {
		h.d.env = *h.env
		return h.d, nil
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = q.Close() })
	_, err = q.Submit(context.Background(), idAlice, "hi")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		q.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	require.Eventually(t, func() bool {
		h.app.mu.Lock()
		defer h.app.mu.Unlock()
		return slices.ContainsFunc(h.app.log, func(c call) bool { return c.op == opSend })
	}, 3*queueTick, 50*time.Millisecond)
}

// TestUserSendingOurTextIsNeverSentAgain: the user brings WhatsApp forward
// while the server's text sits in the box, before or after the press is
// recorded, and sends it themselves. The last checks stop the press, the box
// is found empty, and the message is confirmed from WhatsApp's database, never
// sent a second time.
func TestUserSendingOurTextIsNeverSentAgain(t *testing.T) {
	for name, at := range map[string]int{"before the record": 1, "after the record": 2} {
		t.Run(name, func(t *testing.T) {
			qh := newQueueHarness(t)
			afterSet := 0
			qh.env.Frontmost = func() string {
				qh.app.mu.Lock()
				defer qh.app.mu.Unlock()
				if !slices.ContainsFunc(qh.app.log, func(c call) bool { return c.op == opSet }) {
					return otherApp
				}
				afterSet++
				if afterSet != at {
					return otherApp
				}
				if box := qh.app.composers[qh.app.title]; box != "" && qh.app.onSend != nil {
					qh.app.onSend(qh.app.title, box) // the user presses Enter
				}
				qh.app.composers[qh.app.title] = ""
				return ax.BundleID
			}
			st := qh.submit(t, idAlice, "on my way")
			qh.tick()
			for range 5 {
				qh.leaveAndSettle()
				qh.next()
			}
			assert.Equal(t, []string{"on my way"}, qh.sentTexts(idAlice), "sent once, by the user")
			assert.Equal(t, StateSent, qh.status(t, st.ID).State)
			assert.False(t, qh.app.called(opSend), "the server pressed nothing")
		})
	}
}

// frontAfterSet has WhatsApp come forward on the first frontmost check after
// the text is set, which stops the press, and runs user there first.
func frontAfterSet(qh *queueHarness, user func(a *fakeApp)) {
	done := false
	qh.env.Frontmost = func() string {
		qh.app.mu.Lock()
		defer qh.app.mu.Unlock()
		if done || !slices.ContainsFunc(qh.app.log, func(c call) bool { return c.op == opSet }) {
			return otherApp
		}
		done = true
		user(qh.app)
		return ax.BundleID
	}
}

// setsOf counts the times text was set in a message box.
func setsOf(a *fakeApp, text string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := 0
	for _, c := range a.log {
		if c.op == opSet && c.arg == text {
			n++
		}
	}
	return n
}

// TestUserDeletingOurTextIsNeverSetAgain: the user deletes the server's text
// from the box rather than sending it. The server cannot tell that from a
// send, so the message ends unconfirmed, and the text is never set again.
func TestUserDeletingOurTextIsNeverSetAgain(t *testing.T) {
	qh := newQueueHarness(t)
	frontAfterSet(qh, func(a *fakeApp) { a.composers[a.title] = "" })
	st := qh.submit(t, idAlice, "on my way")
	qh.tick()
	for range 3 {
		qh.leaveAndSettle()
		qh.next()
	}
	qh.clock.advance(confirmTimeout)
	qh.tick()
	assert.Equal(t, StateUnconfirmed, qh.status(t, st.ID).State)
	assert.Empty(t, qh.sentTexts(idAlice))
	assert.Equal(t, 1, setsOf(qh.app, "on my way"), "set once, never again")
}

// TestUserSendingJustBeforeOurClearIsNotSentAgain: a check stops the press,
// and the user sends the text in the moment between the server's last read
// of the box and its emptying it, so the server sees its own clear succeed.
// The next try finds the message in the chat and does not send it again.
func TestUserSendingJustBeforeOurClearIsNotSentAgain(t *testing.T) {
	qh := newQueueHarness(t)
	frontAfterSet(qh, func(a *fakeApp) {
		a.setFilter = func(s string) string {
			if box := a.composers[a.title]; s == "" && box != "" && a.onSend != nil {
				a.onSend(a.title, box) // the user presses Return first
			}
			return s
		}
	})
	st := qh.submit(t, idAlice, "on my way")
	qh.tick()
	for range 3 {
		qh.leaveAndSettle()
		qh.next()
	}
	got := qh.status(t, st.ID)
	assert.Equal(t, StateSent, got.State)
	assert.Equal(t, reasonFound, got.Reason)
	assert.Equal(t, []string{"on my way"}, qh.sentTexts(idAlice), "sent once, by the user")
	assert.Equal(t, 1, setsOf(qh.app, "on my way"), "set once, never again")
}
