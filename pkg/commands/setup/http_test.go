package setup

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/swade1987/whatsapp-mcp/pkg/localhttp"
	pkgsetup "github.com/swade1987/whatsapp-mcp/pkg/setup"
)

// kickstart is the launchctl subcommand that restarts a job.
const kickstart = "kickstart"

// macOS27 is the first macOS that calls the drafting permission System & App Protection Override.
const macOS27 = "27.3"

// testAddJSON is the add-json argument setup gives claude for testBin.
const testAddJSON = `{"type":"http","url":"http://127.0.0.1:47613/mcp","headersHelper":"'` + testBin + `' headers"}`

func serverTarget() string { return fmt.Sprintf("gui/%d/%s", os.Getuid(), pkgsetup.ServerAgentLabel) }

func (f *fixture) serverLauncher() string { return localhttp.LauncherPath(f.opts.StateDir) }

func (f *fixture) cursorConfig() string { return filepath.Join(f.env.Home, ".cursor", "mcp.json") }

// launchctlRan reports whether launchctl was run with exactly args.
func (f *fixture) launchctlRan(args ...string) bool {
	return slices.ContainsFunc(f.launchd, func(call []string) bool { return slices.Equal(call, args) })
}

// golden compares out, with the home directory and user ID written as placeholders, to testdata/name.
// Set UPDATE_GOLDEN=1 to rewrite the file instead.
func golden(t *testing.T, f *fixture, name, out string) {
	t.Helper()
	out = strings.ReplaceAll(out, f.env.Home, "<home>")
	out = strings.ReplaceAll(out, fmt.Sprintf("gui/%d/", os.Getuid()), "gui/<uid>/")
	path := filepath.Join("testdata", name)
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		require.NoError(t, os.WriteFile(path, []byte(out), 0o600))
	}
	require.Equal(t, readFile(t, path), out)
}

// firstRunFixture is a Mac with all three clients, the model already downloaded, and a terminal without Accessibility.
func firstRunFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	f.install("Claude.app")
	f.install("Cursor.app")
	f.presentModel()
	f.env.Trusted = func() bool { return false }
	return f
}

// TestRunStdioMatchesEarlierReleases: --stdio prints what setup printed before HTTP became the
// default (the golden file was captured from that release), and unloads the server job.
func TestRunStdioMatchesEarlierReleases(t *testing.T) {
	f := firstRunFixture(t)
	f.opts.Stdio = true

	require.NoError(t, f.run())
	golden(t, f, "stdio-first-run.golden", f.out.String())
	require.True(t, f.launchctlRan("bootout", serverTarget()), "the server job is unloaded so two servers do not run: %v", f.launchd)
	require.False(t, slices.ContainsFunc(f.launchd, func(c []string) bool { return c[0] == kickstart }))
	require.NoFileExists(t, f.serverLauncher())
	require.NoFileExists(t, localhttp.TokenPath(f.opts.StateDir))
	require.Equal(t, testBin, f.claude.added)
	require.Contains(t, readFile(t, f.desktopConfig()), `"serve"`)
}

func TestRunHTTPFirstTime(t *testing.T) {
	f := firstRunFixture(t)
	f.swVers = macOS27

	require.NoError(t, f.run())
	out := f.out.String()
	golden(t, f, "http-first-run-27.3.golden", out)

	require.Contains(t, f.claude.calls, testClaude+" mcp add-json --scope user whatsapp "+testAddJSON)
	require.Equal(t, testAddJSON, f.claude.addedJSON)
	for _, config := range []string{f.desktopConfig(), f.cursorConfig()} {
		require.JSONEq(t, `{"mcpServers": {"whatsapp": {"command": "`+testBin+`", "args": ["connect"]}}}`, readFile(t, config))
	}

	tok, err := localhttp.ReadToken(f.opts.StateDir)
	require.NoError(t, err, "the token exists before any client needs it, so `headers` works before the server first starts")
	require.NotContains(t, out, tok, "the token is never printed")
	require.Equal(t, "launcher", readFile(t, f.serverLauncher()))
	require.True(t, f.launchctlRan(kickstart, "-k", serverTarget()))

	grant := "Give the server launcher Full Disk Access and System & App Protection Override"
	require.Contains(t, out, grant)
	require.Contains(t, out, f.serverLauncher())
	require.NotContains(t, out, "launchctl kickstart", "the server picks up new grants without a restart")
	require.NotContains(t, out, "Give Claude", "the client apps need no permission")
	require.NotContains(t, out, "Give Cursor")
	require.NotContains(t, out, "Give your terminal app", "Claude Code no longer runs whatsapp-mcp from the terminal")
	require.NotContains(t, out, "Accessibility", "macOS 27.3 calls it System & App Protection Override")
	require.NotContains(t, out, "no longer need", "nothing was set up for stdio before")
	require.True(t, strings.HasSuffix(strings.TrimSpace(out), checkItWorks), "the last line says how to check it worked")
}

