//go:build darwin

package ax

import (
	"context"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// lsappinfoTimeout bounds each lsappinfo run.
const lsappinfoTimeout = 2 * time.Second

// bundleIDLine matches the bundle id in `lsappinfo info -only bundleid` output. Older macOS prints
// it as `bundleID="..."`; macOS 26 prints `"CFBundleIdentifier"="..."` (measured on 26.6), which the
// older pattern alone did not match, so every draft refused as if WhatsApp might be frontmost.
var bundleIDLine = regexp.MustCompile(`(?:bundleID|"CFBundleIdentifier")="([^"]+)"`)

// FrontmostBundleID returns the bundle identifier of the active application,
// the one that receives keyboard input, or "" if it cannot be determined.
// Callers must treat "" as "possibly WhatsApp".
//
// It asks LaunchServices through `lsappinfo front` and `lsappinfo info`, in a
// fresh process each call, so the answer is never a stale cache (AppKit's
// view goes stale in a Go process, which runs no main run loop). The window
// server's stacking order is deliberately not used: it spans every display,
// and a background link can raise WhatsApp's window in it without making
// WhatsApp active.
func FrontmostBundleID() string {
	return activeBundleID(runLsappinfo)
}

// runLsappinfo runs lsappinfo with args and returns its standard output.
func runLsappinfo(args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), lsappinfoTimeout)
	defer cancel()
	return exec.CommandContext(ctx, "/usr/bin/lsappinfo", args...).Output()
}

// activeBundleID resolves the active app's bundle id with run, or "".
func activeBundleID(run func(args ...string) ([]byte, error)) string {
	out, err := run("front")
	if err != nil {
		return ""
	}
	asn := strings.TrimSpace(string(out))
	if !strings.HasPrefix(asn, "ASN:") || strings.ContainsAny(asn, " \t\n") {
		return ""
	}
	out, err = run("info", "-only", "bundleid", asn)
	if err != nil {
		return ""
	}
	m := bundleIDLine.FindSubmatch(out)
	if m == nil {
		return ""
	}
	return string(m[1])
}
