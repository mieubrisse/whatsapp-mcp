package draft

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swade1987/whatsapp-mcp/pkg/draft/ax"
)

// sendAfter runs one send to Alice of a message whose text that many earlier tries took back out.
func (h *harness) sendAfter(tries int, text string) error {
	h.d.env = *h.env
	return h.d.sendAs(context.Background(), &sendTry{textTries: tries}, idAlice, text, PressRecord{
		Record: func() error { h.recorded++; return nil },
		Undo:   func() error { h.undone++; return nil },
	})
}

// putOps returns the ways used to put text in a box, in order, leaving out sets that empty it.
func (a *fakeApp) putOps() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []string
	for _, c := range a.log {
		if (c.op == opSet || c.op == opInsert || c.op == opText) && c.arg != "" {
			out = append(out, c.op)
		}
	}
	return out
}

// TestQueueChangesHowTheTextIsPut: when WhatsApp notices text put in the box by only one of the
// ways, the message still goes out, once, after a try by each way before it.
func TestQueueChangesHowTheTextIsPut(t *testing.T) {
	const text = "hello & good=day"
	for name, c := range map[string]struct {
		chat int64
		deaf []string
		want []string
		sent bool
	}{
		"the value works":        {idAlice, nil, []string{opSet}, true},
		"only the insert works":  {idAlice, []string{opSet}, []string{opSet, opInsert}, true},
		"only the link works":    {idAlice, []string{opSet, opInsert}, []string{opSet, opInsert, opText}, true},
		"none works":             {idAlice, []string{opSet, opInsert, opText}, []string{opSet, opInsert, opText}, false},
		"a group, insert works":  {idTeam, []string{opSet}, []string{opSet, opInsert}, true},
		"a group, neither works": {idTeam, []string{opSet, opInsert}, []string{opSet, opInsert, opInsert}, false},
	} {
		t.Run(name, func(t *testing.T) {
			qh := newQueueHarness(t)
			qh.app.deaf = c.deaf
			st := qh.submit(t, c.chat, text)
			for range maxSendAttempts + 1 {
				qh.q.Tick(context.Background())
			}
			assert.Equal(t, c.want, qh.app.putOps())
			assert.Empty(t, qh.app.composers[qh.chats.chats[c.chat].Name], "nothing is left in the box")
			if !c.sent {
				assert.Equal(t, StateFailed, qh.status(t, st.ID).State)
				assert.Empty(t, qh.sentTexts(c.chat))
				return
			}
			assert.Equal(t, []string{text}, qh.sentTexts(c.chat))
		})
	}
}

// TestQueueChangesTheWayWhenThePutItselfFails: a way that fails outright, and leaves nothing in the
// box, is not used again either.
func TestQueueChangesTheWayWhenThePutItselfFails(t *testing.T) {
	qh := newQueueHarness(t)
	qh.app.deaf = []string{opSet}
	qh.app.errs[opInsert] = ax.AXError(-25205)
	qh.submit(t, idAlice, "x")
	for range maxSendAttempts {
		qh.q.Tick(context.Background())
	}
	assert.Equal(t, []string{opSet, opInsert, opText}, qh.app.putOps())
	assert.Equal(t, []string{"x"}, qh.sentTexts(idAlice))
}

// TestPickWay: the first try sets the value whatever the chat, and the link is only for a later try
// in the background, for a one-to-one chat and a text short enough.
func TestPickWay(t *testing.T) {
	for name, c := range map[string]struct {
		tries int
		chat  int64
		text  string
		front bool
		want  textWay
	}{
		"first":            {0, idAlice, "x", false, wayValue},
		"first, in front":  {0, idAlice, "x", true, wayValue},
		"second":           {1, idAlice, "x", false, wayInsert},
		"third":            {2, idAlice, "x", false, wayLink},
		"third, in front":  {2, idAlice, "x", true, wayInsert},
		"third, a group":   {2, idTeam, "x", false, wayInsert},
		"third, text left": {2, idAlice, "x", false, wayInsert},
		"third, long text": {2, idAlice, strings.Repeat("x", maxLinkText+1), false, wayInsert},
	} {
		h := newHarness(t)
		h.d.env = *h.env
		h.d.env.try = &sendTry{textTries: c.tries, inFront: c.front, leftText: name == "third, text left"}
		chat := h.chats.chats[c.chat]
		way, phone := h.d.pickWay(context.Background(), &chat, c.text)
		assert.Equal(t, c.want, way, name)
		assert.Equal(t, c.want == wayLink, phone != "", "%s: a number only for the link", name)
	}
}

