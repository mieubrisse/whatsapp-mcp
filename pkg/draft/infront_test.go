package draft

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swade1987/whatsapp-mcp/pkg/draft/ax"
)

// newFrontHarness is a harness with WhatsApp in front, the user reading chat
// open, and the Mac not used for ten minutes.
func newFrontHarness(t *testing.T, open string) *harness {
	t.Helper()
	h := newHarness(t)
	h.front, h.idle = ax.BundleID, 600
	h.app.title = open
	return h
}

// types models the user typing s: it lands in the open chat's box, after what
// is there, and the Mac has just been used.
func (h *harness) types(s string) {
	h.app.composers[h.app.title] += s
	h.idle = 0
}

// opens returns the rows pressed, in order.
func (h *harness) opens() []string { return h.app.pressed() }

// TestInFrontSendsInTheOpenChat: with WhatsApp in front and the box of the open chat empty, a
// message to that chat is sent, with nothing opened.
func TestInFrontSendsInTheOpenChat(t *testing.T) {
	h := newFrontHarness(t, nameAlice)
	require.NoError(t, h.send(idAlice, "hello"))
	assert.Equal(t, []string{"hello"}, h.sentTexts(idAlice))
	assert.False(t, h.navigated())
	assert.Equal(t, nameAlice, h.app.title)
}

// TestInFrontSwitchesAndGoesBack: a message to another chat opens it by its row, never by link,
// and afterwards the chat the user was reading is open again.
func TestInFrontSwitchesAndGoesBack(t *testing.T) {
	h := newFrontHarness(t, nameSomebody)
	require.NoError(t, h.send(idAlice, "hello"))
	assert.Equal(t, []string{"hello"}, h.sentTexts(idAlice))
	assert.False(t, h.app.called("OpenLink"), "the link erases a saved draft")
	assert.Equal(t, []string{nameAlice, nameSomebody}, h.opens())
	assert.Equal(t, nameSomebody, h.app.title, "back on the user's chat")
}

// TestInFrontTextInTheBoxWaits: any text in the open box, in the message's own chat or another,
// saved as a draft or not, even the message's own words, makes the message wait, untouched.
func TestInFrontTextInTheBoxWaits(t *testing.T) {
	for _, open := range []string{nameAlice, nameTeam} {
		for _, box := range []string{usersWords, "hello", " "} {
			h := newFrontHarness(t, open)
			h.app.composers[open] = box
			h.chats.drafts[idTeam] = map[string]string{nameTeam: box}[open]
			err := h.send(idAlice, "hello")
			require.ErrorIs(t, err, ErrBoxHasText, "open %q, box %q", open, box)
			assert.True(t, waits(err))
			assert.False(t, h.navigated())
			assert.False(t, h.app.called(opSet))
			assert.False(t, h.app.called(opSend))
			assert.Equal(t, box, h.app.composers[open])
		}
	}
}

// TestInFrontNoMessageBoxWaits: a chat open with no message box (a voice note being recorded, say)
// is not an empty box.
func TestInFrontNoMessageBoxWaits(t *testing.T) {
	h := newFrontHarness(t, nameSomebody)
	h.app.noBox = true
	require.ErrorIs(t, h.send(idAlice, "x"), ErrInUse)
	assert.False(t, h.navigated())
}

// TestInFrontNoChatOpen: with no chat open there is nothing to lose and nothing to go back to.
func TestInFrontNoChatOpen(t *testing.T) {
	h := newFrontHarness(t, "")
	require.NoError(t, h.send(idAlice, "x"))
	assert.Equal(t, []string{nameAlice}, h.opens())
}

