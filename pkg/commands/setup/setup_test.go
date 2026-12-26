package setup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v2"

	"github.com/swade1987/whatsapp-mcp/pkg/backup"
	"github.com/swade1987/whatsapp-mcp/pkg/common"
	pkgsetup "github.com/swade1987/whatsapp-mcp/pkg/setup"
	"github.com/swade1987/whatsapp-mcp/pkg/transcribe"
)

const (
	setupCommand = "setup"
	testBin      = "/opt/homebrew/bin/whatsapp-mcp"
	testClaude   = "/usr/local/bin/claude"
)

// fakeClaude stands in for the claude CLI, remembering what was added so a second run sees it.
type fakeClaude struct {
	calls     []string
	added     string // the Command of the registered stdio entry, "" if none
	addedJSON string // the JSON of the registered HTTP entry, "" if none
}

func (c *fakeClaude) run(_, name string, args ...string) (stdout, stderr []byte, err error) {
	line := strings.Join(append([]string{name}, args...), " ")
	c.calls = append(c.calls, line)
	switch {
	case line == testClaude+" mcp get whatsapp" && c.addedJSON != "":
		var cfg struct{ URL string }
		if err := json.Unmarshal([]byte(c.addedJSON), &cfg); err != nil {
			return nil, nil, err
		}
		return []byte("whatsapp:\n  Scope: User config (available in all your projects)\n  Type: http\n  URL: " +
			cfg.URL + "\n"), nil, nil
	case line == testClaude+" mcp get whatsapp":
		if c.added == "" {
			return nil, []byte(`No MCP server named "whatsapp".`), errors.New("exit status 1")
		}
		return []byte("whatsapp:\n  Scope: User config (available in all your projects)\n  Type: stdio\n  Command: " +
			c.added + "\n  Args: serve\n"), nil, nil
	case line == testClaude+" mcp remove -s user whatsapp":
		c.added, c.addedJSON = "", ""
	case strings.HasPrefix(line, testClaude+" mcp add -s user whatsapp -- "):
		c.added = strings.TrimSuffix(strings.TrimPrefix(line, testClaude+" mcp add -s user whatsapp -- "), " serve")
	case len(args) == 6 && strings.Join(args[:5], " ") == "mcp add-json --scope user whatsapp":
		c.addedJSON = args[5]
	}
	return nil, nil, nil
}

// fixture is a fake Mac: a home directory, an Applications directory, the claude CLI and launchctl.
type fixture struct {
	t        *testing.T
	env      Env
	opts     Options
	out      bytes.Buffer
	claude   fakeClaude
	launchd  [][]string
	gets     int
	apps     string
	launcher string
	// swVers is what sw_vers -productVersion prints; swVersErr, if set, is its failure instead.
	swVers    string
	swVersErr error
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	f := &fixture{t: t, apps: filepath.Join(dir, "Applications"), launcher: filepath.Join(dir, "libexec", "whatsapp-mcp-backup"),
		swVers: "26.4"}
	home := filepath.Join(dir, "home")
	require.NoError(t, os.MkdirAll(home, 0o700))
	require.NoError(t, os.MkdirAll(f.apps, 0o755))
	require.NoError(t, os.MkdirAll(filepath.Dir(f.launcher), 0o755))
	require.NoError(t, os.WriteFile(f.launcher, []byte("launcher"), 0o600))
	f.env = Env{
		Out:      &f.out,
		Euid:     501,
		Home:     home,
		Bin:      testBin,
		Launcher: f.launcher,
		AppDirs:  []string{f.apps},
		LookPath: func(name string) (string, error) {
			if name == "claude" {
				return testClaude, nil
			}
			return "", errors.New("not found")
		},
		Run: func(dir, name string, args ...string) ([]byte, []byte, error) {
			if name == swVers {
				require.Equal(t, []string{"-productVersion"}, args)
				return []byte(f.swVers + "\n"), nil, f.swVersErr
			}
			return f.claude.run(dir, name, args...)
		},
		Launchctl: func(args ...string) error {
			f.launchd = append(f.launchd, args)
			return nil
		},
		ModelURL: "https://example.invalid/model.bin",
		GetModel: func(_ context.Context, _ string, w io.Writer) error {
			f.gets++
			_, err := w.Write([]byte("model"))
			return err
		},
		CanReadWhatsApp: func() bool { return true },
		Trusted:         func() bool { return true },
	}
	f.opts = Options{StateDir: filepath.Join(home, "Library", "Application Support", "whatsapp-mcp")}
	return f
}

func (f *fixture) run() error {
	f.t.Helper()
	f.out.Reset()
	return Run(context.Background(), &f.env, &f.opts)
}

func (f *fixture) install(app string) {
	f.t.Helper()
	require.NoError(f.t, os.MkdirAll(filepath.Join(f.apps, app), 0o755))
}

func (f *fixture) desktopConfig() string {
	return filepath.Join(f.env.Home, "Library", "Application Support", "Claude", "claude_desktop_config.json")
}

// backupCalls is the launchctl calls for the backup job.
func (f *fixture) backupCalls() [][]string {
	var calls [][]string
	for _, c := range f.launchd {
		if strings.Contains(strings.Join(c, " "), pkgsetup.BackupAgentLabel) {
			calls = append(calls, c)
		}
	}
	return calls
}

func (f *fixture) launcherPath() string { return filepath.Join(f.opts.StateDir, "whatsapp-mcp-backup") }

