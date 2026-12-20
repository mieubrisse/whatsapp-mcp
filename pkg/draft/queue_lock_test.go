package draft

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// holdLock takes the placement lock as another process would, with a short wait for callers,
// and returns the function that releases it.
func (qh *queueHarness) holdLock(t *testing.T) func() {
	t.Helper()
	qh.q.lockWait = 20 * time.Millisecond
	unlock, err := acquire(context.Background(), qh.q.lockPath, 0, time.Millisecond, "test")
	require.NoError(t, err)
	t.Cleanup(unlock)
	return unlock
}

// TestSetReasonLeavesAFinishedDraftAlone: a late "another draft is being placed" never overwrites
// the reason of a draft that has moved on, such as a failed draft's warning to check the chat.
func TestSetReasonLeavesAFinishedDraftAlone(t *testing.T) {
	qh := newQueueHarness(t)
	qh.useWhatsApp()
	st := qh.submit(t, idAlice, "hi")
	ctx := context.Background()
	e, err := qh.q.get(ctx, st.ID)
	require.NoError(t, err)
	require.NoError(t, qh.q.fail(ctx, e, reasonUnverified))
	require.NoError(t, qh.q.setReason(ctx, st.ID, reasonBusy))
	got := qh.status(t, st.ID)
	assert.Equal(t, StateFailed, got.State)
	assert.Equal(t, reasonUnverified, got.Reason)

	queued := qh.submit(t, idTeam, "hi")
	require.NoError(t, qh.q.setReason(ctx, queued.ID, reasonBusy))
	assert.Equal(t, reasonBusy, qh.status(t, queued.ID).Reason, "a queued draft's reason is still set")
}

// TestChangingADraftLeftMidPlacementSaysItIsBeingRecovered: update_draft and cancel_draft on a draft
// a stopped server left mid-placement say what is happening, not that a queued draft cannot change.
func TestChangingADraftLeftMidPlacementSaysItIsBeingRecovered(t *testing.T) {
	qh := newQueueHarness(t)
	qh.useWhatsApp()
	st := qh.submit(t, idAlice, "hi")
	_, err := qh.q.db.ExecContext(context.Background(), `UPDATE drafts SET state = ? WHERE id = ?`, statePlacing, st.ID)
	require.NoError(t, err)
	_, err = qh.q.Cancel(context.Background(), st.ID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "is recovering it")
	assert.NotContains(t, err.Error(), "is queued")
	_, err = qh.q.Update(context.Background(), st.ID, "v2")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "is recovering it")
	assert.NotContains(t, err.Error(), "is queued")
}

// TestUpdateAndCancelWhileTheLockIsBusy: when another placement holds the lock past the wait, a
// draft not yet in a message box is still changed or canceled at once; one in a box is left
// as it is, with a time to try again.
func TestUpdateAndCancelWhileTheLockIsBusy(t *testing.T) {
	ctx := context.Background()
	qh := newQueueHarness(t)
	placed := qh.placed(t, "v1")
	qh.useWhatsApp()
	queued := qh.submit(t, idTeam, "first")
	qh.holdLock(t)

	got, err := qh.q.Update(ctx, queued.ID, "first, revised")
	require.NoError(t, err)
	assert.Equal(t, StateQueued, got.State)
	assert.Equal(t, "first, revised", got.Text)

	_, err = qh.q.Update(ctx, placed, "v2")
	require.ErrorIs(t, err, ErrBusy)
	assert.Contains(t, err.Error(), "retry_after_s: 60")
	assert.Equal(t, "v1", qh.status(t, placed).Text, "nothing changed")
	assert.Equal(t, StatePlaced, qh.status(t, placed).State)

	_, err = qh.q.Cancel(ctx, placed)
	require.ErrorIs(t, err, ErrBusy)
	assert.Equal(t, StatePlaced, qh.status(t, placed).State, "nothing changed")

	got, err = qh.q.Cancel(ctx, queued.ID)
	require.NoError(t, err)
	assert.Equal(t, StateCanceled, got.State)

	_, err = qh.q.Update(ctx, queued.ID, "again")
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrBusy, "a finished draft is refused as such, not told to retry")
	assert.Contains(t, err.Error(), "is canceled")
	assert.Equal(t, "v1", qh.app.composers[nameAlice])
	assert.Equal(t, 1, qh.sets())
}

