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

// privateText is the message these tests send, which no log line may hold.
const privateText = "a private text"

// assertNothingPrivateLogged checks that no line holds the chat's name or the message.
func assertNothingPrivateLogged(t *testing.T, logs *observer.ObservedLogs) {
	t.Helper()
	lines := logs.All()
	require.NotEmpty(t, lines)
	for i := range lines {
		line := lines[i].Message + fmt.Sprint(lines[i].ContextMap())
		assert.NotContains(t, line, nameAlice)
		assert.NotContains(t, line, privateText)
	}
}

// TestMissingSendButtonLogsWhatWasThere: a try whose button never shows logs the counts, the
// window's state and the elements near the message box, read while the text is still in the box, and
// neither the chat's name nor the text.
func TestMissingSendButtonLogsWhatWasThere(t *testing.T) {
	logs := observeLogs(t)
	h := newHarness(t)
	h.app.button, h.app.around = &ax.SendButton{}, aroundBox()
	require.ErrorIs(t, h.send(idAlice, privateText), ErrNoSendButton)
	assert.Equal(t, privateText, h.app.aroundBox, "read before the text was taken out")

	lines := logs.FilterMessage(notFoundLine).All()
	require.Len(t, lines, 1)
	got := lines[0].ContextMap()
	assertWindowLogged(t, got)
	assert.Equal(t, int64(0), got["matches"])
	assert.Equal(t, false, got["truncated"])
	assert.Contains(t, got, "reads")
	assertNothingPrivateLogged(t, logs)
}

// TestSendButtonGoneAtThePressLogsWhatWasThere: the same is logged when the button showed and was
// gone when pressing.
func TestSendButtonGoneAtThePressLogsWhatWasThere(t *testing.T) {
	logs := observeLogs(t)
	h := newHarness(t)
	h.app.around = aroundBox()
	h.app.errs[opSend] = fmt.Errorf("%w: send button", ax.ErrNotFound)
	require.ErrorIs(t, h.send(idAlice, privateText), ErrNoSendButton)
	lines := logs.FilterMessage(notFoundLine).All()
	require.Len(t, lines, 1)
	got := lines[0].ContextMap()
	assertWindowLogged(t, got)
	assert.Equal(t, true, got["seen_before_press"])
	assert.Equal(t, "ax: element not found: send button", got["press_error"])
	assert.Equal(t, 1, h.undone, "the press record is still taken back")
	assert.Empty(t, h.app.composers[nameAlice], "the text is still taken out")
	assertNothingPrivateLogged(t, logs)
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

// TestSurroundingsReadersArePinned: the C functions that read what is logged are held to the bodies
// that were reviewed, so an edit to one of them is caught whatever it reads; a comment or white space
// is not a change.
func TestSurroundingsReadersArePinned(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(repoRoot(t), axDir, "ax_darwin.c"))
	require.NoError(t, err)
	code := stripComments(string(b))
	require.Empty(t, surroundingsViolations(code))

	const near = "copy_utf8_attr(k, kAXRoleAttribute, &it->role)"
	const shared = "\tCFTypeRef v = NULL;\n\tAXError err = AXUIElementCopyAttributeValue(el, attr, &v);\n" +
		"\tif (err != kAXErrorSuccess || v == NULL) {\n\t\treturn is_fatal(err) ? err : kAXErrorSuccess;\n\t}\n" +
		"\tif (CFGetTypeID(v) != CFStringGetTypeID()) {"
	for name, c := range map[string]struct{ from, to string }{
		"a label":               {near, "copy_utf8_attr(k, kAXDescriptionAttribute, &it->role)"},
		"a second read":         {near, near + ` + wa_copy_string(k, "AXTitle", &it->role)`},
		"a constant or a macro": {near, "copy_utf8_attr(k, kLabelAttribute, &it->role)"},
		"a new function":        {near, "copy_label(k, &it->role)"},
		"a helper falling back": {shared, strings.Replace(shared, "\tif (err", "\tattr = kAXTitleAttribute;\n\tif (err", 1)},
		"a helper swapping its attribute": {"AXError err = copy_string_attr(el, attr, &s);",
			"attr = kAXValueAttribute;\n\tAXError err = copy_string_attr(el, attr, &s);"},
	} {
		assert.NotEmpty(t, surroundingsViolations(replaceOnce(t, code, c.from, c.to)), name)
	}
	assert.NotEmpty(t, surroundingsViolations(strings.ReplaceAll(code, "list_near(", "list_others(")), "a function gone")
	assert.Empty(t, surroundingsViolations(replaceOnce(t, code, near, "copy_utf8_attr(k,\n\t\t kAXRoleAttribute, &it->role)")), "white space")
}

// TestSurroundingsGoIsPinned: so are the Go functions that choose the reads and filter what they give.
func TestSurroundingsGoIsPinned(t *testing.T) {
	var files []string
	for _, name := range []string{"surroundings.go", "near.go"} {
		b, err := os.ReadFile(filepath.Join(repoRoot(t), axDir, name))
		require.NoError(t, err)
		files = append(files, stripComments(string(b)))
	}
	reads, filter := files[0], files[1]
	require.Empty(t, surroundingsGoViolations(reads, filter))

	const label = "nearLabel(int(it.up), C.GoString(it.role), C.GoString(it.identifier))"
	const last = "s.Err = errors.Join(stateErr, boxErr, nearErr)"
	for name, c := range map[string]struct{ from, to string }{
		"the filter skipped": {label, "C.GoString(it.identifier)"},
		"the chat's title":   {last, last + "\n\ttitle, _ := a.ChatTitle()\n\ts.Near = append(s.Near, title)"},
		"a new C reader":     {last, last + "\n\ts.Near = append(s.Near, C.GoString(C.wa_box_text(w)))"},
	} {
		assert.NotEmpty(t, surroundingsGoViolations(replaceOnce(t, reads, c.from, c.to), filter), name)
	}
	assert.NotEmpty(t, surroundingsGoViolations(reads, replaceOnce(t, filter, "case isControl(identifier):", "case true:")), "a looser filter")
	assert.NotEmpty(t, surroundingsGoViolations(reads), "a function gone")
	assert.Empty(t, surroundingsGoViolations(replaceOnce(t, reads, last, "\n\t"+last), filter), "white space")
}