// presentModel puts a correctly sized (sparse) model in place, as a finished download leaves it.
func (f *fixture) presentModel() {
	f.t.Helper()
	model := transcribe.ModelPath(f.opts.StateDir)
	require.NoError(f.t, os.MkdirAll(filepath.Dir(model), 0o700))
	file, err := os.Create(model)
	require.NoError(f.t, err)
	require.NoError(f.t, file.Truncate(pkgsetup.ModelSize))
	require.NoError(f.t, file.Close())
}

// snapshot records every path under root with its mode and contents (model contents excluded: it is sparse and large).
func snapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	require.NoError(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		require.NoError(t, err)
		info, err := d.Info()
		require.NoError(t, err)
		entry := info.Mode().String()
		if d.Type().IsRegular() && info.Size() < 1<<20 {
			b, err := os.ReadFile(path) //nolint:gosec // a test reading its own temporary directory
			require.NoError(t, err)
			entry += " " + string(b)
		}
		files[path] = entry
		return nil
	}))
	return files
}

func TestSetupCommandRegistered(t *testing.T) {
	var flags []string
	for _, c := range common.GetCommands() {
		if c.Name != "setup" {
			continue
		}
		for _, fl := range c.Flags {
			flags = append(flags, fl.Names()[0])
		}
	}
	require.Subset(t, flags, []string{"client", "skip-model", "skip-clients", "skip-backup",
		"no-backup-transcription", "backup-transcription"})
	require.NotContains(t, flags, "state-dir",
		"the client entries and the backup job use the default state directory, so setup must not offer another")
}

func TestRunRefusesRoot(t *testing.T) {
	f := newFixture(t)
	f.env.Euid = 0

	err := f.run()
	require.ErrorContains(t, err, "sudo")
	require.NoDirExists(t, f.opts.StateDir)
	require.Empty(t, f.claude.calls)
	require.Empty(t, f.launchd)
}

func TestRunRejectsUnknownClient(t *testing.T) {
	f := newFixture(t)
	f.opts.Clients = []string{ClaudeCode, "vscode"}

	err := f.run()
	require.ErrorContains(t, err, `"vscode"`)
	require.ErrorContains(t, err, "claude-code, claude-desktop, cursor")
	require.Empty(t, f.claude.calls)
	require.NoDirExists(t, f.opts.StateDir)
}

func TestRunFirstTime(t *testing.T) {
	f := newFixture(t)
	f.opts.Stdio = true // the steps for clients that run whatsapp-mcp themselves
	f.install("Claude.app")

	require.NoError(t, f.run())
	out := f.out.String()

	require.Equal(t, 1, f.gets)
	require.Contains(t, out, "about 1.6 GB")
	require.FileExists(t, transcribe.ModelPath(f.opts.StateDir))

	require.Equal(t, testBin, f.claude.added, "Claude Code runs the path the user runs")
	require.Contains(t, out, "Claude Code: added")
	require.Contains(t, out, "Claude Desktop: added")
	require.Contains(t, readFile(t, f.desktopConfig()), testBin)
	require.Contains(t, out, "Cursor: skipped, not found on this Mac")
	require.NoFileExists(t, filepath.Join(f.env.Home, ".cursor", "mcp.json"))

	require.Equal(t, "launcher", readFile(t, f.launcherPath()))
	require.Contains(t, out, "Installed the backup launcher at "+f.launcherPath())
}

func TestRunSecondRunChangesNothing(t *testing.T) {
	f := newFixture(t)
	f.opts.Stdio = true // the steps for clients that run whatsapp-mcp themselves
	f.install("Claude.app")
	f.install("Cursor.app")
	f.presentModel()
	require.NoError(t, f.run())
	before := snapshot(t, f.env.Home)
	calls := len(f.claude.calls)

	require.NoError(t, f.run())
	out := f.out.String()
	require.Equal(t, before, snapshot(t, f.env.Home))
	require.Equal(t, []string{testClaude + " mcp get whatsapp"}, f.claude.calls[calls:], "only a lookup, no add or remove")
	require.Zero(t, f.gets)
	require.Contains(t, out, "Already present")
	require.Contains(t, out, "Claude Code: unchanged")
	require.Contains(t, out, "Claude Desktop: unchanged")
	require.Contains(t, out, "Cursor: unchanged")
	require.Contains(t, out, "Kept the existing backup launcher")
	require.NotContains(t, out, "Quit", "nothing changed, so no client needs restarting")
	require.NotContains(t, out, "Give ", "no new grants are needed")
	require.Contains(t, out, "Full Disk Access and Accessibility", "setup cannot see the apps' grants, so it says what to check")
	require.Contains(t, out, "https://github.com/swade1987/whatsapp-mcp/blob/main/docs/troubleshooting.md")
}

func TestRunSkips(t *testing.T) {
	f := newFixture(t)
	f.install("Claude.app")
	f.opts.SkipModel, f.opts.SkipClients, f.opts.SkipBackup = true, true, true

	require.NoError(t, f.run())
	out := f.out.String()
	require.Zero(t, f.gets)
	require.Empty(t, f.claude.calls)
	require.Empty(t, f.backupCalls())
	require.NoFileExists(t, f.desktopConfig())
	require.Contains(t, out, "--skip-model")
	require.Contains(t, out, "--skip-clients")
	require.Contains(t, out, "--skip-backup")
}

