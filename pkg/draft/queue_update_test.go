package draft

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setValues returns every value the message box was set to, in order.
func (h *harness) setValues() []string {
	h.app.mu.Lock()
	defer h.app.mu.Unlock()
	var out []string
	for _, c := range h.app.log {
		if c.op == opSet {
			out = append(out, c.arg)
		}
	}
	return out
}

func TestQueueCancelPlacedEmptiesItsOwnBox(t *testing.T) {
	qh := newQueueHarness(t)
	id := qh.placed(t, "too late")
	got, err := qh.q.Cancel(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, StateCanceled, got.State)
	assert.Equal(t, reasonCleared, got.Reason)
	assert.Empty(t, qh.app.composers[nameAlice], "the server's own text is removed")
	assert.Equal(t, []string{"too late", ""}, qh.setValues())
}

func TestQueueCancelPlacedLeavesTheUsersTextAlone(t *testing.T) {
	qh := newQueueHarness(t)
	id := qh.placed(t, "see you at 5")
	qh.app.composers[nameAlice] = "see you at 5!" // the user edited it
	got, err := qh.q.Cancel(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, StateCanceled, got.State)
	assert.Equal(t, reasonNotOurs, got.Reason)
	assert.Equal(t, "see you at 5!", qh.app.composers[nameAlice])
	assert.Equal(t, 1, qh.sets(), "only the placement set the box")
}

func TestQueueCancelPlacedWhileInUseEmptiesTheBoxLater(t *testing.T) {
	qh := newQueueHarness(t)
	id := qh.placed(t, "hold on")
	qh.useWhatsApp()
	got, err := qh.q.Cancel(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, StateCanceled, got.State)
	assert.Contains(t, got.Reason, "once it safely can")
	assert.Equal(t, "hold on", qh.app.composers[nameAlice])

	// A new draft for the chat waits for the box to be emptied.
	next := qh.submit(t, idAlice, "next")
	assert.Equal(t, reasonEarlier, next.Reason)

	qh.leaveWhatsApp()
	qh.tick()
	assert.Equal(t, reasonCleared, qh.status(t, id).Reason)
	assert.Equal(t, StatePlaced, qh.status(t, next.ID).State, "placed once the box was emptied")
	assert.Equal(t, "next", qh.app.composers[nameAlice])
}

func TestQueueCancelSentDraftIsRefused(t *testing.T) {
	qh := newQueueHarness(t)
	id := qh.placed(t, "done")
	qh.chats.receive(idAlice, true, "done")
	_, err := qh.q.Cancel(context.Background(), id)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already sent")
	assert.Equal(t, StateSent, qh.status(t, id).State)
}

func TestQueueUpdateQueuedKeepsItsPlace(t *testing.T) {
	qh := newQueueHarness(t)
	qh.useWhatsApp()
	first := qh.submit(t, idTeam, "first")
	second := qh.submit(t, idTeam, "second")
	got, err := qh.q.Update(context.Background(), first.ID, "first, revised")
	require.NoError(t, err)
	assert.Equal(t, StateQueued, got.State)
	assert.Equal(t, "first, revised", got.Text)
	assert.Equal(t, first.QueuedAt, got.QueuedAt)

	qh.leaveWhatsApp()
	qh.tick()
	assert.Equal(t, StatePlaced, qh.status(t, first.ID).State, "still placed first")
	assert.Equal(t, StateQueued, qh.status(t, second.ID).State)
	assert.Equal(t, "first, revised", qh.app.composers[nameTeam])
}

func TestQueueUpdatePlacedReplacesItsOwnText(t *testing.T) {
	qh := newQueueHarness(t)
	id := qh.placed(t, "see you at 5")
	qh.clock.advance(time.Minute)
	got, err := qh.q.Update(context.Background(), id, "see you at 6")
	require.NoError(t, err)
	assert.Equal(t, StatePlaced, got.State)
	assert.Equal(t, "see you at 6", got.Text)
	assert.WithinDuration(t, qh.clock.t, got.PlacedAt, 0, "a new placed time")
	assert.Equal(t, "see you at 6", qh.app.composers[nameAlice])

	// The new text is what counts as sent.
	qh.app.composers[nameAlice] = ""
	qh.chats.receive(idAlice, true, "see you at 6")
	qh.tick()
	assert.Equal(t, StateSent, qh.status(t, id).State)
}

func TestQueueUpdatePlacedInAChatNoLongerOpen(t *testing.T) {
	qh := newQueueHarness(t)
	id := qh.placed(t, "v1")
	// The user moved to another chat; WhatsApp saved the draft.
	qh.app.title = nameSomebody
	qh.app.composers[nameAlice] = ""
	qh.chats.drafts[idAlice] = "v1"
	got, err := qh.q.Update(context.Background(), id, "v2")
	require.NoError(t, err)
	assert.Equal(t, StatePlaced, got.State)
	assert.True(t, qh.app.called("OpenLink"))
	assert.Equal(t, "v2", qh.app.composers[nameAlice])
}

func TestQueueUpdatePlacedWhileInUseIsQueued(t *testing.T) {
	qh := newQueueHarness(t)
	id := qh.placed(t, "v1")
	qh.useWhatsApp()
	got, err := qh.q.Update(context.Background(), id, "v2")
	require.NoError(t, err)
	assert.Equal(t, StateQueued, got.State)
	assert.Equal(t, reasonInUse, got.Reason)
	assert.Equal(t, minRetryAfter, got.RetryAfter)
	assert.Equal(t, "v1", qh.app.composers[nameAlice])

	qh.leaveWhatsApp()
	qh.tick()
	assert.Equal(t, StatePlaced, qh.status(t, id).State)
	assert.Equal(t, "v2", qh.app.composers[nameAlice])
}

