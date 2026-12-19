package draft

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swade1987/whatsapp-mcp/pkg/draft/ax"
)

// seenFrontAgo records WhatsApp as last seen in front ago before now.
func (h *harness) seenFrontAgo(ago time.Duration) {
	h.env.front.mu.Lock()
	defer h.env.front.mu.Unlock()
	h.env.front.last = time.Now().Add(-ago)
}

// TestNoChatIsOpenedSoonAfterWhatsAppWasInFront: until WhatsApp has been out of the foreground
// for saveSettle, a draft that would open another chat waits, by link or by row; one for the
// chat already open does not.
func TestNoChatIsOpenedSoonAfterWhatsAppWasInFront(t *testing.T) {
	for _, id := range []int64{idAlice, idTeam, idOldGroup} {
		h := newHarness(t)
		h.seenFrontAgo(saveSettle - time.Second)
		_, err := h.draft(id, "x")
		require.ErrorIs(t, err, ErrInUse, "chat %d", id)
		require.ErrorIs(t, err, errNavigationWaits)
		assert.Contains(t, err.Error(), "may still be saving")
		assert.False(t, h.navigated(), "chat %d: navigated within saveSettle", id)
		assert.False(t, h.app.called(opScroll))
		assert.False(t, h.app.called(opSet))

		h = newHarness(t)
		h.seenFrontAgo(saveSettle + time.Second)
		out, err := h.draft(id, "x")
		require.NoError(t, err, "chat %d", id)
		assert.True(t, out.Verified)
	}

	h := newHarness(t)
	h.seenFrontAgo(time.Second)
	h.app.title = nameAlice
	out, err := h.draft(idAlice, "x")
	require.NoError(t, err, "the open chat needs no navigation")
	assert.True(t, out.Verified)
}

// TestEveryFrontmostCheckRecordsWhatsAppInFront: the record is fed by every check that asks which
// app is in front (here the in-use check of an earlier draft, and an app that cannot be
// determined), so a draft just after still waits.
func TestEveryFrontmostCheckRecordsWhatsAppInFront(t *testing.T) {
	for _, front := range []string{ax.BundleID, ""} {
		h := newHarness(t)
		h.front, h.idle = front, 1
		_, err := h.draft(idAlice, "x")
		require.ErrorIs(t, err, ErrInUse)
		h.front = otherApp
		_, err = h.draft(idAlice, "x")
		require.ErrorIs(t, err, errNavigationWaits, "front %q was not recorded", front)
		assert.False(t, h.navigated())
	}
}

// TestUnknownForegroundHistoryOpensNoChat: a fresh process does not know where the user just was,
// so it counts WhatsApp as in front at start; an Env with no record at all opens no chat.
func TestUnknownForegroundHistoryOpensNoChat(t *testing.T) {
	away, ok := newForeground(time.Now).awayFor()
	require.True(t, ok)
	assert.Less(t, away, time.Second)
	assert.NotNil(t, DefaultEnv().front)

	h := newHarness(t)
	h.env.front = nil
	_, err := h.draft(idAlice, "x")
	require.ErrorIs(t, err, errNavigationWaits)
	assert.False(t, h.navigated())
}

// TestScrollStopsWhenWhatsAppComesToTheFront: WhatsApp brought forward mid-scroll stops the scroll
// even with the Mac idle: no chat-list movement under a user who may be looking at it.
func TestScrollStopsWhenWhatsAppComesToTheFront(t *testing.T) {
	h := newHarness(t)
	h.app.mainRows = longList(30, nameHidden)
	h.app.shown = 8
	h.idle = 600
	h.app.onScroll = func(a *fakeApp) {
		if a.mainOff == 3 {
			h.front = ax.BundleID
		}
	}
	_, err := h.draft(idHidden, "x")
	require.ErrorIs(t, err, errNavigationWaits)
	assert.Empty(t, h.app.pressed())
	assert.Equal(t, 3, h.app.mainOff, "no scrolling, back included, once WhatsApp is in front")
	assert.False(t, h.app.called(opSet))
}

