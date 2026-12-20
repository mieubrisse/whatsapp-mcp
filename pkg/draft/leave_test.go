package draft

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swade1987/whatsapp-mcp/pkg/draft/ax"
	"github.com/swade1987/whatsapp-mcp/pkg/store"
)

// Fixture chats added by these tests.
const (
	idSomebody int64 = 20 // direct, the chat open in the fake WhatsApp at the start
	idFarAway  int64 = 21 // direct, phone, no row in the chat list
)

const nameFarAway = "Far Away"

// leavingHarness is a harness whose open chat, nameSomebody, has usersWords in its box, and
// that may switch away from text WhatsApp has saved. saved says whether WhatsApp has saved the
// text as that chat's draft.
func leavingHarness(t *testing.T, saved bool) *harness {
	t.Helper()
	h := newHarness(t)
	h.chats.chats[idSomebody] = store.Chat{ID: idSomebody, Name: nameSomebody, Type: store.TypeDirect}
	h.app.composers[nameSomebody] = usersWords
	if saved {
		h.chats.drafts[idSomebody] = usersWords
	}
	h.env.leaving = newLeaveSwitch()
	return h
}

// TestSwitchesAwayFromTextWhatsAppSaved: text in the open chat's box that WhatsApp has already
// saved as that chat's draft no longer holds up a message to another chat. The text is never
// touched, and the message goes out.
func TestSwitchesAwayFromTextWhatsAppSaved(t *testing.T) {
	h := leavingHarness(t, true)
	require.NoError(t, h.send(idTeam, "hello team"))
	assert.Equal(t, []string{"hello team"}, h.sentTexts(idTeam))
	assert.Equal(t, usersWords, h.app.composers[nameSomebody], "the user's text is left in its box")
	assert.Equal(t, usersWords, h.chats.drafts[idSomebody], "and in its saved draft")
	assert.True(t, h.env.leaving.allowed(), "the saved draft was kept, so switching stays on")
}

// TestSwitchAwayOpensByRowNeverByLink: leaving text behind, a chat with a phone number is opened
// by its row: what the link does to the chat left behind is unmeasured.
func TestSwitchAwayOpensByRowNeverByLink(t *testing.T) {
	h := leavingHarness(t, true)
	require.NoError(t, h.send(idAlice, "hello Alice"))
	assert.False(t, h.app.called("OpenLink"))
	assert.True(t, h.app.called(opPress))
	assert.Equal(t, []string{"hello Alice"}, h.sentTexts(idAlice))
	assert.Equal(t, usersWords, h.app.composers[nameSomebody])
}

// TestSwitchAwayWaitsWhenOnlyTheLinkReachesTheChat: a chat with a phone number whose row is not
// in the list waits, as it did with text in the box, rather than being opened by link.
func TestSwitchAwayWaitsWhenOnlyTheLinkReachesTheChat(t *testing.T) {
	h := leavingHarness(t, true)
	h.chats.chats[idFarAway] = store.Chat{ID: idFarAway, Name: nameFarAway, Type: store.TypeDirect}
	h.chats.phones[idFarAway] = "447700900021"
	err := h.send(idFarAway, "x")
	require.ErrorIs(t, err, ErrBoxHasText)
	require.NotErrorIs(t, err, ErrCannotSend, "it waits, it does not fail")
	assert.False(t, h.app.called("OpenLink"))
	assert.False(t, h.app.called(opSet))
	assert.Equal(t, usersWords, h.app.composers[nameSomebody])
}