func TestQueueUpdateRefusesTextTheServerDidNotWrite(t *testing.T) {
	qh := newQueueHarness(t)
	id := qh.placed(t, "v1")
	qh.app.composers[nameAlice] = "v1 and the user's own words"
	_, err := qh.q.Update(context.Background(), id, "v2")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no longer holds exactly the draft")
	assert.Equal(t, "v1 and the user's own words", qh.app.composers[nameAlice])
	got := qh.status(t, id)
	assert.Equal(t, StatePlaced, got.State, "still watched as before")
	assert.Equal(t, "v1", got.Text)

	// Nor an emptied box: the draft was sent or cleared.
	qh.app.composers[nameAlice] = ""
	_, err = qh.q.Update(context.Background(), id, "v2")
	require.Error(t, err)
	assert.Empty(t, qh.app.composers[nameAlice])
	assert.Equal(t, 1, qh.sets())
}

func TestQueueUpdateQueuedReplacementGivesUpOnTheUsersText(t *testing.T) {
	qh := newQueueHarness(t)
	id := qh.placed(t, "v1")
	qh.useWhatsApp()
	_, err := qh.q.Update(context.Background(), id, "v2")
	require.NoError(t, err)
	qh.app.composers[nameAlice] = "v1, edited by the user"
	qh.leaveWhatsApp()
	qh.tick()
	got := qh.status(t, id)
	assert.Equal(t, StatePlaced, got.State)
	assert.Equal(t, "v1", got.Text)
	assert.Contains(t, got.Reason, "the update was not placed")
	assert.Equal(t, "v1, edited by the user", qh.app.composers[nameAlice])
}

func TestQueueUpdateFinishedDraftIsRefused(t *testing.T) {
	qh := newQueueHarness(t)
	id := qh.placed(t, "v1")
	qh.chats.receive(idAlice, true, "v1")
	qh.tick()
	_, err := qh.q.Update(context.Background(), id, "v2")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "create a new draft")
	_, err = qh.q.Update(context.Background(), id, "")
	require.Error(t, err)
}

func TestQueueRetriesAFailureThatMayPass(t *testing.T) {
	qh := newQueueHarness(t)
	qh.useWhatsApp()
	st := qh.submit(t, idAlice, "hi")
	qh.leaveWhatsApp()
	qh.app.linkTitle["447700900001"] = nameElse // WhatsApp does not open the chat this time
	qh.tick()
	got := qh.status(t, st.ID)
	assert.Equal(t, StateQueued, got.State)
	assert.Contains(t, got.Reason, "try 1 of 3")
	qh.app.linkTitle["447700900001"] = nameAlice
	qh.app.title = nameSomebody
	qh.tick()
	assert.Equal(t, StatePlaced, qh.status(t, st.ID).State)
}

func TestQueueGivesUpAfterMaxAttempts(t *testing.T) {
	qh := newQueueHarness(t)
	qh.useWhatsApp()
	st := qh.submit(t, idAlice, "hi")
	qh.leaveWhatsApp()
	qh.app.linkTitle["447700900001"] = nameElse
	for range maxPlaceAttempts {
		qh.app.title = nameSomebody
		qh.tick()
	}
	got := qh.status(t, st.ID)
	assert.Equal(t, StateFailed, got.State)
	assert.Contains(t, got.Reason, "did not open")
	assert.Zero(t, qh.sets())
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

// oldText is the text the server placed, in the Replace tests.
const oldText = "old"

func TestReplaceRequiresExactlyTheServersText(t *testing.T) {
	cases := map[string]struct {
		open, box, saved string
		wantErr          error
	}{
		"open chat holding exactly old":        {open: nameTeam, box: oldText},
		"open chat holding old plus more":      {open: nameTeam, box: "old!", wantErr: ErrNotOurs},
		"open chat holding old, other spacing": {open: nameTeam, box: "old ", wantErr: ErrNotOurs},
		"open chat with an empty box":          {open: nameTeam, box: "", wantErr: ErrNotOurs},
		"closed chat saving exactly old":       {open: nameSomebody, saved: oldText},
		"closed chat saving other text":        {open: nameSomebody, saved: "older", wantErr: ErrNotOurs},
		"closed chat saving nothing":           {open: nameSomebody, wantErr: ErrNotOurs},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.app.title = tc.open
			h.app.composers[nameTeam] = tc.box
			if tc.saved != "" {
				h.chats.drafts[idTeam] = tc.saved
				h.app.restore[nameTeam] = tc.saved // WhatsApp restores it on opening the chat
			}
			_, err := h.replace(idTeam, "old", "new")
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				assert.False(t, h.app.called(opSet))
				return
			}
			require.NoError(t, err)
			assert.Equal(t, "new", h.app.composers[nameTeam])
		})
	}
}

func TestReplaceKeepsEveryOtherCheck(t *testing.T) {
	h := newHarness(t)
	h.app.title = nameTeam
	h.app.composers[nameTeam] = "old"
	h.useWhatsApp()
	_, err := h.replace(idTeam, "old", "new")
	require.ErrorIs(t, err, ErrInUse)
	h.leaveWhatsApp()
	_, err = h.replace(idTwinA, "old", "new")
	require.ErrorIs(t, err, ErrCannotPlace)
	assert.Equal(t, "old", h.app.composers[nameTeam])
	assert.False(t, h.app.called(opSet))
}

// replace runs one Replace with the harness's current environment.
func (h *harness) replace(id int64, old, text string) (Outcome, error) {
	h.d.env = *h.env
	return h.d.Replace(context.Background(), id, old, text)
}