// TestNoBackOrScrollBackWhileWhatsAppIsInFront: after the row is pressed, going back from the
// Archived list and scrolling it back are skipped while WhatsApp is in front, even when idle.
func TestNoBackOrScrollBackWhileWhatsAppIsInFront(t *testing.T) {
	h := newHarness(t)
	h.app.archRows = longList(25, nameOldGroup)
	h.app.shown = 8
	h.idle = 600
	h.app.onPress = func(*fakeApp) { h.front = ax.BundleID }
	out, err := h.draft(idOldGroup, "x")
	require.NoError(t, err, "the row was pressed before WhatsApp came forward")
	assert.True(t, out.Verified)
	assert.False(t, h.app.called("PressArchivedBack"))
	assert.Equal(t, h.app.maxOff, h.app.archOff, "the list is not scrolled back")
}

// TestSavedDraftIsReadTwiceBeforeOpening: a saved draft WhatsApp writes late, between the two
// reads, makes the draft wait (it is never a terminal refusal), and the chat is not opened.
func TestSavedDraftIsReadTwiceBeforeOpening(t *testing.T) {
	for _, id := range []int64{idAlice, idTeam} { // by link, by row
		h := newHarness(t)
		reads := 0
		h.chats.afterSaved = func(f *fakeChats, chatID int64) {
			if chatID == id {
				reads++
				f.drafts[id] = "the user's words, saved late"
			}
		}
		_, err := h.draft(id, "x")
		require.ErrorIs(t, err, ErrBoxHasText, "chat %d", id)
		assert.Contains(t, err.Error(), "read differently")
		assert.Equal(t, 2, reads)
		assert.False(t, h.navigated(), "chat %d was opened", id)
		assert.False(t, h.app.called(opSet))
	}
}

// TestReplaceWaitsWhileTheSavedDraftChanges: a replacement whose saved draft still reads as the
// server's text once, then changes (the user's edit saved late), waits rather than opening the
// chat, which would erase the edit.
func TestReplaceWaitsWhileTheSavedDraftChanges(t *testing.T) {
	h := newHarness(t)
	h.chats.drafts[idAlice] = oldText
	h.chats.afterSaved = func(f *fakeChats, id int64) { f.drafts[id] = oldText + ", edited" }
	_, err := h.replace(idAlice, "new")
	require.ErrorIs(t, err, ErrBoxHasText)
	require.NotErrorIs(t, err, ErrNotOurs, "a changing saved draft waits; it is not a final answer")
	assert.False(t, h.navigated())
	assert.False(t, h.app.called(opSet))
}

// TestReplaceWaitsWhileWhatsAppIsInFront: update and cancel follow the same rule as a new draft.
func TestReplaceWaitsWhileWhatsAppIsInFront(t *testing.T) {
	h := newHarness(t)
	h.front, h.idle = ax.BundleID, 600
	h.chats.drafts[idAlice] = oldText
	_, err := h.replace(idAlice, "")
	require.ErrorIs(t, err, errNavigationWaits)
	assert.False(t, h.navigated())

	h = newHarness(t)
	h.seenFrontAgo(time.Second)
	h.chats.drafts[idAlice] = oldText
	_, err = h.replace(idAlice, "new")
	require.ErrorIs(t, err, errNavigationWaits)
	assert.False(t, h.navigated())
}

// TestQueuePlacesTheOpenChatsDraftPastOneThatMustWait: while WhatsApp is in front and idle, a
// queued draft that needs another chat opened waits, and one for the open chat behind it is still
// placed.
func TestQueuePlacesTheOpenChatsDraftPastOneThatMustWait(t *testing.T) {
	qh := newQueueHarness(t)
	qh.useWhatsApp()
	other := qh.submit(t, idTeam, "for the team")
	open := qh.submit(t, idAlice, "for Alice")
	qh.app.title = nameAlice
	qh.idle = 600 // in front, but idle
	qh.clock.advance(queueTick)
	qh.tick()
	assert.Equal(t, StateQueued, qh.status(t, other.ID).State)
	assert.Equal(t, reasonFront, qh.status(t, other.ID).Reason)
	assert.Equal(t, StatePlaced, qh.status(t, open.ID).State)
	assert.Equal(t, []string{"for Alice"}, qh.setValues())
	assert.False(t, qh.navigated())
}