func TestRunChosenClientsOnly(t *testing.T) {
	f := newFixture(t)
	f.opts.SkipModel, f.opts.SkipBackup = true, true
	f.opts.Clients = []string{Cursor}

	require.NoError(t, f.run())
	require.Empty(t, f.claude.calls, "Claude Code was not chosen")
	require.NoFileExists(t, f.desktopConfig())
	require.Contains(t, readFile(t, filepath.Join(f.env.Home, ".cursor", "mcp.json")), testBin,
		"a chosen client is set up even though it was not detected")
}

func TestRunClaudeCodeNotInstalled(t *testing.T) {
	f := newFixture(t)
	f.opts.SkipModel, f.opts.SkipBackup = true, true
	f.env.LookPath = func(string) (string, error) { return "", errors.New("not found") }

	require.NoError(t, f.run(), "an undetected client is skipped, not a failure")
	require.Contains(t, f.out.String(), "Claude Code: skipped, the claude command is not on your PATH")
	require.NotContains(t, f.out.String(), "--client claude-code", "forcing it would only fail")

	f.opts.Clients = []string{ClaudeCode}
	err := f.run()
	require.Error(t, err, "a client the user asked for that cannot be set up is a failure")
	require.Contains(t, f.out.String(), "Claude Code: failed: the claude command was not found")
	require.NotContains(t, f.out.String(), "Nothing.", "a failed step is not nothing to do")
}

func TestRunContinuesAfterAFailedStep(t *testing.T) {
	f := newFixture(t)
	f.opts.Stdio = true // the steps for clients that run whatsapp-mcp themselves
	f.env.GetModel = func(context.Context, string, io.Writer) error { return errors.New("connection reset") }

	err := f.run()
	require.ErrorContains(t, err, "1 step failed")
	out := f.out.String()
	require.Contains(t, out, "connection reset")
	require.Equal(t, testBin, f.claude.added, "clients are still registered")
	require.FileExists(t, f.launcherPath(), "the backup job is still installed")
}

func TestRunStopsWhenCanceled(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	f.env.GetModel = func(ctx context.Context, _ string, w io.Writer) error {
		_, _ = w.Write([]byte("part"))
		cancel()
		return ctx.Err()
	}

	err := Run(ctx, &f.env, &f.opts)
	require.ErrorIs(t, err, context.Canceled)
	require.Empty(t, f.claude.calls, "no later step runs after Ctrl-C")
	require.Empty(t, f.launchd)
	require.NoFileExists(t, transcribe.ModelPath(f.opts.StateDir)+".part")
}

func TestRunSaysWhereTheOriginalConfigIs(t *testing.T) {
	f := newFixture(t)
	f.opts.SkipModel, f.opts.SkipBackup = true, true
	f.opts.Clients = []string{ClaudeDesktop}
	require.NoError(t, os.MkdirAll(filepath.Dir(f.desktopConfig()), 0o700))
	require.NoError(t, os.WriteFile(f.desktopConfig(), []byte(`{"globalShortcut": "x"}`), 0o600))

	require.NoError(t, f.run())
	require.Contains(t, f.out.String(), "Your previous config is saved at "+f.desktopConfig()+".bak")
}

func TestRunNextStepsForNewClients(t *testing.T) {
	f := newFixture(t)
	f.opts.Stdio = true // the steps for clients that run whatsapp-mcp themselves
	f.opts.SkipModel, f.opts.SkipBackup = true, true
	f.install("Claude.app")

	require.NoError(t, f.run())
	out := f.out.String()
	require.Contains(t, out, "Give Claude Full Disk Access and Accessibility")
	require.Contains(t, out, "Quit Claude")
	require.Contains(t, out, "new Claude Code session")
	require.Less(t, strings.Index(out, "Give Claude"), strings.Index(out, "Quit Claude"), "grant first: a grant takes effect on restart")
	require.Contains(t, out, "https://github.com/swade1987/whatsapp-mcp/blob/main/docs/troubleshooting.md")
	require.NotContains(t, out, "terminal app", "this terminal already has both permissions")
}

func TestRunNextStepsForTerminalWithoutPermissions(t *testing.T) {
	f := newFixture(t)
	f.opts.Stdio = true // the steps for clients that run whatsapp-mcp themselves
	f.opts.SkipModel, f.opts.SkipBackup = true, true
	f.opts.Clients = []string{ClaudeCode}
	f.env.CanReadWhatsApp = func() bool { return false }

	require.NoError(t, f.run())
	out := f.out.String()
	require.Contains(t, out, "Give your terminal app Full Disk Access:")
	require.NotContains(t, out, "Give your terminal app Full Disk Access and Accessibility", "this terminal already has Accessibility")
	require.Contains(t, out, "quit and reopen the terminal")
}

func TestRunNextStepsForNewLauncher(t *testing.T) {
	f := newFixture(t)
	f.opts.Stdio = true // the steps for clients that run whatsapp-mcp themselves
	f.opts.SkipModel, f.opts.SkipClients = true, true

	require.NoError(t, f.run())
	out := f.out.String()
	require.Contains(t, out, "Give the backup launcher Full Disk Access")
	require.Contains(t, out, f.launcherPath())
	require.Contains(t, out, "Command-Shift-G")
}