// TestInsertAndLinkOnlyIntoAnEmptyBox: neither later way touches a box with the user's words in it,
// also when they are typed just before the insert.
func TestInsertAndLinkOnlyIntoAnEmptyBox(t *testing.T) {
	for _, tries := range []int{1, 2} {
		h := newHarness(t)
		h.app.title = nameAlice
		h.app.composers[nameAlice] = usersWords
		require.ErrorIs(t, h.sendAfter(tries, "x"), ErrChatHasText)
		assert.Empty(t, h.app.putOps())
		assert.Equal(t, usersWords, h.app.composers[nameAlice])
	}
	h := newHarness(t)
	h.app.beforeSet = func(a *fakeApp) { a.composers[nameAlice] = usersWords }
	require.ErrorIs(t, h.sendAfter(1, "x"), ErrChatHasText)
	assert.Empty(t, h.app.putOps())
	assert.Equal(t, usersWords, h.app.composers[nameAlice])
}

// TestLinkIsOpenedOnlyInTheChatAlreadyOpen: the text goes in a link only once the chat is open and
// its box has read empty.
func TestLinkIsOpenedOnlyInTheChatAlreadyOpen(t *testing.T) {
	h := newHarness(t)
	require.NoError(t, h.sendAfter(2, "x"))
	ops := h.app.ops()
	at := indexOf(ops, opText)
	assert.Less(t, indexOf(ops, "OpenLink"), at, "the chat is opened first, without the text: %v", ops)
	assert.Equal(t, "ComposerValue", ops[at-1], "the box is read straight before: %v", ops)
	assert.Equal(t, []string{"x"}, h.sentTexts(idAlice))

	h = newHarness(t)
	h.app.linkTitle["447700900001"] = nameSomebody // the link opens another chat
	require.Error(t, h.sendAfter(2, "x"))
	assert.False(t, h.app.called(opText))
}

// TestLinkTextThatDoesNotShowMayStillCome: text a link carried may arrive after the try has ended, so
// a box still empty is reported as possibly left, never as clean, and the message is not tried again.
func TestLinkTextThatDoesNotShowMayStillCome(t *testing.T) {
	h := newHarness(t)
	h.app.linkFill = func(*fakeApp, string) {}
	err := h.sendAfter(2, privateText)
	require.ErrorIs(t, err, ErrTextLeft)
	require.NotErrorIs(t, err, errRemoved)
	assert.NotContains(t, err.Error(), privateText)
	assert.False(t, h.app.called(opSend))

	h = newHarness(t)
	h.app.errs[opText] = errors.New("macOS could not open the link")
	require.ErrorIs(t, h.sendAfter(2, "x"), ErrTextLeft)
	assert.False(t, h.app.called(opSend))
}

// TestLinkTextWrongIsLeftAndNotSent: text WhatsApp changed, or put in another chat, is not sent.
func TestLinkTextWrongIsLeftAndNotSent(t *testing.T) {
	for name, fill := range map[string]func(a *fakeApp, text string){
		"cut short":    func(a *fakeApp, text string) { a.composers[nameAlice] = text[:3] },
		"another chat": func(a *fakeApp, text string) { a.title, a.composers[nameElse] = nameElse, text },
	} {
		h := newHarness(t)
		h.app.linkFill = fill
		require.ErrorIs(t, h.sendAfter(2, "hello"), ErrTextLeft, name)
		assert.False(t, h.app.called(opSend), name)
	}
}

