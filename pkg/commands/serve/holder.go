package serve

import (
	"fmt"
	"os"

	"github.com/swade1987/whatsapp-mcp/pkg/localhttp"
	pkgsetup "github.com/swade1987/whatsapp-mcp/pkg/setup"
)

// holder is the program macOS checks permissions against when the server runs over HTTP, and the
// launchd job that runs it.
type holder struct{ path, label string }

// launchdPID is the parent process ID of a program launchd runs itself.
const launchdPID = 1

// holderFor says who holds the permissions of a server whose parent process is ppid. The job
// `whatsapp-mcp http install` makes runs this binary itself, so launchd is its parent and the binary
// holds them. The job `whatsapp-mcp setup` makes runs the launcher in state, which starts this binary
// as its child and holds them for it.
func holderFor(state string, ppid int) *holder {
	if ppid == launchdPID {
		return &holder{path: executablePath(), label: pkgsetup.ServeAgentLabel}
	}
	return &holder{path: LauncherPath(state), label: localhttp.ServerLabel}
}

// executablePath is the binary this process runs.
func executablePath() string {
	exe, err := os.Executable()
	if err != nil {
		return "the whatsapp-mcp binary this server runs"
	}
	return exe
}

// permissionHint is the reason a message waits with when macOS does not let the server use the
// permission sending needs, which this macOS calls permission. h holds the permission over HTTP; over
// stdio, with h nil, the app running the client does. It never says to try again: the message is
// queued, and sending it a second time would send it twice.
func permissionHint(permission string, h *holder) string {
	if h == nil {
		return fmt.Sprintf("this server may not use %[1]s: grant %[1]s to the app that runs your MCP client "+
			"(System Settings > Privacy & Security > %[1]s) and restart it; the message waits until then", permission)
	}
	return fmt.Sprintf("this server may not use %[1]s: grant %[1]s to %[2]s "+
		"(System Settings > Privacy & Security > %[1]s); the message waits until then. If it still waits, restart the "+
		"server with `launchctl kickstart -k gui/%[3]d/%[4]s`", permission, h.path, os.Getuid(), h.label)
}