func TestRunExplainsKeptLauncher(t *testing.T) {
	f := newFixture(t)
	f.opts.Stdio = true // the steps for clients that run whatsapp-mcp themselves
	f.opts.SkipModel, f.opts.SkipClients = true, true
	require.NoError(t, os.MkdirAll(f.opts.StateDir, 0o700))
	require.NoError(t, os.WriteFile(f.launcherPath(), []byte("granted"), 0o600))
	log := filepath.Join(f.opts.StateDir, "backup.log")
	require.NoError(t, os.WriteFile(log, []byte(`{"msg":"backup complete"}`+"\n"), 0o600))

	require.NoError(t, f.run())
	out := f.out.String()
	require.Contains(t, out, "Kept the existing backup launcher")
	require.NotContains(t, out, "delete", "the launcher works, so there is nothing to replace")

	require.NoError(t, os.WriteFile(log, []byte(`{"msg":"backup complete"}`+"\n"+
		"whatsapp-mcp-backup: target /Users/someone/go/bin/whatsapp-mcp not found. Put whatsapp-mcp back at that path, or ...\n"), 0o600))
	require.NoError(t, f.run())
	out = f.out.String()
	require.Equal(t, "granted", readFile(t, f.launcherPath()))
	require.Contains(t, out, "/Users/someone/go/bin/whatsapp-mcp")
	require.Contains(t, out, "delete "+f.launcherPath())
	require.NotContains(t, out, "make backup-agent")
	require.NotContains(t, out, "Give the backup launcher Full Disk Access", "the kept launcher keeps its grant")
}

func TestRunWithoutLauncherSource(t *testing.T) {
	f := newFixture(t)
	f.opts.Stdio = true // the steps for clients that run whatsapp-mcp themselves
	f.opts.SkipModel, f.opts.SkipClients = true, true
	f.env.Launcher = ""

	require.NoError(t, f.run())
	require.Contains(t, f.out.String(), "whatsapp-mcp-backup was not found")
	require.Empty(t, f.backupCalls())
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(b)
}

func TestRunStopsBetweenClientsWhenCanceled(t *testing.T) {
	f := newFixture(t)
	f.opts.Stdio = true // the steps for clients that run whatsapp-mcp themselves
	f.opts.SkipModel = true
	f.install("Cursor.app")
	f.claude.added = "/old/whatsapp-mcp" // a stale entry: setup removes it and adds it again
	ctx, cancel := context.WithCancel(context.Background())
	run := f.env.Run
	f.env.Run = func(dir, name string, args ...string) ([]byte, []byte, error) {
		if len(args) > 1 && args[1] == "remove" {
			cancel() // Ctrl-C between the remove and the add
		}
		return run(dir, name, args...)
	}

	err := Run(ctx, &f.env, &f.opts)
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, testBin, f.claude.added, "the remove-then-add in progress completes, so Claude Code keeps an entry")
	require.Contains(t, f.out.String(), "Stopped.")
	require.NoFileExists(t, filepath.Join(f.env.Home, ".cursor", "mcp.json"), "no later client is touched")
	require.Empty(t, f.backupCalls(), "the backup step does not run")
}

func TestRunStopsBeforeBackupWhenCanceled(t *testing.T) {
	f := newFixture(t)
	f.opts.SkipModel = true
	ctx, cancel := context.WithCancel(context.Background())
	run := f.env.Run
	f.env.Run = func(dir, name string, args ...string) ([]byte, []byte, error) {
		cancel()
		return run(dir, name, args...)
	}

	require.ErrorIs(t, Run(ctx, &f.env, &f.opts), context.Canceled)
	require.Empty(t, f.backupCalls())
	require.NoFileExists(t, f.launcherPath())
}

func TestRunFailedClientDoesNotStopLaterOnes(t *testing.T) {
	f := newFixture(t)
	f.opts.SkipModel, f.opts.SkipBackup = true, true
	f.opts.Clients = []string{ClaudeDesktop, Cursor}
	require.NoError(t, os.MkdirAll(filepath.Dir(f.desktopConfig()), 0o700))
	require.NoError(t, os.WriteFile(f.desktopConfig(), []byte(`{"mcpServers": [}`), 0o600))

	require.ErrorContains(t, f.run(), "1 step failed")
	require.Contains(t, f.out.String(), "Claude Desktop: failed")
	require.Contains(t, readFile(t, filepath.Join(f.env.Home, ".cursor", "mcp.json")), testBin)
}

func TestRunNextStepsForTerminalWithoutAccessibility(t *testing.T) {
	f := newFixture(t)
	f.opts.Stdio = true // the steps for clients that run whatsapp-mcp themselves
	f.opts.SkipModel, f.opts.SkipBackup = true, true
	f.opts.Clients = []string{ClaudeCode}
	f.env.Trusted = func() bool { return false }

	require.NoError(t, f.run())
	out := f.out.String()
	require.Contains(t, out, "Give your terminal app Accessibility:")
	require.Contains(t, out, "Privacy & Security > Accessibility")
}

func TestRunFindsClaudeOutsidePath(t *testing.T) {
	for _, rel := range []string{".claude/local/claude", ".local/bin/claude"} {
		t.Run(rel, func(t *testing.T) {
			f := newFixture(t)
			f.opts.SkipModel, f.opts.SkipBackup = true, true
			f.env.LookPath = func(string) (string, error) { return "", errors.New("not found") }
			claude := filepath.Join(f.env.Home, rel)
			require.NoError(t, os.MkdirAll(filepath.Dir(claude), 0o700))
			require.NoError(t, os.WriteFile(claude, nil, 0o700)) //nolint:gosec // a stand-in executable
			var ran []string
			f.env.Run = func(_, name string, args ...string) ([]byte, []byte, error) {
				ran = append(ran, name)
				return nil, []byte(`No MCP server named "whatsapp".`), errors.New("exit status 1")
			}

			_ = f.run()
			require.NotContains(t, f.out.String(), "not on your PATH")
			require.Contains(t, ran, claude)
		})
	}
}

