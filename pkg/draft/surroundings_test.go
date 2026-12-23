package draft

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/swade1987/whatsapp-mcp/pkg/draft/ax"
)

const notFoundLine = "send button not found"

// observeLogs captures the global logger's lines for the rest of the test.
func observeLogs(t *testing.T) *observer.ObservedLogs {
	t.Helper()
	core, logs := observer.New(zap.DebugLevel)
	t.Cleanup(zap.ReplaceGlobals(zap.New(core)))
	return logs
}

// aroundBox is what a read of the window gives in these tests: this process stands in for WhatsApp.
func aroundBox() ax.Surroundings {
	return ax.Surroundings{
		PID: os.Getpid(), Windows: 2, Hidden: ax.FlagNo, Minimized: ax.FlagYes, FullScreen: ax.FlagUnknown,
		Main: ax.FlagYes, Focused: ax.FlagNo,
		Near: []string{"1 AXButton ChatBar_VoiceButton", "2 AXGroup (none)"}, NearCut: true,
		Err: errors.New("ax: accessibility error -25204"),
	}
}

// assertWindowLogged checks the fields every "send button not found" line carries.
func assertWindowLogged(t *testing.T, got map[string]any) {
	t.Helper()
	assert.Equal(t, idAlice, got["chat_id"])
	assert.Equal(t, int64(2), got["windows"])
	assert.Equal(t, "no", got["hidden"])
	assert.Equal(t, "yes", got["minimized"])
	assert.Equal(t, "unknown", got["full_screen"])
	assert.Equal(t, "yes", got["main_window"])
	assert.Equal(t, "no", got["focused"])
	assert.Equal(t, []any{"1 AXButton ChatBar_VoiceButton", "2 AXGroup (none)"}, got["near_message_box"])
	assert.Equal(t, true, got["near_cut_short"])
	assert.Equal(t, "ax: accessibility error -25204", got["read_error"])
	up, ok := got["whatsapp_running_for"].(time.Duration)
	require.True(t, ok, "how long WhatsApp has been running")
	assert.Greater(t, up, time.Duration(0))
	assert.Less(t, up, time.Hour)
}

// TestMissingSendButtonLogsWhatWasThere: a try whose button never shows logs the counts, the
// window's state and the elements near the message box, read while the text is still in the box, and
// neither the chat's name nor the text.
func TestMissingSendButtonLogsWhatWasThere(t *testing.T) {
	logs := observeLogs(t)
	h := newHarness(t)
	h.app.button, h.app.around = &ax.SendButton{}, aroundBox()
	require.ErrorIs(t, h.send(idAlice, "a private text"), ErrNoSendButton)
	assert.Equal(t, "a private text", h.app.aroundBox, "read before the text was taken out")

	lines := logs.FilterMessage(notFoundLine).All()
	require.Len(t, lines, 1)
	got := lines[0].ContextMap()
	assertWindowLogged(t, got)
	assert.Equal(t, int64(0), got["matches"])
	assert.Equal(t, false, got["truncated"])
	assert.Contains(t, got, "reads")
	for _, e := range logs.All() {
		line := e.Message + fmt.Sprint(e.ContextMap())
		assert.NotContains(t, line, nameAlice)
		assert.NotContains(t, line, "a private text")
	}
}

// TestSendButtonGoneAtThePressLogsWhatWasThere: the same is logged when the button showed and was
// gone when pressing.
func TestSendButtonGoneAtThePressLogsWhatWasThere(t *testing.T) {
	logs := observeLogs(t)
	h := newHarness(t)
	h.app.around = aroundBox()
	h.app.errs[opSend] = fmt.Errorf("%w: send button", ax.ErrNotFound)
	require.ErrorIs(t, h.send(idAlice, "x"), ErrNoSendButton)
	lines := logs.FilterMessage(notFoundLine).All()
	require.Len(t, lines, 1)
	got := lines[0].ContextMap()
	assertWindowLogged(t, got)
	assert.Equal(t, true, got["seen_before_press"])
	assert.Equal(t, "ax: element not found: send button", got["press_error"])
	assert.Equal(t, 1, h.undone, "the press record is still taken back")
	assert.Empty(t, h.app.composers[nameAlice], "the text is still taken out")
}

// TestSendButtonFoundReadsNoSurroundings: a send that finds its button reads nothing more.
func TestSendButtonFoundReadsNoSurroundings(t *testing.T) {
	logs := observeLogs(t)
	h := newHarness(t)
	require.NoError(t, h.send(idAlice, "x"))
	assert.False(t, h.app.called(opAround))
	assert.Zero(t, logs.FilterMessage(notFoundLine).Len())
}

func TestRunningForOfNoProcess(t *testing.T) {
	_, ok := runningFor(0)
	assert.False(t, ok)
}

// TestSurroundingsReadNoText: what is logged is read by functions held to roles, identifiers and
// window flags. Reading a label, a title or a value instead is caught, whether it is named there, read
// through another function, hidden behind a macro or a constant, or slipped into a helper.
func TestSurroundingsReadNoText(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(repoRoot(t), axDir, "ax_darwin.c"))
	require.NoError(t, err)
	code := stripComments(string(b))
	require.Empty(t, surroundingsViolations(code))
	const read = "copy_utf8_attr(k, kAXRoleAttribute, &it->role)"
	const helper = "static AXError copy_label(AXUIElementRef el, char **out) {\n" +
		"\treturn copy_utf8_attr(el, kAXDescriptionAttribute, out);\n}\n"
	for name, planted := range map[string]string{
		"a label":                replaceOnce(t, code, read, "copy_utf8_attr(k, kAXDescriptionAttribute, &it->role)"),
		"a title":                replaceOnce(t, code, read, "copy_utf8_attr(k, kAXTitleAttribute, &it->role)"),
		"a value, by its name":   replaceOnce(t, code, read, `copy_utf8_attr(k, CFSTR("AXValue"), &it->role)`),
		"through wa_copy_string": replaceOnce(t, code, read, read+" + wa_copy_string(k, \"AXTitle\", &it->role)"),
		"through a new function": helper + replaceOnce(t, code, read, read+" + copy_label(k, &it->role)"),
		"a macro or a constant":  replaceOnce(t, code, read, read+" + copy_utf8_attr(k, kLabelAttribute, &it->role)"),
		"a fallback in a helper": replaceOnce(t, code, "AXError err = AXUIElementCopyAttributeValue(el, attr, &v);\n"+
			"\tif (err != kAXErrorSuccess || v == NULL) {\n\t\treturn is_fatal(err) ? err : kAXErrorSuccess;\n\t}\n"+
			"\tif (CFGetTypeID(v) != CFStringGetTypeID()) {",
			"AXError err = AXUIElementCopyAttributeValue(el, attr, &v);\n"+
				"\tif (v == NULL) err = AXUIElementCopyAttributeValue(el, kAXTitleAttribute, &v);\n"+
				"\tif (CFGetTypeID(v) != CFStringGetTypeID()) {"),
		"in a function not found": strings.ReplaceAll(code, "list_near(", "list_others("),
	} {
		assert.NotEmpty(t, surroundingsViolations(planted), name)
	}
}
