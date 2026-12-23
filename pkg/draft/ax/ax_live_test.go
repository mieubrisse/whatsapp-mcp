//go:build darwin

package ax

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// leftToRightMark is U+200E, which WhatsApp puts in some labels.
const leftToRightMark = rune(0x200E)

// TestLiveReadsTitleAndComposer only reads: it never sets the message box or
// presses anything. It skips while WhatsApp is frontmost so it cannot
// interfere with the user using it.
func TestLiveReadsTitleAndComposer(t *testing.T) {
	if os.Getenv("WAMCP_LIVE") != "1" {
		t.Skip("set WAMCP_LIVE=1 to read the running WhatsApp app")
	}
	if front := FrontmostBundleID(); front == BundleID || front == "" {
		t.Skipf("WhatsApp may be frontmost (frontmost=%q); not touching it", front)
	}
	require.True(t, Trusted(), "grant this process Accessibility access")

	start := time.Now()
	app, err := OpenApp()
	require.NoError(t, err)
	defer app.Close()
	t.Logf("OpenApp: %v", time.Since(start))

	start = time.Now()
	require.True(t, app.HasWindow(), "WhatsApp has no window open")
	t.Logf("HasWindow: %v", time.Since(start))

	start = time.Now()
	title, err := app.ChatTitle()
	require.NoError(t, err)
	require.NotEmpty(t, title)
	t.Logf("ChatTitle: %v (%d bytes, contains U+200E: %v)", time.Since(start), len(title), strings.ContainsRune(title, leftToRightMark))

	start = time.Now()
	value, err := app.ComposerValue()
	require.NoError(t, err)
	t.Logf("ComposerValue: %v (%d bytes)", time.Since(start), len(value))

	start = time.Now()
	rows, err := app.VisibleChatRows()
	require.NoError(t, err)
	matches := 0
	for _, r := range rows {
		if r == title {
			matches++
		}
	}
	// The open chat may be scrolled out of the list, so a match is logged, not required.
	t.Logf("VisibleChatRows: %v (%d rows, %d equal the title)", time.Since(start), len(rows), matches)

	// Roles, identifiers and window flags only.
	start = time.Now()
	around := app.Surroundings()
	require.NoError(t, around.Err)
	require.NotEmpty(t, around.Near)
	t.Logf("Surroundings: %v %+v", time.Since(start), around)
}