// TestInFrontWaitsForAPause: the open chat needs frontQuiet without input, and another chat
// saveSettle, since WhatsApp may still be saving a draft the user left behind.
func TestInFrontWaitsForAPause(t *testing.T) {
	for _, c := range []struct {
		open string
		idle time.Duration
		ok   bool
	}{
		{nameAlice, frontQuiet - 500*time.Millisecond, false},
		{nameAlice, frontQuiet + time.Second, true},
		{nameSomebody, saveSettle - 500*time.Millisecond, false},
		{nameSomebody, saveSettle + time.Second, true},
	} {
		h := newFrontHarness(t, c.open)
		h.idle = c.idle.Seconds()
		err := h.send(idAlice, "x")
		if c.ok {
			require.NoError(t, err, "%q after %s", c.open, c.idle)
			continue
		}
		require.ErrorIs(t, err, ErrInUse, "%q after %s", c.open, c.idle)
		assert.False(t, h.navigated())
		assert.False(t, h.app.called(opSet))
	}

	h := newFrontHarness(t, nameAlice)
	h.env.IdleSeconds = func() (float64, error) { return 0, errors.New("no ioreg") }
	require.ErrorIs(t, h.send(idAlice, "x"), ErrInUse)
	assert.False(t, h.app.called(opSet))
}

// TestInFrontNothingOpenedOffScreen: the list is not scrolled, nor Archived opened, under the
// user: a chat off screen waits, alone, and so does every other chat when the user's own is off
// screen, since there would be no way back.
func TestInFrontNothingOpenedOffScreen(t *testing.T) {
	check := func(h *harness, id int64) {
		t.Helper()
		err := h.send(id, "x")
		require.ErrorIs(t, err, ErrRowOffScreen)
		require.NotErrorIs(t, err, ErrCannotSend, "it waits, and does not fail")
		assert.True(t, waits(err))
		assert.False(t, h.navigated())
		assert.False(t, h.app.called(opScroll))
		assert.False(t, h.app.called(opSet))
	}
	check(newFrontHarness(t, nameSomebody), idHidden)
	check(newFrontHarness(t, nameSomebody), idOldGroup)
	check(newFrontHarness(t, nameHidden), idAlice)
	check(newFrontHarness(t, nameTwin), idAlice) // two rows with the user's chat's name
}

// TestInFrontTargetDraftWaits: a saved draft in the message's chat makes it wait, the message's own
// text included.
func TestInFrontTargetDraftWaits(t *testing.T) {
	h := newFrontHarness(t, nameSomebody)
	require.ErrorIs(t, h.send(idDave, daveDraft), ErrChatHasText)
	assert.False(t, h.navigated())
	// One WhatsApp had not saved yet shows in the box once the chat is open.
	h = newFrontHarness(t, nameSomebody)
	h.app.restore[nameAlice], h.app.restoreReads = usersWords, 2
	require.ErrorIs(t, h.send(idAlice, "x"), ErrChatHasText)
	assert.Equal(t, usersWords, h.app.composers[nameAlice])
	assert.False(t, h.app.called(opSet))
}

// TestInFrontTypingMidSend: the user starts typing at each point of a send. Whatever the point,
// what they typed is in a box, whole, and neither it nor the message is sent.
func TestInFrontTypingMidSend(t *testing.T) {
	const typed = "wait, no"
	after := func(h *harness, op string, nth int) func(*fakeApp) {
		done := false
		return func(a *fakeApp) {
			n := 0
			for _, c := range a.log {
				if c.op == op {
					n++
				}
			}
			if !done && n >= nth {
				done = true
				h.types(typed)
			}
		}
	}
	// stopped has the user stop typing a moment after they started, so the
	// message's text can be taken out.
	stopped := func(h *harness) {
		reads := 0
		h.env.IdleSeconds = func() (float64, error) {
			if h.idle > 0 {
				return h.idle, nil
			}
			reads++
			return float64(reads) / 10, nil
		}
	}
	for name, plant := range map[string]func(h *harness){
		"before the set":          func(h *harness) { h.app.afterRead = after(h, "ComposerValue", 3) },
		"as the box is set":       func(h *harness) { h.app.beforeSet = after(h, "ComposerValue", 1) },
		"after the set":           func(h *harness) { h.app.afterRead = after(h, opSet, 1) },
		"while the button is due": func(h *harness) { h.app.afterRead = after(h, opButton, 1) },
		"straight before a press": func(h *harness) { h.app.beforeSend = after(h, opButton, 1) },
	} {
		for _, open := range []string{nameAlice, nameSomebody} {
			t.Run(name+" "+open, func(t *testing.T) {
				h := newFrontHarness(t, open)
				h.env.Timeout = time.Second
				stopped(h)
				plant(h)
				err := h.send(idAlice, "hello")
				require.Error(t, err)
				require.NotErrorIs(t, err, ErrTextLeft)
				assert.Empty(t, h.sentTexts(idAlice))
				assert.Equal(t, h.recorded, h.undone, "no press record stands")
				total := ""
				for _, box := range h.app.composers {
					total += box
				}
				assert.Equal(t, typed, total, "their words alone, whole")
				assert.Equal(t, typed, h.app.composers[h.app.title], "in the chat in front of them")
			})
		}
	}
}