// TestUnlockedChangesNeverTouchADraftBeingPlaced: the unlocked writes apply only to a queued
// draft, so a draft marked placing keeps the text being placed.
func TestUnlockedChangesNeverTouchADraftBeingPlaced(t *testing.T) {
	ctx := context.Background()
	qh := newQueueHarness(t)
	qh.useWhatsApp()
	st := qh.submit(t, idTeam, "being placed")
	_, err := qh.q.db.ExecContext(ctx, `UPDATE drafts SET state = ? WHERE id = ?`, statePlacing, st.ID)
	require.NoError(t, err)
	_, err = qh.q.updateUnlocked(ctx, st.ID, "changed")
	require.ErrorIs(t, err, ErrBusy)
	_, err = qh.q.cancelUnlocked(ctx, st.ID)
	require.ErrorIs(t, err, ErrBusy)
	e, err := qh.q.get(ctx, st.ID)
	require.NoError(t, err)
	assert.Equal(t, statePlacing, e.state)
	assert.Equal(t, "being placed", e.text)
}

// TestAttemptPlacesTheTextCurrentWhenItStarts: a placement reads the text only once the draft is
// marked placing, so an unlocked update made after the worker listed the queue is what is placed,
// and a draft canceled meanwhile is not placed at all.
func TestAttemptPlacesTheTextCurrentWhenItStarts(t *testing.T) {
	ctx := context.Background()
	qh := newQueueHarness(t)
	qh.useWhatsApp()
	st := qh.submit(t, idTeam, "stale")
	other := qh.submit(t, idMarked, "canceled meanwhile")
	qh.leaveAndSettle()
	d, err := qh.q.drafter()
	require.NoError(t, err)

	e, err := qh.q.get(ctx, st.ID) // as listed by the worker
	require.NoError(t, err)
	_, err = qh.q.updateUnlocked(ctx, st.ID, "fresh")
	require.NoError(t, err)
	require.NoError(t, qh.q.attempt(ctx, d, e, false))
	got := qh.status(t, st.ID)
	assert.Equal(t, StatePlaced, got.State)
	assert.Equal(t, "fresh", got.PlacedText)
	assert.Equal(t, "fresh", qh.app.composers[nameTeam])

	e, err = qh.q.get(ctx, other.ID)
	require.NoError(t, err)
	_, err = qh.q.cancelUnlocked(ctx, other.ID)
	require.NoError(t, err)
	require.NoError(t, qh.q.attempt(ctx, d, e, false))
	assert.Equal(t, StateCanceled, qh.status(t, other.ID).State)
	assert.Equal(t, []string{"fresh"}, qh.setValues(), "the canceled draft was never set")
}

// TestOpenQueueMakesTheStateDirPrivate: SQLite's -journal file beside the queue follows the umask
// and holds draft text, so an existing, looser state directory is tightened to 0700.
func TestOpenQueueMakesTheStateDirPrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	require.NoError(t, os.Mkdir(dir, 0o755))
	require.NoError(t, os.Chmod(dir, 0o755)) // whatever the umask
	h := newHarness(t)
	q, err := OpenQueue(dir, h.env, func() (*Drafter, error) { return h.d, nil })
	require.NoError(t, err)
	t.Cleanup(func() { _ = q.Close() })
	info, err := os.Stat(dir)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())
}

// TestLockedUpdateLosesToAnUnlockedCancel: an update made with the lock, on a draft read as queued,
// does not bring back a draft an unlocked cancel has just finished.
func TestLockedUpdateLosesToAnUnlockedCancel(t *testing.T) {
	ctx := context.Background()
	qh := newQueueHarness(t)
	qh.useWhatsApp()
	st := qh.submit(t, idTeam, "first")
	e, err := qh.q.get(ctx, st.ID)
	require.NoError(t, err)
	_, err = qh.q.cancelUnlocked(ctx, st.ID)
	require.NoError(t, err)
	_, err = qh.q.updateNotPlaced(ctx, e, "revised")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "is canceled")
	got := qh.status(t, st.ID)
	assert.Equal(t, StateCanceled, got.State)
	assert.Equal(t, "first", got.Text)
}
