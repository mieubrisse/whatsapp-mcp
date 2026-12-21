// Command whatsapp-mcp-backup is the tiny, stable program launchd runs. macOS ties the Full Disk
// Access grant (and, for the server, the Accessibility grant) to the exact file, and an install or
// `brew upgrade` rebuilds whatsapp-mcp, so the grants live on this launcher, which is copied once and
// never replaced. It takes no input from flags or the environment: what it runs is chosen only by its
// own file name. setup installs two copies:
//
//   - whatsapp-mcp-backup, run hourly, runs `whatsapp-mcp backup`.
//   - whatsapp-mcp-server, kept running by launchd, runs `whatsapp-mcp serve --http 127.0.0.1:47613`.
//     It restarts nothing itself; the job's KeepAlive restarts it when it exits.
//
// Any other name runs the backup, as every launcher did before the server existed.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/swade1987/whatsapp-mcp/pkg/localhttp"
)

// target is the absolute path of whatsapp-mcp, set at build time with
// -ldflags "-X main.target=<path>". It is deliberately not configurable at run time.
var target string

// stopWait is how long the launcher waits for whatsapp-mcp to exit after passing on SIGTERM, before
// killing it. launchd SIGKILLs the job a few seconds after asking it to stop (measured on macOS: about
// 8 seconds after `launchctl kickstart -k`, about 5 after `launchctl bootout`), so this is shorter, and
// the launcher's own kill fires first.
const stopWait = 4 * time.Second

// backupName is the launcher's name, and the prefix of its messages, unless it is the server.
const backupName = "whatsapp-mcp-backup"

// identity returns the name the launcher goes by and the whatsapp-mcp arguments it runs, chosen by
// the base name of exe, the launcher's own path.
func identity(exe string) (name string, args []string) {
	if filepath.Base(exe) == localhttp.LauncherName {
		return localhttp.LauncherName, []string{"serve", "--http", localhttp.DefaultAddr}
	}
	return backupName, []string{"backup"}
}

// replaceAdvice says how to replace the launcher called name when it cannot run its target. A new
// launcher has none of the old one's grants, so the advice includes granting them again.
func replaceAdvice(name string) string {
	grants := "Full Disk Access"
	if name == localhttp.LauncherName {
		grants = "Full Disk Access, and System & App Protection Override (Accessibility before macOS 27.3)"
	}
	return "delete this launcher, run `whatsapp-mcp setup` again, and give the new launcher " + grants + "."
}

// run spawns target with args as a child and returns its exit code; name prefixes its messages. It
// spawns rather than exec's because the child must inherit this process's Full Disk Access
// responsibility; exec would replace this process and make whatsapp-mcp itself the responsible,
// ungranted, process.
//
// The child stays in the launcher's process group. Two things keep it from outliving the launcher:
// the launcher passes SIGTERM on and kills the child after stopWait, and if launchd SIGKILLs the
// launcher first, launchd kills the job's whole process group, the child included.
func run(name, target string, args []string, stdout, stderr io.Writer) int {
	if target == "" {
		_, _ = fmt.Fprintln(stderr, name+": target not set: this launcher was built without -X main.target, so "+
			replaceAdvice(name))
		return 1
	}
	if _, err := os.Stat(target); err != nil {
		_, _ = fmt.Fprintf(stderr, "%s: target %s not found. Put whatsapp-mcp back at that path, or %s\n",
			name, target, replaceAdvice(name))
		return 1
	}
	// Catch signals before starting the child, so none can kill the launcher and orphan it. SIGINT is
	// caught and dropped, not passed on: Ctrl-C in a terminal already reaches the child through the
	// shared process group, and a second copy would make the child exit at once instead of cleanly.
	// It is caught rather than ignored, because an ignored signal stays ignored in the child.
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM)
	defer signal.Stop(signals)
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	defer signal.Stop(interrupts)

	cmd := exec.CommandContext(context.Background(), target, args...)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := cmd.Start(); err != nil {
		_, _ = fmt.Fprintf(stderr, "%s: run %s: %v\n", name, target, err)
		return 1
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	// launchd stops the job by sending SIGTERM to this process only. Pass each one on, and kill the
	// child if it is still running stopWait after the first, so it never outlives the launcher
	// (holding the backup lock, or the server's port).
	var kill <-chan time.Time
	for {
		select {
		case sig := <-signals:
			_ = cmd.Process.Signal(sig)
			if kill == nil {
				kill = time.After(stopWait)
			}
		case <-interrupts:
		case <-kill:
			_ = cmd.Process.Kill()
		case err := <-done:
			return exitCode(name, err, target, stderr)
		}
	}
}

// exitCode turns the child's exit into the launcher's: the same status, or 128 plus the signal number
// if a signal ended it, as a shell reports it.
func exitCode(name string, err error, target string, stderr io.Writer) int {
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &exitErr):
		if ws, ok := exitErr.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal())
		}
		return exitErr.ExitCode()
	default:
		_, _ = fmt.Fprintf(stderr, "%s: run %s: %v\n", name, target, err)
		return 1
	}
}

func main() {
	exe, _ := os.Executable() // on failure, exe is "" and the launcher runs the backup, as before
	name, args := identity(exe)
	os.Exit(run(name, target, args, os.Stdout, os.Stderr))
}
