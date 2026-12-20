package serve

import (
	"context"
	"os"
	"os/exec"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

// TestLiveListChats starts the built binary against the real WhatsApp container and lists three
// chats. Read-only: it never calls send_message. Run with WAMCP_LIVE=1 WAMCP_BIN=<binary>.
func TestLiveListChats(t *testing.T) {
	if os.Getenv("WAMCP_LIVE") != "1" {
		t.Skip("set WAMCP_LIVE=1 and WAMCP_BIN to run against the real WhatsApp data")
	}
	ctx := context.Background()
	bin := os.Getenv("WAMCP_BIN")
	cmd := exec.CommandContext(ctx, bin, "serve", "--state-dir", t.TempDir()) //nolint:gosec // test-only path
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "live"}, nil).Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	require.NoError(t, err)
	defer func() { _ = cs.Close() }()

	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "list_chats", Arguments: map[string]any{"limit": 3}})
	require.NoError(t, err)
	require.False(t, res.IsError, text(res))
	t.Log(text(res))
}
