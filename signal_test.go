package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/swade1987/whatsapp-mcp/pkg/store/storetest"
)

// These tests check which rule each command follows for a second Ctrl-C (see common.SignalContext):
// setup must finish the command in progress, and serve and backup must exit at once. Each runs the
// real binary with stub programs first on PATH, and a temporary HOME and state directory.

// buildBinary builds whatsapp-mcp alone in a temporary directory, passing args to go build.
func buildBinary(t *testing.T, args ...string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "whatsapp-mcp")
	args = append(append([]string{"build"}, args...), "-o", bin, ".")
	out, err := exec.CommandContext(context.Background(), "go", args...).CombinedOutput()
	require.NoError(t, err, string(out))
	return bin
}

// stubs writes each script into a new directory and returns a PATH that puts it first.
func stubs(t *testing.T, scripts map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range scripts {
		//nolint:gosec // the stub must be executable
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o700))
	}
	return dir + string(os.PathListSeparator) + os.Getenv("PATH")
}

// waitFor waits until the file at path contains want.
func waitFor(t *testing.T, path, want string) {
	t.Helper()
	require.Eventually(t, func() bool {
		b, err := os.ReadFile(path)
		return err == nil && strings.Contains(string(b), want)
	}, 20*time.Second, 20*time.Millisecond, "%s never contained %q", path, want)
}

// exitWithin waits up to d for cmd to exit and returns its exit status, failing if it is still
// running then. done must be closed when cmd.Wait returns.
func exitWithin(t *testing.T, cmd *exec.Cmd, done <-chan struct{}, d time.Duration) int {
	t.Helper()
	select {
	case <-done:
		return cmd.ProcessState.ExitCode()
	case <-time.After(d):
		_ = cmd.Process.Kill()
		<-done
		t.Fatalf("%s did not exit within %s of the signal", cmd.Args[1], d)
		return 0
	}
}

func start(t *testing.T, cmd *exec.Cmd) <-chan struct{} {
	t.Helper()
	require.NoError(t, cmd.Start())
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	t.Cleanup(func() { _ = cmd.Process.Kill(); <-done })
	return done
}

// A second Ctrl-C during `claude mcp add-json` must not stop setup until the add has finished, or the
// user's Claude Code entry is lost: it was removed a moment before. Setup registers clients only once
// it has installed the server job, so the binary is built with launchctl replaced by a stub that only
// logs its arguments, and a stand-in launcher beside it: the real launchctl is never run.
func TestSetupFinishesTheCommandOnASecondInterrupt(t *testing.T) {
	stubDir := t.TempDir()
	launchctl := filepath.Join(stubDir, "launchctl")
	launchctlLog := filepath.Join(t.TempDir(), "launchctl.log")
	//nolint:gosec // the stub must be executable
	require.NoError(t, os.WriteFile(launchctl, []byte("#!/bin/sh\necho \"$*\" >> '"+launchctlLog+"'\n"), 0o700))
	// -trimpath keeps the -ldflags out of the binary's build info, where the stub's path would appear
	// even if -X matched no variable. Without it the check below could not fail.
	bin := buildBinary(t, "-trimpath", "-ldflags=-X github.com/swade1987/whatsapp-mcp/pkg/commands/setup.launchctlPath="+launchctl)
	// -X ignores a name that matches nothing, so check the stub's path made it in before running setup.
	require.Contains(t, readString(t, bin), launchctl, "launchctl was not replaced; refusing to run setup")
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(bin), "whatsapp-mcp-backup"), []byte("stand-in launcher"), 0o600))
	log := filepath.Join(t.TempDir(), "claude.log")
	path := stubs(t, map[string]string{"claude": `
case "$1 $2" in
"mcp get") printf 'whatsapp:\n  Scope: User config (available in all your projects)\n  Command: /old/whatsapp-mcp\n  Args: serve\n' ;;
"mcp remove") echo removed >> "$STUB_LOG" ;;
"mcp add-json") echo adding >> "$STUB_LOG"; sleep 2; echo added >> "$STUB_LOG" ;;
esac`})
	// Let the stub finish before its temp dir is removed.
	t.Cleanup(func() { waitFor(t, log, "added") })

	cmd := exec.CommandContext(context.Background(), bin, "setup",
		"--client", "claude-code", "--skip-model", "--skip-backup")
	cmd.Env = append(os.Environ(), "HOME="+t.TempDir(), "PATH="+path, "STUB_LOG="+log)
	done := start(t, cmd)

	waitFor(t, log, "adding")
	require.NoError(t, cmd.Process.Signal(syscall.SIGINT))
	time.Sleep(200 * time.Millisecond)
	require.NoError(t, cmd.Process.Signal(syscall.SIGINT))
	require.Equal(t, 130, exitWithin(t, cmd, done, 10*time.Second))

	b, err := os.ReadFile(log)
	require.NoError(t, err)
	require.Equal(t, "removed\nadding\nadded\n", string(b), "setup exited before the entry was added back")
	require.Contains(t, readString(t, launchctlLog), "kickstart -k", "the stub, not the real launchctl, installed the server job")
}

