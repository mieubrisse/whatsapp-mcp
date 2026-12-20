//go:build darwin

package draft

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swade1987/whatsapp-mcp/pkg/draft/ax"
	"github.com/swade1987/whatsapp-mcp/pkg/store"
)

// liveChat names the one chat a live test may send to, press or navigate to: a chat you own and
// agree to use for tests (your own "message yourself" chat is the right choice, since this test
// really sends). Both the ID and the exact name must be given, and the test refuses unless the
// chat with that ID has that name.
func liveChat(t *testing.T) (id int64, name string) {
	t.Helper()
	id, err := strconv.ParseInt(os.Getenv("WAMCP_LIVE_CHAT_ID"), 10, 64)
	name = os.Getenv("WAMCP_LIVE_CHAT_NAME")
	if err != nil || name == "" {
		t.Skip("set WAMCP_LIVE_CHAT_ID and WAMCP_LIVE_CHAT_NAME to a chat you agree to use for live tests")
	}
	return id, name
}

// TestLiveSendOwnChat sends one message to the live-test chat through the real app and confirms
// it in WhatsApp's database. It is the probe for the send button (ChatBar_SendButton): it shows
// whether setting the box makes the button appear, and whether pressing it sends exactly the
// text set. It skips rather than risk interrupting you or touching your text: if WhatsApp is (or
// may be) frontmost, has no window, or the chat has a saved draft or text in its open box.
func TestLiveSendOwnChat(t *testing.T) {
	if os.Getenv("WAMCP_LIVE") != "1" || os.Getenv("WAMCP_LIVE_SEND") != "1" {
		t.Skip("set WAMCP_LIVE=1 and WAMCP_LIVE_SEND=1 to send a real message to the live-test chat")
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

	text := fmt.Sprintf("whatsapp-mcp live send test %s", time.Now().Format(time.RFC3339))
	baseline, err := s.LatestMessageID(ctx, liveChatID)
	require.NoError(t, err)
	env := DefaultEnv()
	// A fresh Env counts WhatsApp as in front now, and sends nothing until
	// the frontmost app has been watched without a break for saveSettle, as
	// the queue's watcher does.
	watchCtx, stopWatch := context.WithCancel(ctx)
	defer stopWatch()
	go func() {
		tick := time.NewTicker(frontWatchEvery)
		defer tick.Stop()
		for {
			select {
			case <-watchCtx.Done():
				return
			case <-tick.C:
				env.inFront()
			}
		}
	}()
	time.Sleep(env.SaveSettle + time.Second)
	start := time.Now()
	recorded := false
	err = New(s, env).Send(ctx, liveChatID, text, PressRecord{
		Record: func() error { recorded = true; return nil },
		Undo:   func() error { return nil },
	})
	elapsed := time.Since(start)
	after := ax.FrontmostBundleID()
	t.Logf("frontmost before=%q after=%q; Send took %v", front, after, elapsed)
	require.NoError(t, err)
	assert.True(t, recorded)
	assert.Equal(t, front, after, "sending changed the frontmost app")

	deadline := time.Now().Add(confirmTimeout)
	for {
		sent, err := s.OutgoingTexts(ctx, liveChatID, baseline)
		require.NoError(t, err)
		if len(sent) > 0 {
			require.Len(t, sent, 1, "exactly one message went out")
			assert.True(t, sameText(sent[0], text), "sent %q, want %q", sent[0], text)
			break
		}
		require.True(t, time.Now().Before(deadline), "no message appeared within %s: check the chat by hand", confirmTimeout)
		time.Sleep(time.Second)
	}
	box, err := app.ComposerValue()
	require.NoError(t, err)
	assert.Empty(t, box, "the box is empty after sending")
}
