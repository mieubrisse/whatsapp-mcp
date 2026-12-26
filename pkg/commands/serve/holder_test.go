package serve

import (
	"fmt"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/swade1987/whatsapp-mcp/pkg/localhttp"
	pkgsetup "github.com/swade1987/whatsapp-mcp/pkg/setup"
)

// TestHolderFor: launchd runs `http install`'s job as this binary itself, and setup's job as the
// launcher, whose child this process then is.
func TestHolderFor(t *testing.T) {
	exe, err := os.Executable()
	require.NoError(t, err)
	require.Equal(t, &holder{path: exe, label: pkgsetup.ServeAgentLabel}, holderFor("/state", launchdPID))
	require.Equal(t, &holder{path: "/state/whatsapp-mcp-server", label: localhttp.ServerLabel}, holderFor("/state", 4321))
}

// TestPermissionHint: the reason a message waits names who holds the permission and what this macOS
// calls it, and never tells the assistant to send the message again.
func TestPermissionHint(t *testing.T) {
	const sapo = "System & App Protection Override"
	h := &holder{path: "/Users/someone/app/whatsapp-mcp", label: "com.example.job"}
	got := permissionHint(sapo, h)
	require.Contains(t, got, "grant "+sapo+" to "+h.path)
	require.Contains(t, got, fmt.Sprintf("`launchctl kickstart -k gui/%d/com.example.job`", os.Getuid()))
	require.NotContains(t, got, "Accessibility")
	require.Contains(t, permissionHint("Accessibility", nil), "the app that runs your MCP client")
	for _, hint := range []string{got, permissionHint(sapo, nil)} {
		require.Contains(t, hint, "the message waits")
		require.NotContains(t, hint, "try again")
	}
}