func readString(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(b)
}

// slowTranscriber returns stub ffmpeg and whisper-cli on PATH. The stub ffmpeg starts a child and
// waits for it for 30 seconds, as a long transcription would. It writes its own PID and its child's
// to the returned file; both are killed when the test ends.
func slowTranscriber(t *testing.T) (path, pidFile string) {
	t.Helper()
	pidFile = filepath.Join(t.TempDir(), "ffmpeg.pid")
	path = stubs(t, map[string]string{
		"ffmpeg":      `sleep 30 & echo "$$ $!" > "$STUB_PID"; wait`,
		"whisper-cli": `exit 1`,
	})
	t.Cleanup(func() {
		for _, pid := range stubPIDs(t, pidFile) {
			_ = syscall.Kill(pid, syscall.SIGKILL) // only the processes this test started
		}
	})
	return path, pidFile
}

// stubPIDs returns the PIDs the stub ffmpeg wrote, or none if it has not run.
func stubPIDs(t *testing.T, pidFile string) []int {
	t.Helper()
	b, err := os.ReadFile(pidFile)
	if err != nil {
		return nil
	}
	var pids []int
	for _, f := range strings.Fields(string(b)) {
		pid, err := strconv.Atoi(f)
		require.NoError(t, err)
		pids = append(pids, pid)
	}
	return pids
}

// stateDir returns a temporary state directory holding a stand-in Whisper model, so the transcriber
// runs the stubs. The real model is never read.
func stateDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "models"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "models", "ggml-large-v3-turbo.bin"), nil, 0o600))
	return dir
}