// TestTextNotYetSavedHoldsEveryMessage: text WhatsApp has not saved as the open chat's draft, or
// has saved differently, may be lost by a switch, so every message waits and nothing moves.
func TestTextNotYetSavedHoldsEveryMessage(t *testing.T) {
	cases := map[string]func(h *harness){
		"no saved draft":         func(*harness) {},
		"an older saved draft":   func(h *harness) { h.chats.drafts[idSomebody] = "the user's" },
		"an unreadable draft":    func(h *harness) { h.chats.dErrs[idSomebody] = store.ErrUnreadableDraft },
		"switching is off":       func(h *harness) { h.env.leaving = nil },
		"switching was disabled": func(h *harness) { h.env.leaving.off.Store(true) },
		"a title two chats share": func(h *harness) {
			h.app.title = nameTwin
			h.app.composers[nameTwin] = usersWords
			h.chats.drafts[idTwinA] = usersWords
		},
		"a saved draft still being written": func(h *harness) {
			h.chats.afterSaved = func(f *fakeChats, id int64) {
				if id == idSomebody {
					f.drafts[idSomebody] = usersWords
				}
			}
		},
	}
	for name, set := range cases {
		t.Run(name, func(t *testing.T) {
			h := leavingHarness(t, false)
			set(h)
			open := h.app.title
			err := h.send(idTeam, "x")
			require.ErrorIs(t, err, ErrBoxHasText)
			require.NotErrorIs(t, err, ErrChatHasText, "every message waits, not only this chat's")
			assert.False(t, h.navigated())
			assert.False(t, h.app.called(opSet))
			assert.Equal(t, usersWords, h.app.composers[open])
		})
	}
}

// TestBoxChangedBeforeTheSwitchStopsIt: the open chat's box must still hold exactly the saved
// text just before the switch.
func TestBoxChangedBeforeTheSwitchStopsIt(t *testing.T) {
	h := leavingHarness(t, true)
	reads := 0
	h.chats.afterSaved = func(_ *fakeChats, id int64) {
		if id == idSomebody {
			reads++
			if reads == 2 {
				h.app.composers[nameSomebody] = usersWords + " and more"
			}
		}
	}
	err := h.send(idTeam, "x")
	require.ErrorIs(t, err, ErrBoxHasText)
	assert.False(t, h.navigated())
	assert.Equal(t, usersWords+" and more", h.app.composers[nameSomebody])
}

// TestSavedDraftChangedBySwitchTurnsSwitchingOff: if the chat left behind no longer has its saved
// draft after the switch, the server never switches away from typed text again.
func TestSavedDraftChangedBySwitchTurnsSwitchingOff(t *testing.T) {
	h := leavingHarness(t, true)
	h.app.onPress = func(*fakeApp) { delete(h.chats.drafts, idSomebody) }
	require.NoError(t, h.send(idTeam, "x"), "the message's chat is open by then, so it goes")
	assert.False(t, h.env.leaving.allowed())

	// Back in a chat with saved text, the next message waits.
	h.app.onPress = nil
	h.app.title = nameSomebody
	h.chats.drafts[idSomebody] = usersWords
	err := h.send(idAlice, "y")
	require.ErrorIs(t, err, ErrBoxHasText)
	assert.Contains(t, err.Error(), "restart the server")
}

// TestOwnTextInTheBoxIsSentAsItStands: the message's chat's box, or saved draft, holding exactly
// the message's text does not hold it up; the text is sent as it stands, without being set again.
func TestOwnTextInTheBoxIsSentAsItStands(t *testing.T) {
	h := newHarness(t)
	h.app.title = nameTeam
	h.app.composers[nameTeam] = "x"
	require.NoError(t, h.send(idTeam, "x"))
	assert.Equal(t, []string{"x"}, h.sentTexts(idTeam))
	assert.False(t, h.app.called(opSet), "nothing is set")

	// Dave's saved draft is exactly the message: the chat is opened by its row, which restores the
	// draft into the box, never by the link, which would erase it; it is sent as it stands.
	h = newHarness(t)
	h.app.restore[nameDave] = daveDraft
	require.NoError(t, h.send(idDave, daveDraft))
	assert.Equal(t, []string{daveDraft}, h.sentTexts(idDave))
	assert.False(t, h.app.called("OpenLink"))
	assert.False(t, h.app.called(opSet), "nothing is set")
}

