// Package macos names the macOS privacy permissions whatsapp-mcp needs, as the macOS in use names
// them, so setup's steps and the server's errors point at the same pane.
package macos

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
)

const (
	// FullDiskAccess is the permission reading WhatsApp's data needs.
	FullDiskAccess = "Full Disk Access"
	// Accessibility is what macOS before 27.3 calls the permission drafting needs.
	Accessibility = "Accessibility"
	// SystemAppProtectionOverride is what macOS 27.3 and later call the permission drafting needs.
	SystemAppProtectionOverride = "System & App Protection Override"
)

// SwVers is the command that prints the macOS version.
const SwVers = "/usr/bin/sw_vers"

// DraftingPermission names the permission drafting needs for the macOS version sw_vers printed:
// System & App Protection Override from 27.3, Accessibility before. If the version is unknown (err
// is set, or it cannot be read), it names both.
func DraftingPermission(version string, err error) string {
	both := SystemAppProtectionOverride + " (called " + Accessibility + " before macOS 27.3)"
	if err != nil {
		return both
	}
	parts := strings.SplitN(strings.TrimSpace(version), ".", 3)
	major, errMajor := strconv.Atoi(parts[0])
	minor := 0
	var errMinor error
	if len(parts) > 1 {
		minor, errMinor = strconv.Atoi(parts[1])
	}
	switch {
	case errMajor != nil || errMinor != nil:
		return both
	case major > 27 || major == 27 && minor >= 3:
		return SystemAppProtectionOverride
	}
	return Accessibility
}

// CurrentDraftingPermission names the permission drafting needs on this Mac, asking sw_vers for the
// macOS version.
func CurrentDraftingPermission(ctx context.Context) string {
	out, err := exec.CommandContext(ctx, SwVers, "-productVersion").Output()
	return DraftingPermission(string(out), err)
}