// TestUserArrivingAsTheLinkOpens: WhatsApp coming forward once the link is open stops the send and
// takes the text out of a box that holds only it.
func TestUserArrivingAsTheLinkOpens(t *testing.T) {
	h := newHarness(t)
	h.app.linkFill = func(a *fakeApp, text string) {
		a.composers[nameAlice] = text
		h.front = ax.BundleID
	}
	err := h.sendAfter(2, "x")
	require.ErrorIs(t, err, ErrInUse)
	require.ErrorIs(t, err, errRemoved)
	assert.False(t, h.app.called(opSend))
	assert.Empty(t, h.app.composers[nameAlice])
}

// TestTextLinkCommand: the link opens in the background, nothing in the text can add to it, a number
// that is not digits runs nothing, and what `open` prints, which repeats the text, stays out of the error.
func TestTextLinkCommand(t *testing.T) {
	var argv []string
	run := func(name string, args ...string) ([]byte, error) {
		argv = append([]string{name}, args...)
		return nil, nil
	}
	require.NoError(t, openTextLinkWith(run, "447700900001", "a b+c&phone=1\n#é%"))
	assert.Equal(t, []string{"/usr/bin/open", "-g",
		"whatsapp://send?phone=447700900001&text=a%20b%2Bc%26phone%3D1%0A%23%C3%A9%25"}, argv)

	argv = nil
	for _, bad := range []string{"", "44 77", "447&text=hi", "+44"} {
		require.Error(t, openTextLinkWith(run, bad, "x"), bad)
	}
	assert.Nil(t, argv)

	err := openTextLinkWith(func(string, ...string) ([]byte, error) {
		return []byte("cannot open " + privateText), fmt.Errorf("exit status 1: %s", privateText)
	}, "447700900001", privateText)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), privateText)
}

// TestEachWayLogsNothingPrivate: the log lines name the way used, and neither the chat nor the text.
func TestEachWayLogsNothingPrivate(t *testing.T) {
	for tries, way := range []string{"value", "insert", "link"} {
		logs := observeLogs(t)
		h := newHarness(t)
		h.app.around, h.app.deaf = aroundBox(), []string{opSet, opInsert, opText}
		require.ErrorIs(t, h.sendAfter(tries, privateText), ErrNoSendButton)
		lines := logs.FilterMessage(notFoundLine).All()
		require.Len(t, lines, 1)
		assert.Equal(t, way, lines[0].ContextMap()["text_way"])
		assertNothingPrivateLogged(t, logs)
	}
	logs := observeLogs(t)
	h := newHarness(t)
	h.app.linkFill = func(*fakeApp, string) {}
	require.Error(t, h.sendAfter(2, privateText))
	require.Equal(t, 1, logs.FilterMessage("message text not put in the box").Len())
	assertNothingPrivateLogged(t, logs)
}

// TestUserArrivingBeforeTheLinksTextShows: they may have sent text no read found, or it may still
// come, so the message is never sent again, and the reason does not claim the text was in the box.
func TestUserArrivingBeforeTheLinksTextShows(t *testing.T) {
	h := newHarness(t)
	h.app.linkFill = func(*fakeApp, string) { h.front = ax.BundleID }
	err := h.sendAfter(2, privateText)
	require.ErrorIs(t, err, ErrMaybeSent)
	require.ErrorIs(t, err, errLeftBox)
	require.ErrorIs(t, err, ErrInUse, "it stopped as soon as they came")
	require.NotErrorIs(t, err, errRemoved)
	assert.Contains(t, err.Error(), "it may still appear there")
	assert.NotContains(t, err.Error(), "has gone from it")
	assert.False(t, h.app.called(opSend))
}

// TestLinkWaitsForTheBoxToComeBack: a box missing while WhatsApp follows the link is read again.
func TestLinkWaitsForTheBoxToComeBack(t *testing.T) {
	h := newHarness(t)
	h.app.linkFill = func(a *fakeApp, text string) {
		a.composers[nameAlice], a.putBy, a.noBox = text, opText, true
		go func() {
			time.Sleep(5 * h.env.PollEvery)
			a.mu.Lock()
			defer a.mu.Unlock()
			a.noBox = false
		}()
	}
	require.NoError(t, h.sendAfter(2, "x"))
	assert.Equal(t, []string{"x"}, h.sentTexts(idAlice))
}

