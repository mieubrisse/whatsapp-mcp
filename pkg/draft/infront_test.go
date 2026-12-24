package draft

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swade1987/whatsapp-mcp/pkg/draft/ax"
)

// hello is the message sent in most of these tests, and helloAndMore and
// helloBang the same with something typed after it.
const (
	hello        = "hello"
	helloAndMore = hello + "ok"
	helloBang    = hello + "!"
)

// newFrontHarness is a harness with WhatsApp in front, the user reading chat
// open, and the Mac not used for ten minutes.
func newFrontHarness(t *testing.T, open string) *harness {
	t.Helper()
	h := newHarness(t)
	h.front, h.idle = ax.BundleID, 600
	h.app.title = open
	h.app.selectedTwice = true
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
	require.NoError(t, h.send(idAlice, hello))
	assert.Equal(t, []string{hello}, h.sentTexts(idAlice))
	assert.False(t, h.navigated())
	assert.Equal(t, nameAlice, h.app.title)
}

// TestInFrontSwitchesAndGoesBack: a message to another chat opens it by its row, never by link,
// and afterwards the chat the user was reading is open again.
func TestInFrontSwitchesAndGoesBack(t *testing.T) {
	h := newFrontHarness(t, nameSomebody)
	require.NoError(t, h.send(idAlice, hello))
	assert.Equal(t, []string{hello}, h.sentTexts(idAlice))
	assert.False(t, h.app.called("OpenLink"), "the link erases a saved draft")
	assert.Equal(t, []string{nameAlice, nameSomebody}, h.opens())
	assert.Equal(t, nameSomebody, h.app.title, "back on the user's chat")
}

