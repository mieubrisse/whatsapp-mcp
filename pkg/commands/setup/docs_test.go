package setup

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// docLauncher and docServer are how docs/installation.md writes the launcher paths setup prints.
const (
	docLauncher = "/Users/<you>/Library/Application Support/whatsapp-mcp/whatsapp-mcp-backup"
	docServer   = "/Users/<you>/Library/Application Support/whatsapp-mcp/whatsapp-mcp-server"
)

// readGuide returns docs/installation.md with code-span backticks removed: the guide sets paths and
// commands in code spans so they render as written, and setup prints them bare. Keep the guide's
// repository path (docs/installation.md) in the ReadFile call: .github/scripts/docs-only.sh finds it
// there, so a pull request that edits the guide still runs these tests.
func readGuide(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("../../../docs/installation.md")
	require.NoError(t, err)
	return strings.ReplaceAll(string(data), "`", "")
}

// numbered joins steps as setup numbers them in its "What to do next" list.
func numbered(steps []string) string {
	lines := make([]string, len(steps))
	for i, s := range steps {
		lines[i] = fmt.Sprintf("%d. %s", i+1, s)
	}
	return strings.Join(lines, "\n")
}

// TestInstallationGuideMatchesNextSteps keeps the guide's permission steps for the default setup in
// the same words and order as the "What to do next" list setup prints, so a reader can follow either
// one. The list comes from testdata/http-first-run-27.3.golden, which TestRunHTTPFirstTime checks
// against setup's real output, with the home directory written as /Users/<you>.
func TestInstallationGuideMatchesNextSteps(t *testing.T) {
	guide := readGuide(t)

	data, err := os.ReadFile("testdata/http-first-run-27.3.golden")
	require.NoError(t, err)
	_, list, ok := strings.Cut(string(data), "What to do next\n")
	require.True(t, ok, "the golden file has no What to do next list")
	var steps []string
	for _, line := range strings.Split(list, "\n") {
		line = strings.TrimSpace(line)
		if _, step, ok := strings.Cut(line, ". "); ok && line != "" && line[0] >= '1' && line[0] <= '9' {
			steps = append(steps, strings.ReplaceAll(step, "<home>", "/Users/<you>"))
		}
	}
	require.Len(t, steps, 5)
	require.Equal(t, serverGrant(docServer, sapo), steps[0], "the golden file's first step is the server grant")
	want := numbered(steps)
	require.True(t, strings.Contains(guide, want),
		"docs/installation.md must list these steps, as setup prints them on macOS 27.3:\n%s", want)

	before := serverGrant(docServer, accessibility)
	require.True(t, strings.Contains(guide, before),
		"docs/installation.md must quote the server step as setup prints it before macOS 27.3:\n%s", before)
}

// TestInstallationGuideMatchesStdioSteps does the same for the steps setup --stdio prints before
// macOS 27.3, which the guide's --stdio section quotes.
func TestInstallationGuideMatchesStdioSteps(t *testing.T) {
	guide := readGuide(t)

	desktop := clients[ClaudeDesktop]
	want := numbered([]string{grant(desktop.app, desktop.app, fullDiskAccess, accessibility), launcherGrant(docLauncher), desktop.restart})
	require.True(t, strings.Contains(guide, want),
		"docs/installation.md must list these steps, as setup --stdio prints them for Claude Desktop:\n%s", want)

	cursor := clients[Cursor]
	for _, s := range []string{
		grant(cursor.app, cursor.app, fullDiskAccess, accessibility), cursor.restart,
		terminalGrantText(fullDiskAccess, accessibility), clients[ClaudeCode].restart,
	} {
		require.True(t, strings.Contains(guide, s), "docs/installation.md must quote this step as setup prints it:\n%s", s)
	}
}

// TestRestartStepsSayClosingTheWindowIsNotEnough checks every app that must be quit says so.
func TestRestartStepsSayClosingTheWindowIsNotEnough(t *testing.T) {
	for _, id := range []string{ClaudeDesktop, Cursor} {
		require.Contains(t, clients[id].restart, "not just closing the window", id)
	}
}

// TestReadmeLeavesSetupStepsToTheGuide keeps README.md from restating the steps setup prints. The
// steps live in setup's output and docs/installation.md, which TestInstallationGuideMatchesNextSteps
// keeps in step; a copy in the README is not checked and drifts, as one did in 1.2.0 when it still
// said to restart the server after granting. The README names what the permissions are for and links
// to the guide. Keep the path README.md in the ReadFile call so .github/scripts/docs-only.sh finds it.
func TestReadmeLeavesSetupStepsToTheGuide(t *testing.T) {
	data, err := os.ReadFile("../../../README.md")
	require.NoError(t, err)
	readme := string(data)
	require.Contains(t, readme, "(docs/installation.md#grant-the-macos-permissions)", "the README links to the steps")
	for _, step := range []string{"launchctl", "kickstart", "Command-Shift-G", "click +", "restart it", "restart the server"} {
		require.NotContains(t, readme, step, "the README restates a setup step; link to docs/installation.md instead")
	}
}