func TestRunStillListsNextStepsWhenCanceled(t *testing.T) {
	f := newFixture(t)
	f.opts.Stdio = true // the steps for clients that run whatsapp-mcp themselves
	f.opts.SkipModel = true
	f.install("Claude.app")
	f.install("Cursor.app")
	ctx, cancel := context.WithCancel(context.Background())
	run := f.env.Run
	f.env.Run = func(dir, name string, args ...string) ([]byte, []byte, error) {
		if len(args) > 1 && args[1] == "add" {
			cancel() // Ctrl-C while Claude Code is being added; Claude Desktop and Cursor are not reached
		}
		return run(dir, name, args...)
	}

	require.ErrorIs(t, Run(ctx, &f.env, &f.opts), context.Canceled)
	out := f.out.String()
	require.Contains(t, out, "Claude Code: added")
	require.Contains(t, out, "new Claude Code session", "a rerun reports unchanged, so this is the only chance to say it")
	require.NotContains(t, out, "Quit Claude", "Claude Desktop was not reached")
	require.NotContains(t, out, "Cursor")
	require.Less(t, strings.Index(out, "new Claude Code session"), strings.LastIndex(out, "Stopped."), "the steps come before Stopped.")
}

func TestRunStopsAfterTheBackupStepWhenCanceled(t *testing.T) {
	f := newFixture(t)
	f.opts.SkipModel, f.opts.SkipClients = true, true
	ctx, cancel := context.WithCancel(context.Background())
	launchctl := f.env.Launchctl
	f.env.Launchctl = func(args ...string) error {
		if strings.Contains(strings.Join(args, " "), "backup") {
			cancel() // Ctrl-C while the backup job is being loaded
		}
		return launchctl(args...)
	}

	require.ErrorIs(t, Run(ctx, &f.env, &f.opts), context.Canceled, "exits 130 like the other steps")
	out := f.out.String()
	require.FileExists(t, f.launcherPath(), "the step in progress completes")
	require.Contains(t, out, "Give the backup launcher Full Disk Access", "and its next step is still listed")
	require.Contains(t, out, "Stopped.")
}

func TestRunChecksForCtrlCBeforeTheBackupStep(t *testing.T) {
	f := newFixture(t)
	f.opts.SkipModel = true
	f.opts.Clients = []string{ClaudeCode} // the last client setup touches, so no later client check catches the cancel
	ctx, cancel := context.WithCancel(context.Background())
	run := f.env.Run
	f.env.Run = func(dir, name string, args ...string) ([]byte, []byte, error) {
		cancel()
		return run(dir, name, args...)
	}

	require.ErrorIs(t, Run(ctx, &f.env, &f.opts), context.Canceled)
	require.Empty(t, f.backupCalls(), "the backup step does not start")
	require.NoFileExists(t, f.launcherPath())
}

func TestRunSaysItCannotSeeAppGrants(t *testing.T) {
	f := newFixture(t)
	f.opts.Stdio = true // the steps for clients that run whatsapp-mcp themselves
	f.opts.SkipModel, f.opts.SkipBackup = true, true
	f.install("Claude.app")

	require.NoError(t, f.run())
	require.Contains(t, f.out.String(), "Setup cannot see what macOS has granted Claude or Cursor.")
	require.NoError(t, f.run())
	require.Contains(t, f.out.String(), "Setup cannot see what macOS has granted Claude or Cursor.", "also when nothing changed")
}

func TestRunTurnsBackupTranscriptionOffAndOn(t *testing.T) {
	f := newFixture(t)
	f.opts.SkipModel, f.opts.SkipClients, f.opts.SkipBackup = true, true, true
	file := filepath.Join(f.opts.StateDir, backup.NoTranscriptionFile)

	require.NoError(t, f.run())
	require.NoFileExists(t, file, "by default setup leaves transcription alone")
	require.Contains(t, f.out.String(), "--no-backup-transcription", "setup says how to turn it off")

	f.opts.BackupTranscription = TranscriptionOff
	require.NoError(t, f.run())
	require.FileExists(t, file)
	require.Contains(t, f.out.String(), "Turned voice note transcription off for backups: created "+file)
	require.NoError(t, f.run())
	require.Contains(t, f.out.String(), "already off")

	f.opts.BackupTranscription = TranscriptionUnchanged
	require.NoError(t, f.run())
	require.FileExists(t, file, "a run without either flag keeps the choice")
	require.Contains(t, f.out.String(), "--backup-transcription", "setup says how to turn it back on")

	f.opts.BackupTranscription = TranscriptionOn
	require.NoError(t, f.run())
	require.NoFileExists(t, file)
	require.Contains(t, f.out.String(), "Turned voice note transcription back on for backups: removed "+file)
	require.NoError(t, f.run())
	require.Contains(t, f.out.String(), "already on: "+file+" does not exist")
}