// TestInFrontTypingInsideTheTextIsLeftAlone: words typed inside the message's text cannot be told
// apart from it, so the box is left as it is and the message fails with a warning.
func TestInFrontTypingInsideTheTextIsLeftAlone(t *testing.T) {
	h := newFrontHarness(t, nameAlice)
	h.app.beforeSend = func(a *fakeApp) { a.composers[nameAlice], h.idle = "he, wait, llo", 1 }
	require.ErrorIs(t, h.send(idAlice, "hello"), ErrTextLeft)
	assert.Equal(t, "he, wait, llo", h.app.composers[nameAlice])
	assert.Empty(t, h.sentTexts(idAlice))
}

// TestInFrontSentByTheUserIsNotSentAgain: the user presses Return on the message's text.
func TestInFrontSentByTheUserIsNotSentAgain(t *testing.T) {
	h := newFrontHarness(t, nameAlice)
	h.app.beforeSend = func(a *fakeApp) { a.composers[nameAlice], h.idle = "", 0 }
	require.ErrorIs(t, h.send(idAlice, "hello"), ErrMaybeSent)
}

// TestInFrontMouseUseMidSendStopsIt: input that leaves no text (the mouse, a scroll) stops the send
// too, takes the text out, and goes back to the user's chat.
func TestInFrontMouseUseMidSendStopsIt(t *testing.T) {
	h := newFrontHarness(t, nameSomebody)
	h.app.afterRead = func(a *fakeApp) {
		if a.composers[nameAlice] != "" {
			h.idle = 0
		}
	}
	err := h.send(idAlice, "hello")
	require.ErrorIs(t, err, ErrInUse)
	require.ErrorIs(t, err, errRemoved)
	assert.Empty(t, h.sentTexts(idAlice))
	assert.Empty(t, h.app.composers[nameAlice])
	assert.Equal(t, nameSomebody, h.app.title)
}

// TestInFrontInputAnyTimeSinceTheStartStopsIt: a pause as long as frontQuiet after an input mid-send
// does not make up for it.
func TestInFrontInputAnyTimeSinceTheStartStopsIt(t *testing.T) {
	h := newFrontHarness(t, nameAlice)
	h.env.FrontQuiet = time.Millisecond
	h.env.SavedRecheck = 20 * time.Millisecond
	touched := time.Now().Add(-time.Hour)
	h.env.IdleSeconds = func() (float64, error) { return time.Since(touched).Seconds(), nil }
	h.chats.afterSaved = func(*fakeChats, int64) {
		if touched.Before(time.Now().Add(-time.Minute)) {
			touched = time.Now() // once, well over FrontQuiet before the next check
		}
	}
	require.ErrorIs(t, h.send(idAlice, "x"), ErrInUse)
	assert.False(t, h.app.called(opSet))
}

// TestInFrontLeavingWhatsAppMidSendStopsIt: the rules the send began with no longer fit.
func TestInFrontLeavingWhatsAppMidSendStopsIt(t *testing.T) {
	h := newFrontHarness(t, nameSomebody)
	h.app.onPress = func(*fakeApp) { h.front = otherApp }
	require.ErrorIs(t, h.send(idAlice, "x"), ErrInUse)
	assert.False(t, h.app.called(opSet))
	assert.Equal(t, nameSomebody, h.app.title, "and the user's chat is open again")
}