// TestInFrontTextInTheBoxWaits: any text in the open box, in the message's own chat or another,
// saved as a draft or not, even the message's own words, makes the message wait, untouched.
func TestInFrontTextInTheBoxWaits(t *testing.T) {
	for _, open := range []string{nameAlice, nameTeam} {
		for _, box := range []string{usersWords, hello, " "} {
			h := newFrontHarness(t, open)
			h.app.composers[open] = box
			h.chats.drafts[idTeam] = map[string]string{nameTeam: box}[open]
			err := h.send(idAlice, hello)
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
	require.ErrorIs(t, h.send(idAlice, "x"), ErrUnavailable)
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
	// Two chats have the name of the user's, and one is on screen: it may not be theirs.
	h := newFrontHarness(t, nameTwin)
	h.app.mainRows = []string{nameAlice, nameTwin}
	check(h, idAlice)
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
				err := h.send(idAlice, hello)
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
	require.ErrorIs(t, h.send(idAlice, hello), ErrTextLeft)
	assert.Equal(t, "he, wait, llo", h.app.composers[nameAlice])
	assert.Empty(t, h.sentTexts(idAlice))
}

// TestInFrontSentByTheUserIsNotSentAgain: the user presses Return on the message's text.
func TestInFrontSentByTheUserIsNotSentAgain(t *testing.T) {
	h := newFrontHarness(t, nameAlice)
	h.app.beforeSend = func(a *fakeApp) { a.composers[nameAlice], h.idle = "", 0 }
	require.ErrorIs(t, h.send(idAlice, hello), ErrMaybeSent)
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
	err := h.send(idAlice, hello)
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
	const ours = "yo"
	for _, c := range []struct {
		box, ours, want string
		ok              bool
	}{
		{ours, ours, "", true},
		{"yo there", ours, " there", true},
		{"oh yo", ours, "oh ", true},
		{"aaa", "aa", "a", true},   // either way the same is left
		{"abxab", "ab", "", false}, // "xab" or "abx": not told apart
		{"oh yo then", ours, "oh  then", true},
		{"ababa", "aba", "", false},        // "ba" or "ab"
		{"y!o", ours, "", false},           // typed inside
		{hello, "bye", "", false},          // not there
		{"look here", "ok", "", false},     // a word of the user's
		{"look, ok", "ok", "look, ", true}, // that word, and ours
		{"éyo there", ours, "", false},
		{"yo there yours", ours, " there yours", true},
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

// TestInFrontNothingSentWhileTheMicrophoneIsInUse: the user may be dictating, which is no input
// until the words land, or recording a voice note in the open chat.
func TestInFrontNothingSentWhileTheMicrophoneIsInUse(t *testing.T) {
	h := newFrontHarness(t, nameSomebody)
	h.mic = true
	require.ErrorIs(t, h.send(idAlice, "x"), ErrMicInUse)
	assert.False(t, h.navigated())

	h = newFrontHarness(t, nameSomebody)
	h.env.MicInUse = func() (bool, error) { return false, errors.New("no CoreAudio") }
	require.ErrorIs(t, h.send(idAlice, "x"), ErrMicInUse)
	assert.False(t, h.navigated())

	h = newFrontHarness(t, nameAlice)
	h.mic = true
	require.ErrorIs(t, h.send(idAlice, "x"), ErrMicInUse)
	assert.False(t, h.app.called(opSet))
}

// TestInFrontReturnBeforeTheReadBack: the user types beside the message's text and presses Return
// before the server has read it back. The message has gone, with their words, so it is not sent again.
func TestInFrontReturnBeforeTheReadBack(t *testing.T) {
	for name, landed := range map[string]string{"read once with theirs": helloAndMore, "never read": ""} {
		t.Run(name, func(t *testing.T) {
			qh := newQueueHarness(t)
			qh.front, qh.idle, qh.app.title = ax.BundleID, 600, nameAlice
			sent := func() { qh.chats.receive(idAlice, true, helloAndMore) }
			qh.app.setFilter = func(string) string {
				qh.idle = 0
				if landed == "" {
					sent()
				}
				return landed
			}
			qh.app.afterRead = func(a *fakeApp) {
				if a.composers[nameAlice] == helloAndMore {
					a.composers[nameAlice] = ""
					sent()
				}
			}
			st := qh.submit(t, idAlice, hello)
			qh.tick()
			qh.idle, qh.app.setFilter = 600, nil
			for range 4 {
				qh.next()
			}
			assert.Equal(t, []string{helloAndMore}, qh.sentTexts(idAlice))
			assert.NotEqual(t, StateQueued, qh.status(t, st.ID).State)
		})
	}
}

// TestInFrontTextThatNeverLandsIsTriedAgain: an empty box with no input is WhatsApp ignoring the
// set, not the user sending the text.
func TestInFrontTextThatNeverLandsIsTriedAgain(t *testing.T) {
	h := newFrontHarness(t, nameAlice)
	h.app.setFilter = func(string) string { return "" }
	err := h.send(idAlice, hello)
	require.ErrorIs(t, err, errRemoved)
	require.NotErrorIs(t, err, ErrMaybeSent)
}

// atText runs do once, the nth time the open chat's box is read holding box.
func atText(box string, nth int, do func(a *fakeApp)) func(*fakeApp) {
	seen := 0
	return func(a *fakeApp) {
		if a.composers[a.title] != box {
			return
		}
		seen++
		if seen == nth {
			do(a)
		}
	}
}

// typesThen has the user type "!" after the message's text once it has read back, and runs do the
// second time the server reads that.
func (h *harness) typesThen(do func(a *fakeApp)) {
	typed := atText(hello, 1, func(*fakeApp) { h.types("!") })
	then := atText(helloBang, 2, do)
	h.app.afterRead = func(a *fakeApp) { then(a); typed(a) }
}

// TestInFrontTypingWithoutAPause: a user who never stops typing, or keeps moving the mouse, still
// has the message's text taken out from beside theirs, so the message waits rather than failing.
func TestInFrontTypingWithoutAPause(t *testing.T) {
	h := newFrontHarness(t, nameAlice)
	h.typesThen(func(*fakeApp) {})
	err := h.send(idAlice, hello) // the idle time stays 0
	require.ErrorIs(t, err, ErrInUse)
	require.NotErrorIs(t, err, ErrTextLeft)
	assert.Equal(t, "!", h.app.composers[nameAlice])
}

// TestInFrontTakingTextOutWaitsForAPause: but a pause is waited for first.
func TestInFrontTakingTextOutWaitsForAPause(t *testing.T) {
	h := newFrontHarness(t, nameAlice)
	h.env.Timeout = 2 * time.Second
	h.typesThen(func(*fakeApp) {})
	reads := 0
	h.env.IdleSeconds = func() (float64, error) {
		if h.idle > 0 {
			return h.idle, nil
		}
		reads++
		return float64(reads) / 10, nil
	}
	h.app.beforeSet = func(a *fakeApp) {
		if a.composers[nameAlice] == helloBang {
			assert.GreaterOrEqual(t, float64(reads)/10, typingPause.Seconds())
		}
	}
	require.ErrorIs(t, h.send(idAlice, hello), errRemoved)
	assert.Equal(t, "!", h.app.composers[nameAlice])
}

// TestInFrontReturnWhileTakingTextOut: the user sends the message's text with theirs while the
// server waits to take it out.
func TestInFrontReturnWhileTakingTextOut(t *testing.T) {
	h := newFrontHarness(t, nameAlice)
	h.typesThen(func(a *fakeApp) { a.composers[nameAlice] = "" })
	require.ErrorIs(t, h.send(idAlice, hello), ErrMaybeSent)
}

// TestInFrontSwitchWhileTakingTextOut: the user opens another chat meanwhile, whose box is not
// touched whatever it holds.
func TestInFrontSwitchWhileTakingTextOut(t *testing.T) {
	h := newFrontHarness(t, nameAlice)
	h.app.composers[nameTeam] = helloBang
	h.typesThen(func(a *fakeApp) { a.title = nameTeam })
	require.ErrorIs(t, h.send(idAlice, hello), ErrTextLeft)
	assert.Equal(t, helloBang, h.app.composers[nameTeam])
}

// TestInFrontTypingAsTheBoxIsEmptied: the mouse stops the send, and the user types just as the
// message's text is taken back.
func TestInFrontTypingAsTheBoxIsEmptied(t *testing.T) {
	h := newFrontHarness(t, nameAlice)
	h.app.afterRead = atText(hello, 1, func(*fakeApp) { h.idle = 0 })
	h.app.beforeSet = func(a *fakeApp) {
		if a.composers[nameAlice] == hello {
			a.composers[nameAlice] = "hello, no"
		}
	}
	err := h.send(idAlice, hello)
	require.ErrorIs(t, err, errRemoved)
	assert.Equal(t, ", no", h.app.composers[nameAlice])
}

// TestInFrontAStoppingServerGoesBack: the server is told to stop as the message goes out.
func TestInFrontAStoppingServerGoesBack(t *testing.T) {
	h := newFrontHarness(t, nameSomebody)
	ctx, cancel := context.WithCancel(context.Background())
	h.app.onSend = func(string, string) { cancel() }
	h.app.lag = 3 // going back takes a few reads to show
	h.d.env = *h.env
	ok := func() error { return nil }
	require.NoError(t, h.d.Send(ctx, idAlice, "x", PressRecord{Record: ok, Undo: ok}))
	assert.Equal(t, nameSomebody, h.app.title)
}

// TestInFrontUserOpensAnotherChatMidSwitch: the message waits, at once and without failing.
func TestInFrontUserOpensAnotherChatMidSwitch(t *testing.T) {
	h := newFrontHarness(t, nameSomebody)
	h.env.Timeout = 3 * time.Second
	h.app.onPress = func(a *fakeApp) { h.idle, a.rowTitle[nameAlice] = 0, nameTeam }
	start := time.Now()
	require.ErrorIs(t, h.send(idAlice, "x"), ErrInUse)
	assert.Less(t, time.Since(start), 2*time.Second)
	assert.False(t, h.app.called(opSet))
	assert.Equal(t, nameTeam, h.app.title, "the user is left where they went")
}

// TestInFrontInterruptionsDoNotFailTheMessage: a user busy in WhatsApp does not use up the tries.
// After maxFrontStops the message waits for the background, and goes out there.
func TestInFrontInterruptionsDoNotFailTheMessage(t *testing.T) {
	qh := newQueueHarness(t)
	qh.front, qh.app.title = ax.BundleID, nameAlice
	sets := 0
	qh.app.beforeSet = func(a *fakeApp) {
		if a.composers[nameAlice] == "" {
			sets++
		}
	}
	qh.app.afterRead = func(a *fakeApp) {
		if a.composers[nameAlice] != "" && qh.front == ax.BundleID {
			qh.idle = 0 // the mouse moves
		}
	}
	st := qh.submit(t, idAlice, hello)
	for range maxFrontStops + maxSendAttempts + 1 {
		qh.idle = 600
		qh.next()
		got := qh.status(t, st.ID)
		require.Equal(t, StateQueued, got.State, got.Reason)
		assert.Empty(t, qh.app.composers[nameAlice])
	}
	assert.Equal(t, maxFrontStops, sets)
	qh.front = otherApp
	qh.clock.advance(saveSettle + time.Second)
	qh.next()
	assert.Equal(t, []string{hello}, qh.sentTexts(idAlice))
}

// TestBackgroundReturnBeforeTheReadBack: the text was only ever read with the user's beside it.
func TestBackgroundReturnBeforeTheReadBack(t *testing.T) {
	h := newHarness(t)
	h.app.setFilter = func(s string) string { return s + "ok" }
	h.app.afterRead = atText(helloAndMore, 1, func(a *fakeApp) { a.composers[nameAlice] = "" })
	require.ErrorIs(t, h.send(idAlice, hello), ErrMaybeSent)
}

// TestBackgroundReturnAfterASetThatErrs: the set lands and returns an error, and the title cannot be
// read for a moment. The user comes to WhatsApp, adds a word and sends both. The box is then empty
// without the text ever having been read in it, and the message is still not sent again.
func TestBackgroundReturnAfterASetThatErrs(t *testing.T) {
	for name, after := range map[string]string{"still there": ax.BundleID, "gone again": otherApp} {
		t.Run(name, func(t *testing.T) {
			qh := newQueueHarness(t)
			qh.app.title = nameAlice
			qh.leaveAndSettle()
			qh.app.setErr = ax.AXError(-25204)
			qh.app.beforeSet = func(a *fakeApp) { a.blankTitles = 3 }
			came := false
			qh.app.onBlankTitle = func(a *fakeApp) {
				if came {
					return
				}
				came = true
				a.composers[nameAlice] = ""
				qh.chats.receive(idAlice, true, helloAndMore)
				qh.front = ax.BundleID
				qh.q.env.inFront() // the watcher looks
				qh.front = after
			}
			st := qh.submit(t, idAlice, hello)
			qh.tick()
			require.True(t, came)
			qh.app.setErr, qh.app.beforeSet = nil, nil
			qh.leaveAndSettle()
			for range 4 {
				qh.next()
			}
			assert.Equal(t, []string{helloAndMore}, qh.sentTexts(idAlice))
			assert.NotEqual(t, StateQueued, qh.status(t, st.ID).State)
		})
	}
}

// TestBackgroundReturnAsTheBoxIsEmptied: the user sends the text just as the server takes it back.
func TestBackgroundReturnAsTheBoxIsEmptied(t *testing.T) {
	h := newHarness(t)
	h.app.beforeSend = func(*fakeApp) { h.app.buttonReads = 0 } // the button has gone: nothing is pressed
	h.app.beforeSet = func(a *fakeApp) {
		if a.composers[nameAlice] == hello {
			a.composers[nameAlice] = ""
		}
	}
	require.ErrorIs(t, h.send(idAlice, hello), ErrMaybeSent)
}

// TestInFrontUserSwitchesStraightBeforeTheSet: the chat is no longer open, because the user opened
// another after the last check of their input. The message waits, rather than counting a failed try.
func TestInFrontUserSwitchesStraightBeforeTheSet(t *testing.T) {
	h := newFrontHarness(t, nameAlice)
	settling := false
	h.app.afterRead = func(a *fakeApp) { settling = settling || countRead(a) > 2 }
	h.env.IdleSeconds = func() (float64, error) {
		was := h.idle
		if settling {
			h.idle, h.app.title = 0, nameTeam
		}
		return was, nil
	}
	require.ErrorIs(t, h.send(idAlice, "x"), ErrInUse)
	assert.False(t, h.app.called(opSet))
}

// countRead is how many times a's message box has been read.
func countRead(a *fakeApp) int { return countOpLocked(a, "ComposerValue") }

// countOpLocked is how many times op ran on a, for hooks that run with a's lock held.
func countOpLocked(a *fakeApp, op string) int {
	n := 0
	for _, c := range a.log {
		if c.op == op {
			n++
		}
	}
	return n
}

// TestInFrontGoingBackWaitsForAPause: the user has just started on something as the message goes.
func TestInFrontGoingBackWaitsForAPause(t *testing.T) {
	h := newFrontHarness(t, nameSomebody)
	h.env.Timeout = 2 * time.Second
	reads := 0
	h.app.onSend = func(string, string) { h.idle = 0 }
	h.env.IdleSeconds = func() (float64, error) {
		if h.idle > 0 {
			return h.idle, nil
		}
		reads++
		return float64(reads) / 10, nil
	}
	h.app.onPress = func(*fakeApp) {
		if h.idle == 0 {
			assert.GreaterOrEqual(t, float64(reads)/10, typingPause.Seconds())
		}
	}
	require.NoError(t, h.send(idAlice, "x"))
	assert.Equal(t, nameSomebody, h.app.title)
}

// TestInFrontSwitchThatShowsLateIsUndone: the user's input stops the send while the title still shows
// their own chat. The switch lands after that, and is still undone.
func TestInFrontSwitchThatShowsLateIsUndone(t *testing.T) {
	h := newFrontHarness(t, nameSomebody)
	h.app.lag = 4
	h.app.onPress = func(*fakeApp) { h.idle = 0 }
	require.ErrorIs(t, h.send(idAlice, "x"), ErrInUse)
	assert.Equal(t, []string{nameAlice, nameSomebody}, h.opens())
	assert.Empty(t, h.app.pending)
	assert.Equal(t, nameSomebody, h.app.title)
}

// TestInFrontChatWithoutABoxIsLeftAgain: the message's chat turns out to have no message box, as a
// group the user has left. They are taken back each time, and other messages go out.
func TestInFrontChatWithoutABoxIsLeftAgain(t *testing.T) {
	qh := newQueueHarness(t)
	qh.front, qh.idle = ax.BundleID, 600
	qh.app.selectedTwice = true
	qh.app.boxless = map[string]bool{nameTeam: true}
	team := qh.submit(t, idTeam, hello)
	alice := qh.submit(t, idAlice, "later")
	for range maxSendAttempts {
		qh.next()
		assert.Equal(t, nameSomebody, qh.app.title)
	}
	assert.Equal(t, StateFailed, qh.status(t, team.ID).State)
	qh.next()
	qh.next()
	assert.Equal(t, StateSent, qh.status(t, alice.ID).State)

	// But not while something records: that may be a voice note there.
	h := newFrontHarness(t, nameSomebody)
	h.app.boxless = map[string]bool{nameTeam: true}
	h.app.onPress = func(*fakeApp) { h.mic = true }
	require.Error(t, h.send(idTeam, "x"))
	assert.Equal(t, nameTeam, h.app.title)
}

// TestInFrontOnlyTheInterruptedMessageWaits: once a message waits for the background, messages to
// other chats still go out in front, and it says why it waits.
func TestInFrontOnlyTheInterruptedMessageWaits(t *testing.T) {
	qh := newQueueHarness(t)
	qh.front, qh.app.title = ax.BundleID, nameAlice
	qh.app.afterRead = func(a *fakeApp) {
		if a.composers[nameAlice] == hello {
			qh.idle = 0
		}
	}
	first := qh.submit(t, idAlice, hello)
	second := qh.submit(t, idTeam, "later")
	for range maxFrontStops {
		qh.idle = 600
		qh.next()
		assert.Equal(t, reasonInUse, qh.status(t, first.ID).Reason)
		assert.Empty(t, qh.sentTexts(idTeam))
	}
	qh.idle = 600
	qh.next()
	assert.Equal(t, reasonBackground, qh.status(t, first.ID).Reason)
	assert.Equal(t, []string{"later"}, qh.sentTexts(idTeam))
	assert.NotEqual(t, StateQueued, qh.status(t, second.ID).State)
}

// TestInFrontTheMicrophoneHoldsUpEveryMessage, with a reason that says so.
func TestInFrontTheMicrophoneHoldsUpEveryMessage(t *testing.T) {
	qh := newQueueHarness(t)
	qh.front, qh.idle, qh.mic = ax.BundleID, 600, true
	team := qh.submit(t, idTeam, hello)
	open := qh.submit(t, idSomebody, hello)
	qh.tick()
	assert.Equal(t, reasonMic, qh.status(t, team.ID).Reason)
	assert.Equal(t, reasonMic, qh.status(t, open.ID).Reason)
	assert.Empty(t, qh.setValues())
}

// TestInFrontFailedReadWhileTheUserIsAtTheMac: a read that fails as they click about, before anything
// was opened, is their use of WhatsApp and not a failed try.
func TestInFrontFailedReadWhileTheUserIsAtTheMac(t *testing.T) {
	h := newFrontHarness(t, nameSomebody)
	h.chats.afterSaved = func(*fakeChats, int64) { h.app.errs["ComposerValue"], h.idle = ax.ErrNotRunning, 0 }
	require.ErrorIs(t, h.send(idAlice, "x"), ErrInUse)

	// With nobody there it is a failed try.
	h = newFrontHarness(t, nameSomebody)
	h.app.errs["ComposerValue"] = ax.ErrNotRunning
	err := h.send(idAlice, "x")
	require.Error(t, err)
	assert.False(t, waits(err))
}

// TestInFrontUnreadableIdleTimeCountsAsInput: what cannot be read may be the user.
func TestInFrontUnreadableIdleTimeCountsAsInput(t *testing.T) {
	e := Env{try: &sendTry{decided: true, inFront: true, start: time.Now()}}
	e.IdleSeconds = func() (float64, error) { return 0, errors.New("no ioreg") }
	require.ErrorIs(t, e.interrupted(errors.New("x")), ErrInUse)
	e.IdleSeconds = func() (float64, error) { return 600, nil }
	require.NotErrorIs(t, e.interrupted(errors.New("x")), ErrInUse)
}

// TestInFrontTypingStraightBeforeTheSwitch: the box is read last before another chat's row is
// pressed, so a word typed during the checks before that keeps the user's chat open.
func TestInFrontTypingStraightBeforeTheSwitch(t *testing.T) {
	h := newFrontHarness(t, nameSomebody)
	h.env.MicInUse = func() (bool, error) {
		if countRead(h.app) >= 2 { // read at the start, and after the saved draft's reads
			h.app.composers[nameSomebody] = usersWords
		}
		return false, nil
	}
	require.ErrorIs(t, h.send(idAlice, "x"), ErrBoxHasText)
	assert.False(t, h.navigated())
	assert.Equal(t, usersWords, h.app.composers[nameSomebody])
}

// TestInFrontNoBoxToSetLeavesNoText: the box is gone when it is to be set, so nothing was set, and the
// user is not told to look for text.
func TestInFrontNoBoxToSetLeavesNoText(t *testing.T) {
	for _, gone := range []error{ax.ErrNotFound, ax.ErrNoWindow} {
		h := newFrontHarness(t, nameAlice)
		h.app.errs[opSet] = gone
		h.app.beforeSet = func(a *fakeApp) { a.noBox = true }
		err := h.send(idAlice, hello)
		require.Error(t, err)
		require.NotErrorIs(t, err, ErrTextLeft)
	}
}

// TestInFrontTypingStraightAfterTheTextIsTakenOut: the mouse stops the send, and the user types as
// soon as the box has been emptied, or types on beside their words. The message waits; it has left
// nothing behind to warn about.
func TestInFrontTypingStraightAfterTheTextIsTakenOut(t *testing.T) {
	for name, c := range map[string]struct{ text, beside, then, want string }{
		"emptied":                 {hello, "", "n", "n"},
		"beside theirs":           {hello, "!", "?", "!?"},
		"theirs is the same":      {"👍", "👍", "", "👍"},
		"theirs has it in a word": {"hi", " this", "!", " this!"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newFrontHarness(t, nameAlice)
			h.app.afterRead = atText(c.text, 1, func(*fakeApp) { h.types(c.beside) })
			h.app.setFilter = func(s string) string {
				if s == c.text {
					return s
				}
				return s + c.then
			}
			err := h.send(idAlice, c.text)
			require.ErrorIs(t, err, ErrInUse)
			require.ErrorIs(t, err, errRemoved)
			require.NotErrorIs(t, err, ErrTextLeft)
			assert.Equal(t, c.want, h.app.composers[nameAlice])
		})
	}
}

// TestInFrontSwitchStraightAfterTheTextIsTakenOut: the user opens another chat then. What that chat's
// box holds says nothing about the message's.
func TestInFrontSwitchStraightAfterTheTextIsTakenOut(t *testing.T) {
	h := newFrontHarness(t, nameAlice)
	h.app.composers[nameTeam] = hello
	h.app.afterRead = atText(hello, 1, func(*fakeApp) { h.idle = 0 })
	h.app.setFilter = func(s string) string {
		if s == "" {
			h.app.pending, h.app.lag = nameTeam, 1
		}
		return s
	}
	require.ErrorIs(t, h.send(idAlice, hello), errRemoved)
	assert.Empty(t, h.app.composers[nameAlice])
	assert.Equal(t, hello, h.app.composers[nameTeam])
}

// TestInFrontTextThatStaysIsReported: WhatsApp accepts the emptying and does not do it.
func TestInFrontTextThatStaysIsReported(t *testing.T) {
	h := newFrontHarness(t, nameAlice)
	h.app.afterRead = atText(hello, 1, func(*fakeApp) { h.idle = 0 })
	h.app.setFilter = func(string) string { return hello }
	require.ErrorIs(t, h.send(idAlice, hello), ErrTextLeft)
}

// TestInFrontMissedTitleOpensNothing: one read misses the open chat's title. That is not "no chat is
// open", which would leave the user in the message's chat.
func TestInFrontMissedTitleOpensNothing(t *testing.T) {
	h := newFrontHarness(t, nameSomebody)
	h.app.errs["ChatTitle"] = ax.ErrNotFound
	err := h.send(idAlice, "x")
	require.ErrorIs(t, err, ErrUnavailable)
	assert.False(t, h.navigated())
}

// TestInFrontBlankTitleIsNotAChat: a title that reads as "" for a moment is a header being redrawn. It
// is neither a chat to go back to nor one the user has opened.
func TestInFrontBlankTitleIsNotAChat(t *testing.T) {
	h := newFrontHarness(t, nameSomebody)
	h.app.blankTitles = 1
	require.ErrorIs(t, h.send(idAlice, "x"), ErrUnavailable)
	assert.False(t, h.navigated())

	h = newFrontHarness(t, nameSomebody)
	h.app.onPress = func(a *fakeApp) {
		if countOpLocked(a, opPress) == 1 {
			h.idle, a.blankTitles = 0, 3
		}
	}
	require.ErrorIs(t, h.send(idAlice, "x"), ErrInUse)
	assert.Equal(t, nameSomebody, h.app.title)
}

// TestInFrontBlankTitleWithTheTextInTheBox: the header is redrawn while the message's text is in the
// box, with the user at the mouse or not. The text is still taken out, and the user taken back.
func TestInFrontBlankTitleWithTheTextInTheBox(t *testing.T) {
	for _, idle := range []float64{0, 600} {
		h := newFrontHarness(t, nameSomebody)
		h.app.afterRead = atText(hello, 1, func(a *fakeApp) { a.blankTitles, h.idle = 3, idle })
		err := h.send(idAlice, hello)
		require.ErrorIs(t, err, errRemoved)
		require.NotErrorIs(t, err, ErrTextLeft)
		assert.Empty(t, h.app.composers[nameAlice])
		assert.Equal(t, nameSomebody, h.app.title)
	}
	// Nor does a blank title mean that the user went elsewhere, when WhatsApp ignored the emptying.
	h := newFrontHarness(t, nameAlice)
	h.app.afterRead = atText(hello, 1, func(*fakeApp) { h.idle = 0 })
	h.app.setFilter = func(string) string { h.app.blankTitles = 1; return hello }
	h.app.beforeSet = func(a *fakeApp) { a.blankTitles = 0 }
	require.ErrorIs(t, h.send(idAlice, hello), ErrTextLeft)
}

// TestInFrontVoiceNoteInTheMessagesChatIsNotLeft: the user starts one there just after the switch,
// and the box still reads empty.
func TestInFrontVoiceNoteInTheMessagesChatIsNotLeft(t *testing.T) {
	h := newFrontHarness(t, nameSomebody)
	h.app.onPress = func(*fakeApp) { h.mic, h.idle = true, 0 }
	require.ErrorIs(t, h.send(idAlice, "x"), ErrInUse)
	assert.Equal(t, []string{nameAlice}, h.opens())
}

// TestInFrontTextInTheOpenBoxHoldsUpEveryMessage: a message to that same chat included, before
// anything else is looked at.
func TestInFrontTextInTheOpenBoxHoldsUpEveryMessage(t *testing.T) {
	qh := newQueueHarness(t)
	qh.front, qh.idle, qh.app.title = ax.BundleID, 600, nameAlice
	qh.app.composers[nameAlice] = usersWords
	reads := 0
	qh.chats.afterSaved = func(*fakeChats, int64) { reads++ }
	st := qh.submit(t, idAlice, hello)
	later := qh.submit(t, idTeam, hello)
	qh.tick()
	assert.Contains(t, qh.status(t, st.ID).Reason, "every message waits")
	assert.Equal(t, qh.status(t, st.ID).Reason, qh.status(t, later.ID).Reason)
	assert.Zero(t, reads, "nor is it shown as being sent while the saved draft is read")
}

// TestInFrontInterruptedSwitchesAreBounded: the user moves the mouse each time their chat is switched
// away. After maxFrontStops it is left alone.
func TestInFrontInterruptedSwitchesAreBounded(t *testing.T) {
	qh := newQueueHarness(t)
	qh.front = ax.BundleID
	qh.app.onPress = func(a *fakeApp) { qh.idle = 0 }
	st := qh.submit(t, idAlice, hello)
	for range maxFrontStops + 2 {
		qh.idle = 600
		qh.next()
		assert.Equal(t, nameSomebody, qh.app.title)
	}
	assert.Len(t, qh.opens(), 2*maxFrontStops, "there and back each time")
	assert.Equal(t, reasonBackground, qh.status(t, st.ID).Reason)
}

// TestInFrontGoesBackAfterAPressThatErrs: the press of the row returned an error, and opened the chat
// all the same.
func TestInFrontGoesBackAfterAPressThatErrs(t *testing.T) {
	h := newFrontHarness(t, nameSomebody)
	h.app.pressErr = ax.AXError(-25204)
	require.Error(t, h.send(idAlice, "x"))
	assert.Equal(t, []string{nameAlice, nameSomebody}, h.opens())
	assert.Equal(t, nameSomebody, h.app.title)
}

// TestInFrontKeyAsTheTextIsTakenOut: a key lands between the read of the box and the set that takes
// the message's text out from beside the user's. It is tried again with the key kept.
func TestInFrontKeyAsTheTextIsTakenOut(t *testing.T) {
	h := newFrontHarness(t, nameAlice)
	h.app.afterRead = atText(hello, 1, func(*fakeApp) { h.types("!") })
	h.app.beforeSet = func(a *fakeApp) {
		if a.composers[nameAlice] == helloBang {
			h.types("?")
		}
	}
	require.ErrorIs(t, h.send(idAlice, hello), errRemoved)
	assert.Equal(t, "!?", h.app.composers[nameAlice])
}

// TestInFrontInterruptionKeepsWhatIsWorse: text that may be sent, or left in a box, is not turned into
// a wait by the user being there.
func TestInFrontInterruptionKeepsWhatIsWorse(t *testing.T) {
	e := Env{try: &sendTry{decided: true, inFront: true, start: time.Now()}}
	e.IdleSeconds = func() (float64, error) { return 0, nil }
	for _, class := range []error{ErrMaybeSent, ErrTextLeft} {
		require.NotErrorIs(t, e.interrupted(mark(class, errors.New("x"))), ErrInUse)
	}
}

// TestInFrontNoSendButtonWaitsForTheBackground: the wait for the button is short in front, so a slow
// one does not use up the tries there.
func TestInFrontNoSendButtonWaitsForTheBackground(t *testing.T) {
	qh := newQueueHarness(t)
	qh.front, qh.idle, qh.app.title = ax.BundleID, 600, nameAlice
	qh.app.button = &ax.SendButton{}
	st := qh.submit(t, idAlice, hello)
	for range maxSendAttempts + 1 {
		qh.next()
	}
	assert.Equal(t, reasonBackground, qh.status(t, st.ID).Reason)
	qh.app.button = nil
	qh.front = otherApp
	qh.clock.advance(saveSettle + time.Second)
	qh.next()
	assert.Equal(t, []string{hello}, qh.sentTexts(idAlice))
}