func TestRunReportsAFailedTranscriptionChange(t *testing.T) {
	f := newFixture(t)
	f.opts.Stdio = true // the steps for clients that run whatsapp-mcp themselves
	f.opts.SkipModel, f.opts.SkipClients, f.opts.SkipBackup = true, true, true
	f.opts.BackupTranscription = TranscriptionOff
	require.NoError(t, os.MkdirAll(filepath.Dir(f.opts.StateDir), 0o700))
	require.NoError(t, os.WriteFile(f.opts.StateDir, nil, 0o600), "a file where the state directory should be")

	require.ErrorContains(t, f.run(), "1 step failed")
	require.Contains(t, f.out.String(), "Backup transcription: failed")
}

func TestRunReportsAFailedTranscriptionWriteOrRemove(t *testing.T) {
	f := newFixture(t)
	f.opts.Stdio = true // the steps for clients that run whatsapp-mcp themselves
	f.opts.SkipModel, f.opts.SkipClients, f.opts.SkipBackup = true, true, true
	require.NoError(t, os.MkdirAll(f.opts.StateDir, 0o700))
	file := filepath.Join(f.opts.StateDir, backup.NoTranscriptionFile)
	readOnly := func() {
		require.NoError(t, os.Chmod(f.opts.StateDir, 0o500))
		t.Cleanup(func() { _ = os.Chmod(f.opts.StateDir, 0o700) })
	}

	readOnly()
	f.opts.BackupTranscription = TranscriptionOff
	require.ErrorContains(t, f.run(), "1 step failed", "the file cannot be written in a read-only directory")
	require.Contains(t, f.out.String(), "Backup transcription: failed")
	require.NoFileExists(t, file)

	require.NoError(t, os.Chmod(f.opts.StateDir, 0o700))
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	readOnly()
	f.opts.BackupTranscription = TranscriptionOn
	require.ErrorContains(t, f.run(), "1 step failed", "the file cannot be removed from a read-only directory")
	require.Contains(t, f.out.String(), "Backup transcription: failed")
	require.FileExists(t, file)
}

func TestTranscriptionChoice(t *testing.T) {
	for _, tc := range []struct {
		on, off bool
		want    Transcription
	}{
		{false, false, TranscriptionUnchanged},
		{false, true, TranscriptionOff},
		{true, false, TranscriptionOn},
	} {
		got, err := transcriptionChoice(tc.on, tc.off)
		require.NoError(t, err)
		require.Equal(t, tc.want, got)
	}
	_, err := transcriptionChoice(true, true)
	require.ErrorContains(t, err, "not both")
}

// runSetupCommand runs the registered setup command through a cli app, as main does, with HOME at
// home and every other step skipped. It passes --stdio, whose only launchctl call (unloading the
// server job) goes to a stand-in, so the real login session is never touched.
func runSetupCommand(t *testing.T, home string, flags ...string) {
	t.Helper()
	t.Setenv("HOME", home)
	app := cli.NewApp()
	for _, c := range common.GetCommands() {
		if c.Name == setupCommand {
			app.Commands = []*cli.Command{c}
		}
	}
	var out bytes.Buffer
	app.Writer, app.ErrWriter = &out, &out
	app.ExitErrHandler = func(*cli.Context, error) {} // return the error rather than exit the test binary
	own := launchctlPath
	t.Cleanup(func() { launchctlPath = own })
	launchctlPath = "/usr/bin/true" // --stdio unloads the server job; never in the real login session
	args := append([]string{"whatsapp-mcp", setupCommand, "--skip-model", "--skip-clients", "--skip-backup", "--stdio"}, flags...)
	require.NoError(t, app.Run(args), out.String())
}

func TestSetupCommandTurnsBackupTranscriptionOffAndOn(t *testing.T) {
	home := t.TempDir()
	file := backup.NoTranscriptionPath(filepath.Join(home, "Library", "Application Support", "whatsapp-mcp"))

	runSetupCommand(t, home, "--no-backup-transcription")
	require.FileExists(t, file)
	runSetupCommand(t, home)
	require.FileExists(t, file, "neither flag leaves it alone")
	runSetupCommand(t, home, "--backup-transcription")
	require.NoFileExists(t, file)
}

func TestPhotosChoice(t *testing.T) {
	home := t.TempDir()
	abs, err := filepath.Abs("rel")
	require.NoError(t, err)
	protected := []string{"/data/wa", "/state/app"}
	for _, tc := range []struct {
		name     string
		on, off  bool
		dir      string
		want     Photos
		wantPath string
	}{
		{"neither", false, false, "", PhotosUnchanged, ""},
		{"off", false, true, "", PhotosOff, ""},
		{"on with the default folder", true, false, "", PhotosOn, filepath.Join(home, "Pictures", "WhatsApp")},
		{"on with a home folder", true, false, "~/x", PhotosOn, filepath.Join(home, "x")},
		{"on with the home itself", true, false, "~", PhotosOn, home},
		{"on with a relative folder", true, false, "rel", PhotosOn, abs},
		{"on with an unclean folder", true, false, "/p/../q//", PhotosOn, "/q"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, path, err := photosChoice(tc.on, tc.off, tc.dir, home, protected)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
			require.Equal(t, tc.wantPath, path)
		})
	}
	for _, bad := range []string{"/data/wa", "/data/wa/Media", "/data/wa/../wa/x", "/state/app", "/state/app/photos"} {
		_, _, err = photosChoice(true, false, bad, home, protected)
		require.ErrorContains(t, err, "inside", bad)
	}
	for _, ok := range []string{"/data/wa2", "/data/w", "/data", "/state/application"} {
		_, path, err := photosChoice(true, false, ok, home, protected)
		require.NoError(t, err, ok)
		require.Equal(t, ok, path)
	}
	_, _, err = photosChoice(true, true, "", home, protected)
	require.ErrorContains(t, err, "not both")
	_, _, err = photosChoice(false, false, "/p", home, protected)
	require.ErrorContains(t, err, "--photos-dir")
	_, _, err = photosChoice(false, true, "/p", home, protected)
	require.ErrorContains(t, err, "--photos-dir")
}