// TestTextLeftBehindKeepsTheLinkAway: with the user's text left in another chat's box, the third try
// inserts, since what a link does to that text is unmeasured.
func TestTextLeftBehindKeepsTheLinkAway(t *testing.T) {
	h := leavingHarness(t, true)
	require.NoError(t, h.sendAfter(2, "hello Alice"))
	assert.Equal(t, []string{opInsert}, h.app.putOps())
	assert.Equal(t, usersWords, h.app.composers[nameSomebody])
}

// TestButtonStayingOverTheEmptiedBox: WhatsApp still showing its send button after the text was taken
// out may still hold the text, so that is reported and the message is not tried again. A button that
// goes a moment later is no reason to.
func TestButtonStayingOverTheEmptiedBox(t *testing.T) {
	ready := ax.SendButton{Matches: 1, IsButton: true, Pressable: true}
	for name, stays := range map[string]bool{"stays": true, "goes": false} {
		h := newHarness(t)
		h.app.button = &ready
		h.d.env = *h.env
		err := h.d.sendAs(context.Background(), &sendTry{}, idAlice, "x", PressRecord{
			Record: func() error {
				if !stays {
					go func() {
						time.Sleep(3 * h.env.PollEvery)
						h.app.mu.Lock()
						defer h.app.mu.Unlock()
						h.app.button = &ax.SendButton{}
					}()
				}
				return errors.New("disk full")
			},
			Undo: func() error { return nil },
		})
		require.Error(t, err, name)
		assert.Equal(t, stays, errors.Is(err, ErrTextLeft), name)
		assert.Equal(t, !stays, errors.Is(err, errRemoved), name)
		assert.Empty(t, h.app.composers[nameAlice], name)
		assert.False(t, h.app.called(opSend), name)
	}
}

// TestButtonStayingOverABoxWithText: at the end of the wait, a box holding the message's text again may
// still hold it; one holding the user's words explains the button.
func TestButtonStayingOverABoxWithText(t *testing.T) {
	for box, left := range map[string]bool{"x": true, usersWords: false} {
		h := newHarness(t)
		h.app.button = &ax.SendButton{Matches: 1, IsButton: true, Pressable: true}
		h.d.env = *h.env
		ui, err := h.env.OpenUI()
		require.NoError(t, err)
		h.app.title, h.app.composers[nameAlice] = nameAlice, box
		u := &undo{s: h.d, ui: ui, take: &tryText{name: nameAlice, text: "x", set: true}}
		assert.Equal(t, left, u.buttonStays(context.Background()), box)
	}
}

// TestInterruptedTryKeepsTheWay: a try stopped because the user came back says nothing about whether
// WhatsApp noticed the text, so the next one puts it in the same way.
func TestInterruptedTryKeepsTheWay(t *testing.T) {
	qh := newQueueHarness(t)
	qh.submit(t, idAlice, "x")
	qh.app.beforeSet = func(*fakeApp) { qh.front = ax.BundleID }
	qh.q.Tick(context.Background())
	require.Equal(t, []string{opSet}, qh.app.putOps())
	assert.Empty(t, qh.app.composers[nameAlice], "its text was taken back out")
	assert.Empty(t, qh.q.textTries)
}

// TestLinkTextSeenAndThenGone: once the link's text has read back in the box, an empty box means the
// same as after the other ways: the user may have sent it.
func TestLinkTextSeenAndThenGone(t *testing.T) {
	h := newHarness(t)
	h.app.deaf = []string{opText}
	h.app.linkFill = func(a *fakeApp, text string) {
		a.composers[nameAlice], a.putBy = text, opText
		go func() {
			time.Sleep(10 * h.env.PollEvery)
			a.mu.Lock()
			defer a.mu.Unlock()
			a.composers[nameAlice] = ""
		}()
	}
	err := h.sendAfter(2, "x")
	require.ErrorIs(t, err, ErrMaybeSent)
	assert.Contains(t, err.Error(), "has gone from it")
}
