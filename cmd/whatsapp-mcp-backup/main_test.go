package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

const backupArg = "backup"

func script(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "target.sh")
	require.NoError(t, os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o700)) //nolint:gosec // the script must be executable
	return p
}

func TestRunPassesArgsAndExitCode(t *testing.T) {
	target := script(t, `echo "args:$*"; echo err >&2; exit 3`)
	var out, errOut bytes.Buffer
	code := run(backupName, target, []string{backupArg}, &out, &errOut)
	require.Equal(t, 3, code)
	require.Contains(t, out.String(), "args:backup")
	require.Contains(t, errOut.String(), "err")
}

func TestRunMissingTarget(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nope")
	var out, errOut bytes.Buffer
	code := run(backupName, missing, []string{backupArg}, &out, &errOut)
	require.Equal(t, 1, code)
	require.Contains(t, errOut.String(), missing)
	require.Contains(t, errOut.String(), "whatsapp-mcp setup", "the fix works for Homebrew and make install alike")
	require.NotContains(t, errOut.String(), "make backup-agent", "Homebrew users have no Makefile")
}

func TestRunUnsetTarget(t *testing.T) {
	var out, errOut bytes.Buffer
	require.Equal(t, 1, run(backupName, "", []string{backupArg}, &out, &errOut))
	require.Contains(t, errOut.String(), "target not set")
	require.NotContains(t, errOut.String(), "make backup-agent")
}

func TestIdentityChosenByFileName(t *testing.T) {
	for _, tc := range []struct {
		exe, name string
		args      []string
	}{
		{"/state/whatsapp-mcp-server", "whatsapp-mcp-server", []string{"serve", "--http", "127.0.0.1:47613"}},
		{"/state/whatsapp-mcp-backup", backupName, []string{backupArg}},
		{"/somewhere/renamed-launcher", backupName, []string{backupArg}}, // an unknown name runs the backup, as before
		{"", backupName, []string{backupArg}},
	} {
		name, args := identity(tc.exe)
		require.Equal(t, tc.name, name, tc.exe)
		require.Equal(t, tc.args, args, tc.exe)
	}
}

func TestRunNamesTheServerLauncher(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nope")
	var out, errOut bytes.Buffer
	require.Equal(t, 1, run("whatsapp-mcp-server", missing, []string{"serve"}, &out, &errOut))
	require.Contains(t, errOut.String(), "whatsapp-mcp-server: ")
	require.NotContains(t, errOut.String(), "whatsapp-mcp-backup")
}

// The real launcher reads its own file name: built once, the copy named whatsapp-mcp-server runs the
// HTTP server and the copy named whatsapp-mcp-backup runs the backup.
func TestBuiltLauncherRunsWhatItsNameSays(t *testing.T) {
	target := script(t, `echo "args:$*"`)
	dir := t.TempDir()
	for name, want := range map[string]string{
		"whatsapp-mcp-server": "args:serve --http 127.0.0.1:47613",
		"whatsapp-mcp-backup": "args:backup",
	} {
		launcher := filepath.Join(dir, name)
		out, err := exec.CommandContext(context.Background(), "go", "build", "-o", launcher,
			"-ldflags", "-X main.target="+target, ".").CombinedOutput()
		require.NoError(t, err, string(out))
		out, err = exec.CommandContext(context.Background(), launcher).CombinedOutput()
		require.NoError(t, err, string(out))
		require.Equal(t, want+"\n", string(out), name)
	}
}