// checkItWorks is the link the last line of an HTTP setup gives.
const checkItWorks = "https://github.com/swade1987/whatsapp-mcp/blob/main/docs/installation.md#check-that-it-works"

func TestRunHTTPPermissionNameByMacOSVersion(t *testing.T) {
	const sapo, ax = "System & App Protection Override", "Accessibility"
	for _, tc := range []struct {
		version   string
		err       error
		want      []string
		forbidden string
	}{
		{version: macOS27, want: []string{sapo}, forbidden: ax},
		{version: "27.3.1", want: []string{sapo}, forbidden: ax},
		{version: "28.0", want: []string{sapo}, forbidden: ax},
		{version: "26.4", want: []string{ax}, forbidden: sapo},
		{version: "27.2.9", want: []string{ax}, forbidden: sapo},
		{err: errors.New("exit status 1"), want: []string{sapo, ax}},
		{version: "garbled", want: []string{sapo, ax}},
	} {
		t.Run(fmt.Sprint(tc.version, tc.err), func(t *testing.T) {
			f := newFixture(t)
			f.opts.SkipModel, f.opts.SkipBackup = true, true
			f.opts.Clients = []string{ClaudeDesktop}
			f.swVers, f.swVersErr = tc.version, tc.err

			require.NoError(t, f.run())
			out := f.out.String()
			require.Contains(t, out, "Give the server launcher Full Disk Access and ")
			for _, w := range tc.want {
				require.Contains(t, out, w)
			}
			if tc.forbidden != "" {
				require.NotContains(t, out, tc.forbidden)
			}
		})
	}
}

// TestRunStdioNamesThePermissionByMacOSVersion: the client and terminal steps that --stdio prints name
// the drafting permission as this macOS does (issue #159).
func TestRunStdioNamesThePermissionByMacOSVersion(t *testing.T) {
	f := firstRunFixture(t)
	f.opts.Stdio = true
	f.swVers = macOS27

	require.NoError(t, f.run())
	out := f.out.String()
	require.Contains(t, out, "Give your terminal app System & App Protection Override:")
	require.Contains(t, out, "Give Claude Full Disk Access and System & App Protection Override")
	require.Contains(t, out, "check that it has Full Disk Access and System & App Protection Override")
	require.NotContains(t, out, "Accessibility")
}

// TestRunHTTPSwitchesStdioUsers is a user of an earlier release rerunning setup: each client's stdio
// entry is switched, and the permissions those apps were given for it are named as removable.
func TestRunHTTPSwitchesStdioUsers(t *testing.T) {
	f := firstRunFixture(t)
	f.opts.Stdio = true
	require.NoError(t, f.run())
	require.NoError(t, os.WriteFile(f.cursorConfig(),
		[]byte(`{"mcpServers": {"whatsapp": {"command": "`+testBin+`", "args": ["connect"]}}}`), 0o600))

	f.opts.Stdio = false
	f.launchd = nil
	require.NoError(t, f.run())
	out := f.out.String()
	golden(t, f, "http-switch-26.4.golden", out)

	require.Contains(t, out, "Claude Code: "+string(pkgsetup.Switched))
	require.Contains(t, out, "Claude Desktop: "+string(pkgsetup.Switched))
	require.Contains(t, out, "Cursor: unchanged", "its entry already ran connect")
	require.Equal(t, testAddJSON, f.claude.addedJSON)
	require.Empty(t, f.claude.added, "the stdio entry was removed")
	require.Contains(t, readFile(t, f.desktopConfig()), `"connect"`)

	stale := "Your terminal app and Claude no longer need Full Disk Access or Accessibility for whatsapp-mcp once the " +
		"server launcher has them"
	require.Contains(t, out, stale)
	require.Equal(t, 1, strings.Count(out, "no longer need"), "one line")
}