// TestInFrontGoesBackOnlyFromAnEmptyBox: the user's chat is not reopened over text in the box, nor
// once they have opened a chat themselves.
func TestInFrontGoesBackOnlyFromAnEmptyBox(t *testing.T) {
	h := newFrontHarness(t, nameSomebody)
	h.app.onSend = func(string, string) { h.app.setAfterSend = "next thought" }
	require.NoError(t, h.send(idAlice, "x"))
	assert.Equal(t, nameAlice, h.app.title)
	assert.Equal(t, "next thought", h.app.composers[nameAlice])
	assert.Equal(t, []string{nameAlice}, h.opens())

	h = newFrontHarness(t, nameSomebody)
	h.app.onSend = func(string, string) { h.app.title = nameTeam }
	require.NoError(t, h.send(idAlice, "x"))
	assert.Equal(t, nameTeam, h.app.title)
	assert.Equal(t, []string{nameAlice}, h.opens())
}

// TestInFrontWaitForTheButtonIsShort: the text sits in a box the user may type in.
func TestInFrontWaitForTheButtonIsShort(t *testing.T) {
	e := Env{Timeout: 5 * time.Second, try: &sendTry{}}
	assert.Equal(t, 5*time.Second, e.sendButtonWait())
	e.try.inFront = true
	assert.Equal(t, frontButtonWait, e.sendButtonWait())
}

// TestBackgroundSetAndPressReadTheBoxFirst: in the background too, a box that changes straight
// before the set or the press is neither written over nor sent.
func TestBackgroundSetAndPressReadTheBoxFirst(t *testing.T) {
	h := newHarness(t)
	h.app.beforeSet = func(a *fakeApp) { a.composers[nameAlice] = usersWords }
	require.ErrorIs(t, h.send(idAlice, "x"), ErrChatHasText)
	assert.Equal(t, usersWords, h.app.composers[nameAlice])

	h = newHarness(t)
	h.app.beforeSend = func(a *fakeApp) { a.composers[nameAlice] += "!" }
	err := h.send(idAlice, "x")
	require.ErrorIs(t, err, ErrTextLeft)
	require.NotErrorIs(t, err, ErrNoSendButton)
	require.NotErrorIs(t, err, ErrMaybeSent)
	assert.Equal(t, "x!", h.app.composers[nameAlice])
	assert.Empty(t, h.sentTexts(idAlice))
}

func TestWithoutOurs(t *testing.T) {
	for _, c := range []struct {
		box, ours, want string
		ok              bool
	}{
		{"hi", "hi", "", true},
		{"hi there", "hi", " there", true},
		{"oh hi", "hi", "oh ", true},
		{"aaa", "aa", "a", true},    // either way the same is left
		{"abxab", "ab", "", false},  // "xab" or "abx": not told apart
		{"h!i", "hi", "", false},    // typed inside
		{"hello", "bye", "", false}, // not there
	} {
		got, ok := withoutOurs(c.box, c.ours)
		assert.Equal(t, c.ok, ok, c.box)
		if ok {
			assert.Equal(t, c.want, got, c.box)
		}
	}
}

// TestQueueSendsInFront: the queue sends with WhatsApp in front, and a chat off screen holds up
// only its own messages.
func TestQueueSendsInFront(t *testing.T) {
	qh := newQueueHarness(t)
	qh.front, qh.idle = ax.BundleID, 600
	hidden := qh.submit(t, idHidden, "one")
	team := qh.submit(t, idTeam, "two")
	qh.tick()
	assert.Equal(t, reasonOffScreen, qh.status(t, hidden.ID).Reason)
	assert.Equal(t, StateSending, qh.status(t, team.ID).State)
	assert.Equal(t, []string{"two"}, qh.sentTexts(idTeam))
	assert.Equal(t, nameSomebody, qh.app.title)
	qh.next()
	assert.Equal(t, StateSent, qh.status(t, team.ID).State)
	assert.Equal(t, StateQueued, qh.status(t, hidden.ID).State)
}
