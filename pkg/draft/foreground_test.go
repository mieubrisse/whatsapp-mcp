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

// TestNothingIsSentSoonAfterWhatsAppWasInFront: until WhatsApp has been out of the foreground for
// saveSettle, nothing is opened or sent, by link, by row, or in the chat already open.
func TestNothingIsSentSoonAfterWhatsAppWasInFront(t *testing.T) {
	for _, id := range []int64{idAlice, idTeam, idOldGroup} {
		h := newHarness(t)
		h.seenFrontAgo(saveSettle - time.Second)
		err := h.send(id, "x")
		require.ErrorIs(t, err, ErrInUse, "chat %d", id)
		assert.Contains(t, err.Error(), "in the background for")
		assert.False(t, h.navigated(), "chat %d: navigated within saveSettle", id)
		assert.False(t, h.app.called(opScroll))
		assert.False(t, h.app.called(opSet))

		h = newHarness(t)
		h.seenFrontAgo(saveSettle + time.Second)
		require.NoError(t, h.send(id, "x"), "chat %d", id)
		assert.True(t, h.app.called(opSend))
	}

	h := newHarness(t)
	h.seenFrontAgo(time.Second)
	h.app.title = nameAlice
	require.ErrorIs(t, h.send(idAlice, "x"), ErrInUse, "the open chat waits too")
	assert.False(t, h.app.called(opSet))
}

// TestNothingIsSentWithoutAnUnbrokenWatch: with the watch required, nothing is sent until the
// frontmost app has been asked without a break of over maxCheckGap for saveSettle, so a visit to
// WhatsApp between two checks cannot go unseen.
func TestNothingIsSentWithoutAnUnbrokenWatch(t *testing.T) {
	c := newClock()
	h := newHarness(t)
	h.env.front = &foreground{now: c.now, requireWatch: true}
	err := h.send(idAlice, "x")
	require.ErrorIs(t, err, ErrInUse)
	assert.Contains(t, err.Error(), "watched")
	assert.False(t, h.navigated())

	// Watched every frontWatchEvery for saveSettle: sent.
	for elapsed := time.Duration(0); elapsed <= saveSettle; elapsed += frontWatchEvery {
		c.advance(frontWatchEvery)
		h.env.inFront()
	}
	require.NoError(t, h.send(idAlice, "x"))

	// A gap longer than maxCheckGap breaks the watch.
	h = newHarness(t)
	h.env.front = &foreground{now: c.now, requireWatch: true}
	for elapsed := time.Duration(0); elapsed <= saveSettle; elapsed += frontWatchEvery {
		c.advance(frontWatchEvery)
		h.env.inFront()
	}
	c.advance(maxCheckGap + time.Second)
	require.ErrorIs(t, h.send(idAlice, "x"), ErrInUse)
	assert.False(t, h.navigated())
}