// startServe starts serve with env added to its environment, completes the MCP handshake and calls
// read_chat on the fixture chat that has a voice note, so serve transcribes it. It does not wait for
// the result.
func startServe(t *testing.T, bin, state string, env ...string) (cmd *exec.Cmd, done <-chan struct{}) {
	t.Helper()
	cmd = exec.CommandContext(context.Background(), bin, "serve", //nolint:gosec // the binary this test built
		"--container-dir", storetest.Build(t), "--state-dir", state)
	cmd.Env = append(append(os.Environ(), "HOME="+t.TempDir()), env...)
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	done = start(t, cmd)

	send := func(msg string) {
		_, err := io.WriteString(stdin, msg+"\n")
		require.NoError(t, err)
	}
	send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18",` +
		`"capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`)
	_, err = bufio.NewReader(stdout).ReadString('\n')
	require.NoError(t, err)
	send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	send(fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"read_chat","arguments":{"chat_id":%d}}}`,
		storetest.ChatDirect))
	return cmd, done
}

// A tool call in progress must not hold up shutdown: with real Whisper and a long voice note that
// can take minutes, and an MCP client escalates to SIGKILL long before. The first signal stops the
// call, the tool it started, and everything that tool started.
func TestServeStopsMidToolCall(t *testing.T) {
	bin := buildBinary(t)
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			path, pidFile := slowTranscriber(t)
			cmd, done := startServe(t, bin, stateDir(t), "PATH="+path, "STUB_PID="+pidFile)
			waitFor(t, pidFile, "\n") // transcribing

			require.NoError(t, cmd.Process.Signal(sig))
			require.Equal(t, 0, exitWithin(t, cmd, done, 5*time.Second))
			for _, pid := range stubPIDs(t, pidFile) {
				require.Eventually(t, func() bool { return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) },
					5*time.Second, 20*time.Millisecond, "stub process %d is still running", pid)
			}
		})
	}
}

// holdLock holds an exclusive SQLite lock on the database at path, creating it if needed, until the
// test ends. whatsapp-mcp opens its databases with a busy timeout and without its signal context, so
// it waits for the lock: a deliberate hang that lasts past the first signal.
func holdLock(t *testing.T, path string) {
	t.Helper()
	cmd := exec.CommandContext(context.Background(), "sqlite3", path)
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() { _ = stdin.Close(); _ = cmd.Wait() })
	_, err = io.WriteString(stdin, "BEGIN EXCLUSIVE;\nSELECT 'locked';\n")
	require.NoError(t, err)
	line, err := bufio.NewReader(stdout).ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "locked\n", line)
}

// interruptTwice sends SIGINT, checks the command is still running (held up by holdLock), then sends
// SIGINT again and returns the exit status. Call it once the command is waiting for the lock, which
// is after it has installed its signal handling.
func interruptTwice(t *testing.T, cmd *exec.Cmd, done <-chan struct{}) int {
	t.Helper()
	require.NoError(t, cmd.Process.Signal(syscall.SIGINT))
	select {
	case <-done:
		t.Fatalf("%s exited on the first signal, so this test cannot tell the rules apart", cmd.Args[1])
	case <-time.After(500 * time.Millisecond):
	}
	require.NoError(t, cmd.Process.Signal(syscall.SIGINT))
	return exitWithin(t, cmd, done, 2*time.Second)
}

func TestBackupExitsOnASecondInterrupt(t *testing.T) {
	bin := buildBinary(t)
	state := stateDir(t)
	holdLock(t, filepath.Join(state, "backup.sqlite"))
	cmd := exec.CommandContext(context.Background(), bin, "backup",
		"--container-dir", storetest.Build(t), "--state-dir", state, "--max-transcriptions", "0")
	cmd.Env = append(os.Environ(), "HOME="+t.TempDir())
	done := start(t, cmd)

	// backup creates its lock file after installing its signal handling and before opening the
	// backup database.
	require.Eventually(t, func() bool { _, err := os.Stat(filepath.Join(state, "backup.sqlite.lock")); return err == nil },
		20*time.Second, 20*time.Millisecond, "backup never created its lock file")
	require.Equal(t, 130, interruptTwice(t, cmd, done))
}

func TestServeExitsOnASecondInterrupt(t *testing.T) {
	bin := buildBinary(t)
	state := stateDir(t)
	holdLock(t, filepath.Join(state, "transcripts.sqlite"))
	cmd := exec.CommandContext(context.Background(), bin, "serve",
		"--container-dir", storetest.Build(t), "--state-dir", state)
	cmd.Env = append(os.Environ(), "HOME="+t.TempDir())
	done := start(t, cmd)

	// serve opens the transcript cache after installing its signal handling, and keeps it open
	// while it waits for the lock.
	require.Eventually(t, func() bool {
		out, err := exec.CommandContext(context.Background(), "lsof", "-p", strconv.Itoa(cmd.Process.Pid), "-Fn").Output() //nolint:gosec // a PID
		return err == nil && strings.Contains(string(out), "/transcripts.sqlite\n")
	}, 20*time.Second, 20*time.Millisecond, "serve never opened transcripts.sqlite")
	require.Equal(t, 130, interruptTwice(t, cmd, done))
}
