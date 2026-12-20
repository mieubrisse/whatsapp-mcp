//go:build darwin

package draft

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swade1987/whatsapp-mcp/pkg/draft/ax"
	"github.com/swade1987/whatsapp-mcp/pkg/store"
)

const liveText = "whatsapp-mcp live test"

// liveChat names the one chat a live test may draft into, press or navigate to: a chat you own
// and agree to use for tests (your own "message yourself" chat is a good choice). Both the ID and
// the exact name must be given, and the test refuses unless the chat with that ID has that name.
func liveChat(t *testing.T) (id int64, name string) {
	t.Helper()
	id, err := strconv.ParseInt(os.Getenv("WAMCP_LIVE_CHAT_ID"), 10, 64)
	name = os.Getenv("WAMCP_LIVE_CHAT_NAME")
	if err != nil || name == "" {
		t.Skip("set WAMCP_LIVE_CHAT_ID and WAMCP_LIVE_CHAT_NAME to a chat you agree to use for live tests")
	}
	return id, name
}

// TestLiveDraftOwnChat drafts into the live-test chat through the real app, then clears the box.
// It skips rather than risk interrupting you or touching your text: if WhatsApp is (or may be)
// frontmost, has no window, or the chat has a saved draft or text in its open message box.
func TestLiveDraftOwnChat(t *testing.T) {
	if os.Getenv("WAMCP_LIVE") != "1" {
		t.Skip("set WAMCP_LIVE=1 to draft into the live-test chat in the running WhatsApp app")
	}
	liveChatID, liveChatName := liveChat(t)
	ctx := context.Background()
	front := ax.FrontmostBundleID()
	if front == ax.BundleID || front == "" {
		t.Skipf("WhatsApp may be frontmost (frontmost=%q); not touching it", front)
	}

	s, err := store.Open(store.DefaultContainerDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	chat, err := s.Chat(ctx, liveChatID)
	require.NoError(t, err)
	require.Equal(t, liveChatName, chat.Name, "chat %d is not the live-test chat; not touching it", liveChatID)
	if saved, err := s.SavedDraft(ctx, liveChatID); err != nil || saved != "" {
		t.Skipf("chat %d has a saved draft (err=%v); not touching it", liveChatID, err)
	}

	app, err := ax.OpenApp()
	require.NoError(t, err)
	t.Cleanup(app.Close)
	if !app.HasWindow() {
		t.Skip("WhatsApp has no window; the link would bring it forward")
	}
	if title, err := app.ChatTitle(); err == nil && normalize(title) == liveChatName {
		v, err := app.ComposerValue()
		require.NoError(t, err)
		if v != "" {
			t.Skipf("chat %d's message box has text; not touching it", liveChatID)
		}
	}

	// Clear the draft afterwards, but only while the live-test chat is open and its box
	// holds exactly the test text, so nothing else can be erased.
	t.Cleanup(func() {
		title, err := app.ChatTitle()
		if err != nil || normalize(title) != liveChatName {
			t.Errorf("not clearing: the open chat is %q (err=%v); check chat %d by hand", title, err, liveChatID)
			return
		}
		v, err := app.ComposerValue()
		if err != nil || v != liveText {
			t.Logf("not clearing: the box holds %q (err=%v)", v, err)
			return
		}
		require.NoError(t, app.SetComposerValue(""))
		v, err = app.ComposerValue()
		assert.NoError(t, err)
		assert.Empty(t, v, "the box was not cleared")
	})

	env := DefaultEnv()
	// Stricter than production: refuse outright if WhatsApp comes to the front.
	env.IdleThreshold = 24 * time.Hour
	// A fresh Env counts WhatsApp as in front now, and opens no other chat
	// until saveSettle has passed.
	time.Sleep(env.SaveSettle)
	start := time.Now()
	out, err := New(s, env).Draft(ctx, liveChatID, liveText)
	elapsed := time.Since(start)
	after := ax.FrontmostBundleID()
	t.Logf("frontmost before=%q after=%q; Draft took %v", front, after, elapsed)

	require.NoError(t, err)
	assert.True(t, out.Verified)
	assert.Equal(t, liveChatID, out.ChatID)
	assert.Equal(t, front, after, "drafting changed the frontmost app")
}