// TestQueueWatcherKeepsWatchingWhilePending: Run's watcher asks which app is frontmost while a
// message is pending, so the watch the send needs builds up between ticks.
func TestQueueWatcherKeepsWatchingWhilePending(t *testing.T) {
	h := newHarness(t)
	h.env.front = newForeground(time.Now)
	q, err := OpenQueue(t.TempDir(), h.env, func() (*Sender, error) { return h.d, nil })
	require.NoError(t, err)
	t.Cleanup(func() { _ = q.Close() })
	q.pending.Store(true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go q.watchFront(ctx)
	require.Eventually(t, func() bool { return h.env.front.watchedFor() >= 2*frontWatchEvery },
		10*time.Second, 50*time.Millisecond)
}

// TestEveryFrontmostCheckRecordsWhatsAppInFront: the record is fed by every check that asks which
// app is in front (here an earlier send's, and an app that cannot be determined), so a send just
// after still waits.
func TestEveryFrontmostCheckRecordsWhatsAppInFront(t *testing.T) {
	for _, front := range []string{ax.BundleID, ""} {
		h := newHarness(t)
		h.front, h.idle = front, 600
		require.ErrorIs(t, h.send(idAlice, "x"), ErrInUse)
		h.front = otherApp
		err := h.send(idAlice, "x")
		require.ErrorIs(t, err, ErrInUse, "front %q was not recorded", front)
		assert.Contains(t, err.Error(), "in the background for")
		assert.False(t, h.navigated())
	}
}

// TestUnknownForegroundHistorySendsNothing: a fresh process does not know where the user just was,
// so it counts WhatsApp as in front at start; an Env with no record at all sends nothing.
func TestUnknownForegroundHistorySendsNothing(t *testing.T) {
	away, ok := newForeground(time.Now).awayFor()
	require.True(t, ok)
	assert.Less(t, away, time.Second)
	assert.NotNil(t, DefaultEnv().front)

	h := newHarness(t)
	h.env.front = nil
	require.ErrorIs(t, h.send(idAlice, "x"), ErrInUse)
	assert.False(t, h.navigated())
	assert.False(t, h.app.called(opSet))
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
	require.ErrorIs(t, h.send(idHidden, "x"), ErrInUse)
	assert.Empty(t, h.app.pressed())
	assert.Equal(t, 3, h.app.mainOff, "no scrolling, back included, once WhatsApp is in front")
	assert.False(t, h.app.called(opSet))
}

// TestWhatsAppInFrontAfterTheRowPressStopsTheSend: once the row is pressed, WhatsApp coming forward
// stops the send before the box is touched, and going back from the Archived list and scrolling it
// back are skipped.
func TestWhatsAppInFrontAfterTheRowPressStopsTheSend(t *testing.T) {
	h := newHarness(t)
	h.app.archRows = longList(25, nameOldGroup)
	h.app.shown = 8
	h.idle = 600
	h.app.onPress = func(*fakeApp) { h.front = ax.BundleID }
	require.ErrorIs(t, h.send(idOldGroup, "x"), ErrInUse)
	assert.False(t, h.app.called(opSet))
	assert.False(t, h.app.called(opSend))
	assert.False(t, h.app.called("PressArchivedBack"))
	assert.Equal(t, h.app.maxOff, h.app.archOff, "the list is not scrolled back")
}

// TestSavedDraftIsReadTwiceBeforeOpening: a saved draft WhatsApp writes late, between the two
// reads, makes the message wait for its chat (it is never a terminal refusal), and the chat is
// not opened.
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
		err := h.send(id, "x")
		require.ErrorIs(t, err, ErrChatHasText, "chat %d", id)
		assert.Contains(t, err.Error(), "read differently")
		assert.Equal(t, 2, reads)
		assert.False(t, h.navigated(), "chat %d was opened", id)
		assert.False(t, h.app.called(opSet))
	}
}

// TestSavedDraftCheckedForTheOpenChatToo: a saved draft holds up a send even to the chat already
// open, as the procedure requires.
func TestSavedDraftCheckedForTheOpenChatToo(t *testing.T) {
	h := newHarness(t)
	h.app.title = nameDave // Dave has a saved draft
	require.ErrorIs(t, h.send(idDave, "x"), ErrChatHasText)
	assert.False(t, h.app.called(opSet))
}

// TestOpenBoxTextHoldsEverySendButOwnChatsOnlyItsOwn: text in another chat's open box is a global
// wait (ErrBoxHasText alone); text in the target chat's own open box waits for that chat only.
func TestOpenBoxTextHoldsEverySendButOwnChatsOnlyItsOwn(t *testing.T) {
	h := newHarness(t)
	h.app.composers[nameSomebody] = usersWords
	err := h.send(idAlice, "x")
	require.ErrorIs(t, err, ErrBoxHasText)
	require.NotErrorIs(t, err, ErrChatHasText)
	assert.False(t, h.navigated())
	assert.Equal(t, usersWords, h.app.composers[nameSomebody])

	h = newHarness(t)
	h.app.title = nameAlice
	h.app.composers[nameAlice] = usersWords
	require.ErrorIs(t, h.send(idAlice, "x"), ErrChatHasText)
	assert.False(t, h.app.called(opSet))
	assert.Equal(t, usersWords, h.app.composers[nameAlice])
}

// TestNoBackFromAnArchivedListTheUserOpened: if the user has the Archived list open and the chat's
// row is not on it, the Archived entry cannot be pressed, and Back is not pressed either: only a
// list this server opened itself is left.
func TestNoBackFromAnArchivedListTheUserOpened(t *testing.T) {
	h := newHarness(t)
	h.app.archived = true
	h.app.archRows = []string{"Someone Else"}
	require.ErrorIs(t, h.send(idOldGroup, "x"), ErrCannotSend)
	assert.False(t, h.app.called("PressArchivedBack"))
	assert.True(t, h.app.archived, "the user's Archived list is left open")
}