// TestSavedDraftOfTheMessageWaitsWhenOnlyTheLinkReachesTheChat: the link would erase a saved draft
// that is the message's text, so a chat whose row is not found waits for itself alone.
func TestSavedDraftOfTheMessageWaitsWhenOnlyTheLinkReachesTheChat(t *testing.T) {
	h := newHarness(t)
	h.app.mainRows = []string{nameSomebody, nameAlice, nameTeam}
	err := h.send(idDave, daveDraft)
	require.ErrorIs(t, err, ErrChatHasText)
	require.NotErrorIs(t, err, ErrCannotSend)
	assert.False(t, h.app.called("OpenLink"))
	assert.Equal(t, daveDraft, h.chats.drafts[idDave])
}

// TestOwnTextFoundThatLeavesTheBoxIsMaybeSent: text found in the box, not set, that is gone after
// the press is recorded may have been sent by the user, so the record stands.
func TestOwnTextFoundThatLeavesTheBoxIsMaybeSent(t *testing.T) {
	h := newHarness(t)
	h.app.title = nameTeam
	h.app.composers[nameTeam] = "x"
	undone := false
	h.d.env = *h.env
	err := h.d.Send(context.Background(), idTeam, "x", PressRecord{
		Record: func() error { h.app.composers[nameTeam] = ""; return nil },
		Undo:   func() error { undone = true; return nil },
	})
	require.ErrorIs(t, err, ErrMaybeSent)
	assert.False(t, undone, "the record stands")
	assert.False(t, h.app.called(opSend))
}

// TestLeftBehindCheckedWhenTheSendStopsAfterTheSwitch: a send that stops after the switch (here
// the title never matches) still checks the chat left behind.
func TestLeftBehindCheckedWhenTheSendStopsAfterTheSwitch(t *testing.T) {
	h := leavingHarness(t, true)
	h.app.rowTitle[nameTeam] = "Somewhere Else"
	h.app.onPress = func(*fakeApp) { delete(h.chats.drafts, idSomebody) }
	require.Error(t, h.send(idTeam, "x"))
	assert.False(t, h.env.leaving.allowed())
}

// TestLateChangeToTheLeftDraftIsCaught: the saved draft of the chat left behind must keep the text
// over several reads after the switch, not only on the first.
func TestLateChangeToTheLeftDraftIsCaught(t *testing.T) {
	h := leavingHarness(t, true)
	reads := 0
	h.chats.afterSaved = func(f *fakeChats, id int64) {
		if id == idSomebody && h.app.called(opPress) {
			reads++
			if reads == 2 {
				delete(f.drafts, idSomebody)
			}
		}
	}
	require.NoError(t, h.send(idTeam, "x"))
	assert.False(t, h.env.leaving.allowed())
}

// TestQueueReasonSaysWhySwitchingWaits: the queue's reason carries why the switch was refused, so
// a user who must restart the server is told so.
func TestQueueReasonSaysWhySwitchingWaits(t *testing.T) {
	qh := newQueueHarness(t)
	qh.chats.chats[idSomebody] = store.Chat{ID: idSomebody, Name: nameSomebody, Type: store.TypeDirect}
	qh.app.composers[nameSomebody] = usersWords
	qh.chats.drafts[idSomebody] = usersWords
	qh.env.leaving = newLeaveSwitch()
	qh.env.leaving.off.Store(true)
	st := qh.submit(t, idTeam, "x")
	qh.tick()
	got := qh.status(t, st.ID)
	assert.Equal(t, StateQueued, got.State)
	assert.Contains(t, got.Reason, "restart the server")
}

// TestUserArrivingWhileWaitingForTheSendButtonStopsIt: the text sits in the box while the button is
// awaited, so WhatsApp coming forward then stops the send and takes the text back out.
func TestUserArrivingWhileWaitingForTheSendButtonStopsIt(t *testing.T) {
	h := newHarness(t)
	h.app.buttonLag = 1000
	h.env.Frontmost = func() string {
		if h.app.called(opButton) {
			return ax.BundleID
		}
		return otherApp
	}
	err := h.send(idAlice, "x")
	require.ErrorIs(t, err, ErrInUse)
	require.ErrorIs(t, err, errRemoved)
	assert.False(t, h.app.called(opSend))
	assert.Empty(t, h.app.composers[nameAlice])
}