func TestRunTurnsBackupPhotosOnAndOff(t *testing.T) {
	f := newFixture(t)
	f.opts.SkipModel, f.opts.SkipClients, f.opts.SkipBackup = true, true, true
	file := backup.PhotosPath(f.opts.StateDir)

	require.NoError(t, f.run())
	require.NoFileExists(t, file, "by default setup leaves photos alone")
	require.Contains(t, f.out.String(), "--backup-photos", "setup says how to turn it on")

	f.out.Reset()
	f.opts.BackupPhotos, f.opts.PhotosDir = PhotosOff, ""
	require.NoError(t, f.run())
	require.Contains(t, f.out.String(), "already off")

	f.out.Reset()
	p := filepath.Join(f.env.Home, "Pictures", "WhatsApp")
	q := filepath.Join(f.env.Home, "q")
	f.opts.BackupPhotos, f.opts.PhotosDir = PhotosOn, p
	require.NoError(t, f.run())
	got, err := backup.PhotosDir(f.opts.StateDir)
	require.NoError(t, err)
	require.Equal(t, p, got)
	require.Contains(t, f.out.String(), "Created the photos folder "+p+".")
	require.Contains(t, f.out.String(), "Photos are copied to "+p+" by every backup.")
	st, err := os.Stat(p)
	require.NoError(t, err, "setup creates the folder, because the backup creates it only when the folder it goes in exists")
	require.True(t, st.IsDir())
	require.Equal(t, os.FileMode(0o700), st.Mode().Perm())

	f.out.Reset()
	require.NoError(t, f.run())
	require.Contains(t, f.out.String(), "already")
	require.NotContains(t, f.out.String(), "Created")

	f.out.Reset()
	require.NoError(t, os.Remove(p))
	require.NoError(t, f.run())
	require.DirExists(t, p, "running setup again recreates a deleted folder")
	require.Contains(t, f.out.String(), "Created the photos folder")
	require.Contains(t, f.out.String(), "already")

	f.out.Reset()
	f.opts.PhotosDir = q
	require.NoError(t, f.run())
	got, err = backup.PhotosDir(f.opts.StateDir)
	require.NoError(t, err)
	require.Equal(t, q, got)
	require.DirExists(t, q)
	require.Contains(t, f.out.String(), p)
	require.Contains(t, f.out.String(), q)

	f.out.Reset()
	f.opts.BackupPhotos, f.opts.PhotosDir = PhotosUnchanged, ""
	require.NoError(t, f.run())
	require.FileExists(t, file, "a run without either flag keeps the choice")
	require.Contains(t, f.out.String(), q)
	require.Contains(t, f.out.String(), "--no-backup-photos")

	f.out.Reset()
	f.opts.BackupPhotos = PhotosOff
	require.NoError(t, f.run())
	require.NoFileExists(t, file)
	require.Contains(t, f.out.String(), "Stopped copying photos. Photos already copied to "+q+" are kept.")
	require.DirExists(t, q, "turning copying off deletes no folder")
}

func TestRunDoesNotTurnPhotosOnWhenTheFolderCannotBeCreated(t *testing.T) {
	f := newFixture(t)
	f.opts.SkipModel, f.opts.SkipClients, f.opts.SkipBackup = true, true, true
	// A folder under a regular file cannot be created, as a folder on a drive that is not connected cannot.
	blocker := filepath.Join(f.env.Home, "file")
	require.NoError(t, os.WriteFile(blocker, nil, 0o600))
	f.opts.BackupPhotos, f.opts.PhotosDir = PhotosOn, filepath.Join(blocker, "WhatsApp")

	require.ErrorContains(t, f.run(), "1 step failed")
	require.Contains(t, f.out.String(), "Backup photos: failed")
	require.Contains(t, f.out.String(), "create the photos folder")
	require.NoFileExists(t, backup.PhotosPath(f.opts.StateDir), "copying stays off")

	f.out.Reset()
	f.opts.PhotosDir = blocker
	require.ErrorContains(t, f.run(), "1 step failed", "a file is not a folder")
	require.Contains(t, f.out.String(), "not a folder")
	require.NoFileExists(t, backup.PhotosPath(f.opts.StateDir))
}

func TestRunPhotosWithAnInvalidSetting(t *testing.T) {
	f := newFixture(t)
	f.opts.SkipModel, f.opts.SkipClients, f.opts.SkipBackup = true, true, true
	require.NoError(t, os.MkdirAll(f.opts.StateDir, 0o700))
	file := backup.PhotosPath(f.opts.StateDir)
	require.NoError(t, os.WriteFile(file, []byte("relative\n"), 0o600))

	require.ErrorContains(t, f.run(), "1 step failed", "an unchanged run reports the broken file")
	require.Contains(t, f.out.String(), "Backup photos: failed")
	require.FileExists(t, file)

	f.out.Reset()
	f.opts.BackupPhotos = PhotosOff
	require.NoError(t, f.run(), "turning photos off clears a broken file")
	require.NoFileExists(t, file)
}