func TestRunHTTPSecondRunChangesNothing(t *testing.T) {
	f := firstRunFixture(t)
	require.NoError(t, f.run())
	before := snapshot(t, f.env.Home)
	calls := len(f.claude.calls)

	require.NoError(t, f.run())
	out := f.out.String()
	require.Equal(t, before, snapshot(t, f.env.Home))
	require.Equal(t, []string{testClaude + " mcp get whatsapp"}, f.claude.calls[calls:])
	require.Contains(t, out, "Claude Code: unchanged")
	require.Contains(t, out, "Claude Desktop: unchanged")
	require.Contains(t, out, "Cursor: unchanged")
	require.Contains(t, out, "Kept the existing server launcher")
	require.NotContains(t, out, "Give ", "the kept launchers keep their grants")
	require.NotContains(t, out, "Quit")
	require.True(t, f.launchctlRan(kickstart, "-k", serverTarget()), "a rerun restarts the server, as after brew upgrade")
}

func TestRunHTTPReplacesABadToken(t *testing.T) {
	f := newFixture(t)
	f.opts.SkipModel, f.opts.SkipBackup = true, true
	f.opts.Clients = []string{Cursor}
	require.NoError(t, os.MkdirAll(f.opts.StateDir, 0o700))
	path := localhttp.TokenPath(f.opts.StateDir)
	require.NoError(t, os.WriteFile(path, []byte("not a token"), 0o600))

	require.NoError(t, f.run())
	require.Contains(t, f.out.String(), "Replaced the token at "+path+", which does not hold a whatsapp-mcp token")
	_, err := localhttp.ReadToken(f.opts.StateDir)
	require.NoError(t, err)
}

func TestRunHTTPReportsATokenItCannotReplace(t *testing.T) {
	f := newFixture(t)
	f.opts.SkipModel, f.opts.SkipBackup = true, true
	f.opts.Clients = []string{Cursor}
	require.NoError(t, os.MkdirAll(localhttp.TokenPath(f.opts.StateDir), 0o700))

	require.ErrorContains(t, f.run(), "1 step failed")
	out := f.out.String()
	require.Contains(t, out, "Token: failed")
	require.Contains(t, out, "not a regular file")
	require.NoFileExists(t, f.cursorConfig(), "a client is not pointed at a server that cannot start")
	require.Contains(t, out, leftAsTheyWere)
}

// leftAsTheyWere is what setup says about the clients when the server could not be set up.
const leftAsTheyWere = "Left each client as it was, because the local server could not be set up"

// TestRunHTTPKickstartFailureStillListsGrants: InstallServerAgent copied the launcher but could not
// restart the server. The launcher still needs its permissions, and the error says how to restart.
func TestRunHTTPKickstartFailureStillListsGrants(t *testing.T) {
	f := newFixture(t)
	f.opts.SkipModel, f.opts.SkipBackup = true, true
	f.opts.Clients = []string{Cursor}
	f.env.Launchctl = func(args ...string) error {
		f.launchd = append(f.launchd, args)
		if args[0] == kickstart {
			return errors.New("launchctl kickstart: Operation not permitted")
		}
		return nil
	}

	require.ErrorContains(t, f.run(), "1 step failed")
	out := f.out.String()
	require.Contains(t, out, "Server: failed: the server job is installed but restarting it failed")
	require.Contains(t, out, "Give the server launcher Full Disk Access")
	require.Contains(t, out, "launchctl kickstart -k "+serverTarget())
	require.Contains(t, out, "Installed the server launcher at "+f.serverLauncher()+"; it has not been restarted (see below).")
	require.NotContains(t, out, "started the server", "it was not restarted")
	require.Contains(t, readFile(t, f.cursorConfig()), `"connect"`,
		"the job is installed, so the server is usable once restarted and clients are switched")
}