// TestOwnTextFoundInTheBoxIsNeverEmptied: when the try found the text in the box, a failure
// before the press leaves it there, since this try did not put it there.
func TestOwnTextFoundInTheBoxIsNeverEmptied(t *testing.T) {
	h := newHarness(t)
	h.app.title = nameTeam
	h.app.composers[nameTeam] = "x"
	h.app.errs[opSend] = fmt.Errorf("%w: send button", ax.ErrNotFound)
	err := h.send(idTeam, "x")
	require.ErrorIs(t, err, errRemoved)
	assert.Contains(t, err.Error(), "did not touch the box")
	assert.Equal(t, "x", h.app.composers[nameTeam])
	assert.False(t, h.app.called(opSet))
}

// TestQueueMovesPastTextSavedInTheOpenChat: with saved text in the open chat, messages to other
// chats go out; the open chat's own message waits for its text alone.
func TestQueueMovesPastTextSavedInTheOpenChat(t *testing.T) {
	qh := newQueueHarness(t)
	qh.chats.chats[idSomebody] = store.Chat{ID: idSomebody, Name: nameSomebody, Type: store.TypeDirect}
	qh.app.composers[nameSomebody] = usersWords
	qh.chats.drafts[idSomebody] = usersWords
	qh.env.leaving = newLeaveSwitch()
	own := qh.submit(t, idSomebody, "to the open chat")
	other := qh.submit(t, idTeam, "to the team")
	qh.tick()
	assert.Equal(t, reasonOwnText, qh.status(t, own.ID).Reason)
	assert.Equal(t, StateSending, qh.status(t, other.ID).State, "the open chat's text does not hold it up")
	for range 3 {
		qh.next()
	}
	assert.Equal(t, []string{"to the team"}, qh.sentTexts(idTeam))
	assert.Empty(t, qh.sentTexts(idSomebody))
	assert.Equal(t, usersWords, qh.app.composers[nameSomebody])
}

// TestWaitsForTheSendButtonToShow: the send button may show a moment after the text is set, so it
// is waited for, and the press is recorded only once it shows.
func TestWaitsForTheSendButtonToShow(t *testing.T) {
	h := newHarness(t)
	h.app.buttonLag = 5
	require.NoError(t, h.send(idAlice, "x"))
	assert.Equal(t, []string{"x"}, h.sentTexts(idAlice))
	assert.Equal(t, 1, countOp(h.app.ops(), opSend), "pressed once")
	assert.Equal(t, 6, countOp(h.app.ops(), opButton))
}

// TestSendButtonThatNeverShowsSaysWhatWasFound: a send button that does not show as one pressable
// button stops the send before the press is recorded, takes the text back out, and says what was
// found and that no text is left.
func TestSendButtonThatNeverShowsSaysWhatWasFound(t *testing.T) {
	cases := map[string]struct {
		state ax.SendButton
		want  string
	}{
		"none":          {ax.SendButton{}, "no element"},
		"two":           {ax.SendButton{Matches: 2, IsButton: true, Pressable: true}, "2 elements"},
		"cut short":     {ax.SendButton{Matches: 1, Truncated: true, IsButton: true, Pressable: true}, "element limit"},
		"not a button":  {ax.SendButton{Matches: 1, Pressable: true}, "is not a button"},
		"not pressable": {ax.SendButton{Matches: 1, IsButton: true}, "does not offer the press action"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.app.button = &c.state
			err := h.send(idAlice, "x")
			require.ErrorIs(t, err, ErrNoSendButton)
			require.ErrorIs(t, err, errRemoved)
			assert.Contains(t, err.Error(), c.want)
			assert.Contains(t, err.Error(), "none of it is left there")
			assert.Zero(t, h.recorded, "no press recorded")
			assert.False(t, h.app.called(opSend))
			assert.Empty(t, h.app.composers[nameAlice])
		})
	}
}