func TestRunReportsAFailedPhotosChange(t *testing.T) {
	f := newFixture(t)
	f.opts.Stdio = true // the steps for clients that run whatsapp-mcp themselves
	f.opts.SkipModel, f.opts.SkipClients, f.opts.SkipBackup = true, true, true
	f.opts.BackupPhotos, f.opts.PhotosDir = PhotosOn, filepath.Join(f.env.Home, "p")
	require.NoError(t, os.MkdirAll(filepath.Dir(f.opts.StateDir), 0o700))
	require.NoError(t, os.WriteFile(f.opts.StateDir, nil, 0o600), "a file where the state directory should be")

	require.ErrorContains(t, f.run(), "1 step failed")
	require.Contains(t, f.out.String(), "Backup photos: failed")
}

func TestSetupCommandTurnsBackupPhotosOnAndOff(t *testing.T) {
	home := t.TempDir()
	file := backup.PhotosPath(filepath.Join(home, "Library", "Application Support", "whatsapp-mcp"))

	runSetupCommand(t, home, "--backup-photos")
	got, err := backup.PhotosDir(filepath.Dir(file))
	require.NoError(t, err)
	require.Equal(t, filepath.Join(home, "Pictures", "WhatsApp"), got)
	require.DirExists(t, got)
	runSetupCommand(t, home)
	require.FileExists(t, file, "neither flag leaves it alone")
	runSetupCommand(t, home, "--backup-photos", "--photos-dir", "~/Elsewhere")
	got, err = backup.PhotosDir(filepath.Dir(file))
	require.NoError(t, err)
	require.Equal(t, filepath.Join(home, "Elsewhere"), got)
	runSetupCommand(t, home, "--no-backup-photos")
	require.NoFileExists(t, file)
}

func TestPhotosChoiceSeesThroughSymlinksAndCase(t *testing.T) {
	home := t.TempDir()
	tmp := t.TempDir()
	wa := filepath.Join(tmp, "wa")
	require.NoError(t, os.MkdirAll(filepath.Join(wa, "Media"), 0o700))
	link := filepath.Join(tmp, "link")
	require.NoError(t, os.Symlink(wa, link))
	parentLink := filepath.Join(tmp, "parent")
	require.NoError(t, os.Symlink(tmp, parentLink))

	for _, bad := range []string{
		link,                                     // a symlink to the protected folder
		filepath.Join(link, "photos"),            // a folder that does not exist yet, under that symlink
		filepath.Join(link, "new", "deeper"),     // several levels that do not exist yet
		filepath.Join(link, "Media"),             // an existing folder reached through the symlink
		filepath.Join(parentLink, "wa", "x"),     // a symlink to a folder above the protected one
		filepath.Join(tmp, "WA"),                 // a different letter case
		filepath.Join(tmp, "Wa", "media", "new"), // different case, below it
	} {
		_, _, err := photosChoice(true, false, bad, home, []string{wa})
		require.ErrorContains(t, err, "inside", bad)
	}
	// The protected folder itself given through a symlink, as a protected path may be.
	_, _, err := photosChoice(true, false, filepath.Join(wa, "x"), home, []string{link})
	require.ErrorContains(t, err, "inside")

	for _, ok := range []string{filepath.Join(tmp, "wa2"), filepath.Join(tmp, "w"), tmp} {
		_, path, err := photosChoice(true, false, ok, home, []string{wa})
		require.NoError(t, err, ok)
		require.Equal(t, ok, path, "the folder is stored as given, not resolved")
	}
}

func TestRunRefusesADanglingSymlinkAsThePhotosFolder(t *testing.T) {
	f := newFixture(t)
	f.opts.SkipModel, f.opts.SkipClients, f.opts.SkipBackup = true, true, true
	link := filepath.Join(f.env.Home, "photos")
	require.NoError(t, os.Symlink(filepath.Join(f.env.Home, "absent", "x"), link))
	f.opts.BackupPhotos, f.opts.PhotosDir = PhotosOn, link

	require.ErrorContains(t, f.run(), "1 step failed")
	require.Contains(t, f.out.String(), "is a symlink to something that does not exist")
	require.NotContains(t, f.out.String(), "connect the drive")
	require.NoFileExists(t, backup.PhotosPath(f.opts.StateDir))
}

func TestRunSaysWhenTheChosenPhotosFolderIsMissing(t *testing.T) {
	f := newFixture(t)
	f.opts.SkipModel, f.opts.SkipClients, f.opts.SkipBackup = true, true, true
	dir := filepath.Join(f.env.Home, "My Drive", "WhatsApp")
	require.NoError(t, os.MkdirAll(f.opts.StateDir, 0o700))
	require.NoError(t, backup.SetPhotosDir(f.opts.StateDir, dir))

	require.NoError(t, f.run(), "a missing folder is not a failed step")
	require.Contains(t, f.out.String(), dir+" does not exist")
	require.Contains(t, f.out.String(), "--backup-photos --photos-dir '"+dir+"'", "the path is quoted for pasting")
	require.NoDirExists(t, dir, "a run without either flag creates nothing")
}