// TestRunHTTPKeptLauncherKickstartFailure: a rerun whose restart fails says the kept launcher was not restarted.
func TestRunHTTPKeptLauncherKickstartFailure(t *testing.T) {
	f := newFixture(t)
	f.opts.SkipModel, f.opts.SkipBackup = true, true
	f.opts.Clients = []string{Cursor}
	require.NoError(t, f.run())
	f.env.Launchctl = func(args ...string) error {
		if args[0] == kickstart {
			return errors.New("launchctl kickstart: Operation not permitted")
		}
		return nil
	}

	require.ErrorContains(t, f.run(), "1 step failed")
	out := f.out.String()
	require.Contains(t, out, "Kept the existing server launcher at "+f.serverLauncher()+
		", so the permissions it holds still apply; it has not been restarted (see below).")
	require.NotContains(t, out, "restarted the server")
}

func TestRunHTTPWithoutLauncherSource(t *testing.T) {
	f := newFixture(t)
	f.opts.SkipModel, f.opts.SkipBackup = true, true
	f.opts.Clients = []string{Cursor}
	f.env.Launcher = ""

	require.ErrorContains(t, f.run(), "1 step failed")
	out := f.out.String()
	require.Contains(t, out, "Server: failed")
	require.Contains(t, out, "--stdio")
	require.Empty(t, f.launchd)
	require.NoFileExists(t, f.cursorConfig(), "a client is not pointed at a server that cannot start")
}

// TestRunHTTPWithoutLauncherLeavesStdioUsersWorking is a user of an earlier release whose install has
// no launcher: setup cannot install the server, so their stdio entries must stay as they were.
func TestRunHTTPWithoutLauncherLeavesStdioUsersWorking(t *testing.T) {
	f := firstRunFixture(t)
	f.opts.Stdio = true
	require.NoError(t, f.run())
	desktop := readFile(t, f.desktopConfig())

	f.opts.Stdio = false
	f.env.Launcher = ""
	f.claude.calls = nil
	require.ErrorContains(t, f.run(), "1 step failed")
	out := f.out.String()
	require.Equal(t, desktop, readFile(t, f.desktopConfig()))
	require.Equal(t, testBin, f.claude.added, "Claude Code's stdio entry is kept")
	require.Empty(t, f.claude.calls, "claude is not run at all")
	require.Contains(t, out, leftAsTheyWere)
	require.Contains(t, out, "run setup with --stdio")
	require.NotContains(t, out, "no longer need", "the apps still run whatsapp-mcp themselves")
	require.NotContains(t, out, "Quit Claude", "nothing changed that needs a restart")
	require.NotContains(t, out, "has not been restarted")
	require.NotContains(t, out, checkItWorks)
}

// TestRunHTTPSkipClientsLeavesServerAlone: setup --skip-clients on a Mac without the server job, as a
// --stdio user runs it for the backup, does not install the server.
func TestRunHTTPSkipClientsLeavesServerAlone(t *testing.T) {
	f := newFixture(t)
	f.opts.SkipModel, f.opts.SkipBackup, f.opts.SkipClients = true, true, true

	require.NoError(t, f.run())
	out := f.out.String()
	require.Empty(t, f.launchd)
	require.NoFileExists(t, f.serverLauncher())
	require.NoFileExists(t, localhttp.TokenPath(f.opts.StateDir))
	require.Contains(t, out, "Local server\n  Not installed, and left alone because of --skip-clients")
	require.NotContains(t, out, "Give the server launcher")
	require.NotContains(t, out, checkItWorks)
}

// TestRunHTTPSkipClientsRestartsInstalledServer: with the server job installed, --skip-clients still
// restarts it, so a rerun after brew upgrade picks up the new whatsapp-mcp.
func TestRunHTTPSkipClientsRestartsInstalledServer(t *testing.T) {
	f := newFixture(t)
	f.opts.SkipModel, f.opts.SkipBackup = true, true
	f.opts.Clients = []string{Cursor}
	require.NoError(t, f.run())

	f.opts.SkipClients = true
	f.launchd = nil
	require.NoError(t, f.run())
	require.True(t, f.launchctlRan(kickstart, "-k", serverTarget()))
	require.Contains(t, f.out.String(), "Kept the existing server launcher")
}