// TestQueueUpdateAndCancelWaitForWhatsAppToSettle: a placed draft's update or cancel made just
// after the user left WhatsApp, with the chat no longer open, waits saveSettle before the chat is
// opened, so an edit the user made there and WhatsApp has yet to save is not erased.
func TestQueueUpdateAndCancelWaitForWhatsAppToSettle(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		qh := newQueueHarness(t)
		id := qh.placed(t, "v1")
		links := countOp(qh.app.ops(), "OpenLink")
		qh.useWhatsApp()
		qh.q.sample()
		qh.leaveWhatsApp()
		qh.app.title = nameSomebody // the user moved on; WhatsApp has saved the draft, or will
		qh.app.composers[nameAlice] = ""
		qh.chats.drafts[idAlice] = "v1"
		var err error
		if cancel {
			_, err = qh.q.Cancel(context.Background(), id)
		} else {
			_, err = qh.q.Update(context.Background(), id, "v2")
		}
		require.NoError(t, err)
		assert.Contains(t, qh.status(t, id).Reason, reasonFront[:30], "cancel %v", cancel)
		assert.Equal(t, links, countOp(qh.app.ops(), "OpenLink"), "cancel %v: opened within saveSettle", cancel)
		assert.Equal(t, 1, qh.sets(), "only the placement set the box")

		qh.clock.advance(saveSettle)
		qh.tick()
		assert.Equal(t, links+1, countOp(qh.app.ops(), "OpenLink"))
		want := "v2"
		if cancel {
			want = ""
		}
		assert.Equal(t, want, qh.app.composers[nameAlice], "cancel %v", cancel)
	}
}

// TestNoBackFromAnArchivedListTheUserOpened: if the user has the Archived list open and the chat's
// row is not on it, the Archived entry cannot be pressed, and Back is not pressed either: only a
// list drafting opened itself is left.
func TestNoBackFromAnArchivedListTheUserOpened(t *testing.T) {
	h := newHarness(t)
	h.app.archived = true
	h.app.archRows = []string{"Someone Else"}
	_, err := h.draft(idOldGroup, "x")
	require.ErrorIs(t, err, ErrCannotPlace)
	assert.False(t, h.app.called("PressArchivedBack"))
	assert.True(t, h.app.archived, "the user's Archived list is left open")
}

// TestReplaceDecidesOnTwoReadsThatAgree: a saved draft that is not the server's text on the first
// read but is on the second (WhatsApp saving the untouched draft late) waits rather than giving up
// on the draft; one that is not the server's text on both reads is the user's, and is left alone.
func TestReplaceDecidesOnTwoReadsThatAgree(t *testing.T) {
	h := newHarness(t)
	reads := 0
	h.chats.afterSaved = func(f *fakeChats, id int64) {
		reads++
		f.drafts[id] = oldText // saved late, untouched
	}
	_, err := h.replace(idAlice, "new")
	require.ErrorIs(t, err, ErrBoxHasText)
	require.NotErrorIs(t, err, ErrNotOurs)
	assert.Equal(t, 2, reads)
	assert.False(t, h.navigated())

	h = newHarness(t)
	reads = 0
	h.chats.drafts[idAlice] = oldText + ", edited"
	h.chats.afterSaved = func(*fakeChats, int64) { reads++ }
	_, err = h.replace(idAlice, "new")
	require.ErrorIs(t, err, ErrNotOurs)
	assert.Equal(t, 2, reads, "decided on two reads")
	assert.False(t, h.navigated())
	assert.False(t, h.app.called(opSet))
}