// TestRunStdioSkipClientsLeavesServerRunning: --stdio --skip-clients changes no client, so a client
// still pointed at the server keeps it.
func TestRunStdioSkipClientsLeavesServerRunning(t *testing.T) {
	f := newFixture(t)
	f.opts.SkipModel, f.opts.SkipBackup = true, true
	f.opts.Clients = []string{Cursor}
	require.NoError(t, f.run()) // the server is installed, and Cursor connects to it
	f.opts.SkipClients, f.opts.Stdio = true, true
	f.launchd = nil

	require.NoError(t, f.run())
	require.False(t, f.launchctlRan("bootout", serverTarget()), "the server job is left alone: %v", f.launchd)
	require.Contains(t, f.out.String(), "Left the local server as it is, because --skip-clients")
}

// TestRunStdioServerUnloadFailureHasItsOwnHeading: a failure to remove the server job is reported
// under its own heading, not under MCP clients.
func TestRunStdioServerUnloadFailureHasItsOwnHeading(t *testing.T) {
	f := newFixture(t)
	f.opts.SkipModel, f.opts.SkipBackup, f.opts.Stdio = true, true, true
	f.opts.Clients = []string{Cursor}
	plist := filepath.Join(f.env.Home, "Library", "LaunchAgents", pkgsetup.ServerAgentLabel+".plist")
	require.NoError(t, os.MkdirAll(filepath.Join(plist, "x"), 0o700)) // a directory os.Remove cannot remove

	require.ErrorContains(t, f.run(), "1 step failed")
	out := f.out.String()
	require.Contains(t, out, "\nLocal server\n  Server job: failed: ")
	require.Less(t, strings.Index(out, "Server job: failed"), strings.Index(out, "MCP clients"))
}

func TestRunHTTPExistingClaudeCodeEntryIsReplaced(t *testing.T) {
	f := newFixture(t)
	f.opts.SkipModel, f.opts.SkipBackup = true, true
	f.opts.Clients = []string{ClaudeCode}
	f.claude.added = "/old/whatsapp-mcp"

	require.NoError(t, f.run())
	require.Equal(t, []string{
		testClaude + " mcp get whatsapp",
		testClaude + " mcp remove -s user whatsapp",
		testClaude + " mcp add-json --scope user whatsapp " + testAddJSON,
	}, f.claude.calls)
	var cfg map[string]string
	require.NoError(t, json.Unmarshal([]byte(f.claude.addedJSON), &cfg))
	require.Equal(t, map[string]string{"type": "http", "url": "http://127.0.0.1:47613/mcp",
		"headersHelper": "'" + testBin + "' headers"}, cfg)
	require.Contains(t, f.out.String(), "Your terminal app no longer needs")
}

// TestRunHTTPReplacesMovedClaudeCodeHelper is whatsapp-mcp moved, for example from make install to
// Homebrew: setup reads the old path from Claude Code's config file, never writes that file, and adds
// the entry again through the claude CLI.
func TestRunHTTPReplacesMovedClaudeCodeHelper(t *testing.T) {
	for name, configDir := range map[string]string{"in home": "", "in CLAUDE_CONFIG_DIR": t.TempDir()} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.opts.SkipModel, f.opts.SkipBackup = true, true
			f.opts.Clients = []string{ClaudeCode}
			f.env.ClaudeConfigDir = configDir
			old := `{"type":"http","url":"http://127.0.0.1:47613/mcp","headersHelper":"'/old/bin/whatsapp-mcp' headers"}`
			f.claude.addedJSON = old
			dir := configDir
			if dir == "" {
				dir = f.env.Home
			}
			config := filepath.Join(dir, ".claude.json")
			body := `{"mcpServers": {"whatsapp": ` + old + `}}`
			require.NoError(t, os.WriteFile(config, []byte(body), 0o600))

			require.NoError(t, f.run())
			require.Equal(t, []string{
				testClaude + " mcp get whatsapp",
				testClaude + " mcp remove -s user whatsapp",
				testClaude + " mcp add-json --scope user whatsapp " + testAddJSON,
			}, f.claude.calls)
			require.Contains(t, f.out.String(), "Claude Code: updated")
			require.Equal(t, body, readFile(t, config), "setup never writes Claude Code's config")
		})
	}
}
