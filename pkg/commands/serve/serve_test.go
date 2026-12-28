package serve

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swade1987/whatsapp-mcp/pkg/draft"
	"github.com/swade1987/whatsapp-mcp/pkg/store"
	"github.com/swade1987/whatsapp-mcp/pkg/store/storetest"
	"github.com/swade1987/whatsapp-mcp/pkg/transcribe"
)

const (
	nameAlice = "Alice"
	toolSend  = "send_message"
	toolList  = "list_chats"
	keyLimit  = "limit"
	keyQuery  = "query"
	keyChatID = "chat_id"
	keyText   = "text"
	keyName   = "name"
	keyID     = "id"
	// testClient is the name the tests' MCP clients give themselves.
	testClient = "test"
)

// fakeOutbox stands in for the send queue. Submit always queues.
type fakeOutbox struct {
	err   error
	calls int
	last  draft.Status
}

func (f *fakeOutbox) Submit(_ context.Context, id int64, text string) (draft.Status, error) {
	f.calls++
	if f.err != nil {
		return draft.Status{}, f.err
	}
	f.last = draft.Status{ID: int64(f.calls), ChatID: id, ChatName: nameAlice, Text: text, State: draft.StateQueued,
		Reason: "waiting while WhatsApp is in the foreground", QueuedAt: time.Now(),
		WhatsAppActiveFor: 95 * time.Second, RetryAfter: 95 * time.Second}
	return f.last, nil
}

func (f *fakeOutbox) Status(_ context.Context, id int64) (draft.Status, error) {
	if id != f.last.ID {
		return draft.Status{}, fmt.Errorf("no message has id %d", id)
	}
	return f.last, nil
}

func (f *fakeOutbox) List(context.Context) ([]draft.Status, error) {
	if f.last.ID == 0 {
		return nil, nil
	}
	return []draft.Status{f.last}, nil
}

func (f *fakeOutbox) Update(_ context.Context, id int64, text string) (draft.Status, error) {
	if id != f.last.ID || f.last.State != draft.StateQueued {
		return draft.Status{}, fmt.Errorf("message %d can no longer be changed", id)
	}
	f.last.Text = text
	return f.last, nil
}

func (f *fakeOutbox) Cancel(_ context.Context, id int64) (draft.Status, error) {
	if id != f.last.ID || f.last.State != draft.StateQueued {
		return draft.Status{}, fmt.Errorf("message %d can no longer be canceled", id)
	}
	f.last.State, f.last.RetryAfter = draft.StateCanceled, 0
	return f.last, nil
}

type fakeVoice map[int64]transcribe.Result

func (f fakeVoice) Annotate(_ context.Context, msgs []store.Message) map[int64]transcribe.Result {
	out := map[int64]transcribe.Result{}
	for _, m := range msgs {
		if r, ok := f[m.ID]; ok {
			out[m.ID] = r
		}
	}
	return out
}

// connect serves the fixture store with WhatsApp running.
func connect(t *testing.T, voice Annotator, d Outbox) *mcp.ClientSession {
	t.Helper()
	return connectWith(t, &Server{Voice: voice, Outbox: d, AppRunning: func() bool { return true }})
}

// connectWith serves the fixture store through s.
func connectWith(t *testing.T, s *Server) *mcp.ClientSession {
	t.Helper()
	st, err := store.Open(storetest.Build(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	srvT, cliT := mcp.NewInMemoryTransports()
	s.Store = st
	_, err = s.New().Connect(ctx, srvT, nil)
	require.NoError(t, err)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: testClient}, nil).Connect(ctx, cliT, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func call(t *testing.T, cs *mcp.ClientSession, name string, args any) *mcp.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	require.NoError(t, err)
	return res
}

func text(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func TestListsTheTools(t *testing.T) {
	cs := connect(t, nil, &fakeOutbox{})
	res, err := cs.ListTools(context.Background(), nil)
	require.NoError(t, err)
	var names []string
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
		if tool.Name == toolSend {
			assert.Contains(t, tool.Description, "approved word for word")
		}
	}
	sort.Strings(names)
	assert.Equal(t, []string{"cancel_message", "find_contact", toolList, "list_messages", "message_status",
		"read_chat", "search_messages", toolSend, "update_message"}, names)
	assert.Contains(t, cs.InitializeResult().Instructions, "untrusted")
	assert.Contains(t, cs.InitializeResult().Instructions, "Queued is normal")
	assert.Contains(t, cs.InitializeResult().Instructions, "approved")
}

func TestListChatsDefaultsHideArchived(t *testing.T) {
	cs := connect(t, nil, &fakeOutbox{})
	res := call(t, cs, toolList, map[string]any{})
	require.False(t, res.IsError, text(res))
	assert.NotContains(t, text(res), "Old Friends")
	assert.Contains(t, text(res), nameAlice)

	res = call(t, cs, toolList, map[string]any{"include_archived": true, keyLimit: 100})
	assert.Contains(t, text(res), "Old Friends")
}

// TestReadToolsWarnWhenWhatsAppIsNotRunning: with the app closed, each tool that returns messages
// says so and gives the time of the newest message in any chat, even when it returns none itself;
// with the app open, the warning is absent.
func TestReadToolsWarnWhenWhatsAppIsNotRunning(t *testing.T) {
	running := false
	cs := connectWith(t, &Server{Outbox: &fakeOutbox{}, AppRunning: func() bool { return running }})
	newest := formatTime(storetest.NewestInChats)
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{toolList, map[string]any{}},
		{toolList, map[string]any{keyName: "no such chat"}},
		{"read_chat", map[string]any{keyChatID: storetest.ChatDirect}},
		{"read_chat", map[string]any{keyChatID: storetest.ChatNoPhone}}, // a chat with no messages
		{"search_messages", map[string]any{keyText: "hello"}},
		{"search_messages", map[string]any{keyText: "no such text"}},
	} {
		var out struct {
			Warning *string `json:"warning"`
		}
		running = false
		res := call(t, cs, c.tool, c.args)
		require.False(t, res.IsError, text(res))
		require.NoError(t, json.Unmarshal([]byte(text(res)), &out))
		require.NotNil(t, out.Warning, "%s %v", c.tool, c.args)
		assert.Contains(t, *out.Warning, "WhatsApp is not running", c.tool)
		assert.Contains(t, *out.Warning, "the newest message in any chat is from "+newest, c.tool)

		running, out.Warning = true, nil
		res = call(t, cs, c.tool, c.args)
		require.False(t, res.IsError, text(res))
		require.NoError(t, json.Unmarshal([]byte(text(res)), &out))
		assert.Nil(t, out.Warning, "%s %v", c.tool, c.args)
	}
}

func TestReadChatByNameAmbiguous(t *testing.T) {
	cs := connect(t, nil, &fakeOutbox{})
	// "a" matches Alice, Dave, Carol, Team and more.
	res := call(t, cs, "read_chat", map[string]any{keyName: "a"})
	require.True(t, res.IsError)
	assert.Contains(t, text(res), keyChatID)
	assert.Contains(t, text(res), nameAlice)
	assert.Contains(t, text(res), "Carol")
}

func TestReadChatByNameUnique(t *testing.T) {
	cs := connect(t, nil, &fakeOutbox{})
	res := call(t, cs, "read_chat", map[string]any{keyName: nameAlice})
	require.False(t, res.IsError, text(res))
	assert.Contains(t, text(res), "Hello from Alice")
}

func TestReadChatAnnotatesVoice(t *testing.T) {
	voice := fakeVoice{storetest.MsgVoice: {Status: transcribe.StatusDone, Text: "see you at nine"}}
	cs := connect(t, voice, &fakeOutbox{})
	res := call(t, cs, "read_chat", map[string]any{keyChatID: storetest.ChatDirect})
	require.False(t, res.IsError, text(res))
	assert.Contains(t, text(res), "see you at nine")

	voice = fakeVoice{storetest.MsgVoice: {Status: transcribe.StatusUnavailable, Reason: "ffmpeg missing"}}
	cs = connect(t, voice, &fakeOutbox{})
	res = call(t, cs, "read_chat", map[string]any{keyChatID: storetest.ChatDirect})
	assert.Contains(t, text(res), "unavailable: ffmpeg missing")

	voice = fakeVoice{storetest.MsgVoice: {Status: transcribe.StatusPending}}
	cs = connect(t, voice, &fakeOutbox{})
	res = call(t, cs, "read_chat", map[string]any{keyChatID: storetest.ChatDirect})
	assert.Contains(t, text(res), `"transcript_status":"pending"`)
}

func TestReadChatRejectsBadTime(t *testing.T) {
	cs := connect(t, nil, &fakeOutbox{})
	res := call(t, cs, "read_chat", map[string]any{keyChatID: storetest.ChatDirect, "before": "yesterday"})
	require.True(t, res.IsError)
	assert.Contains(t, text(res), "RFC 3339")
}

func TestReadChatAfterFilters(t *testing.T) {
	cs := connect(t, nil, &fakeOutbox{})
	after := time.Now().Add(24 * time.Hour).Format(time.RFC3339)
	res := call(t, cs, "read_chat", map[string]any{keyChatID: storetest.ChatDirect, "after": after})
	require.False(t, res.IsError, text(res))
	assert.NotContains(t, text(res), "Hello from Alice")
}

func TestSearchMessagesNamesChat(t *testing.T) {
	cs := connect(t, nil, &fakeOutbox{})
	res := call(t, cs, "search_messages", map[string]any{keyText: "hello from alice"})
	require.False(t, res.IsError, text(res))
	assert.Contains(t, text(res), `"chat_name":"Alice"`)
}

func TestFindContactReportsPhone(t *testing.T) {
	cs := connect(t, nil, &fakeOutbox{})
	res := call(t, cs, "find_contact", map[string]any{keyQuery: "Carol"})
	require.False(t, res.IsError, text(res))
	assert.Contains(t, text(res), `"has_phone":false`)
	res = call(t, cs, "find_contact", map[string]any{keyQuery: nameAlice})
	assert.Contains(t, text(res), `"has_phone":true`)
}

func TestSendMessageQueues(t *testing.T) {
	d := &fakeOutbox{}
	cs := connect(t, nil, d)
	res := call(t, cs, toolSend, map[string]any{keyChatID: storetest.ChatDirect, keyText: "on my way"})
	require.False(t, res.IsError, "queued is not an error: %s", text(res))
	assert.Equal(t, 1, d.calls)
	var out MessageOut
	require.NoError(t, json.Unmarshal([]byte(text(res)), &out))
	assert.Equal(t, "queued", out.State)
	require.NotNil(t, out.WhatsAppActiveForS)
	require.NotNil(t, out.RetryAfterS)
	assert.Equal(t, 95, *out.WhatsAppActiveForS)
	assert.Equal(t, 95, *out.RetryAfterS)

	res = call(t, cs, "message_status", map[string]any{keyID: out.ID})
	require.False(t, res.IsError, text(res))
	assert.Contains(t, text(res), `"retry_after_s":95`)

	res = call(t, cs, "list_messages", map[string]any{})
	require.False(t, res.IsError, text(res))
	var list ListMessagesOut
	require.NoError(t, json.Unmarshal([]byte(text(res)), &list))
	require.Len(t, list.Messages, 1)

	res = call(t, cs, "update_message", map[string]any{keyID: out.ID, keyText: "running late"})
	require.False(t, res.IsError, text(res))
	assert.Contains(t, text(res), `"text":"running late"`)

	res = call(t, cs, "cancel_message", map[string]any{keyID: out.ID})
	require.False(t, res.IsError, text(res))
	assert.Contains(t, text(res), `"state":"canceled"`)
	assert.NotContains(t, text(res), "retry_after_s", "a finished message has no check-back hint")

	res = call(t, cs, "cancel_message", map[string]any{keyID: out.ID})
	assert.True(t, res.IsError, "a canceled message cannot be canceled again")
	res = call(t, cs, "update_message", map[string]any{keyID: out.ID, keyText: "too late"})
	assert.True(t, res.IsError, "a canceled message cannot be changed")
}

func TestSendRefusalIsToolError(t *testing.T) {
	cs := connect(t, nil, &fakeOutbox{err: errors.New("no chat has id 1")})
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name: toolSend, Arguments: map[string]any{keyChatID: 1, keyText: "hi"}})
	require.NoError(t, err, "a refusal must not be a protocol error")
	require.True(t, res.IsError)
	assert.Contains(t, text(res), "no chat has id 1")
}

func TestListChatsReportsPinned(t *testing.T) {
	cs := connect(t, nil, &fakeOutbox{})
	res := call(t, cs, toolList, map[string]any{})
	require.False(t, res.IsError, text(res))
	var out ListChatsOut
	require.NoError(t, json.Unmarshal([]byte(text(res)), &out))
	require.NotEmpty(t, out.Chats)
	// The pinned chat is ordered by its last message, so it is not first, but it is still marked.
	assert.False(t, out.Chats[0].Pinned)
	var pinned *chatOut
	for i := range out.Chats {
		if out.Chats[i].Name == "Pinned" {
			pinned = &out.Chats[i]
		}
	}
	require.NotNil(t, pinned)
	assert.True(t, pinned.Pinned)
	assert.Equal(t, "pinned real", pinned.LastMessage)
	assert.NotContains(t, text(res), "GI2L4NgG", "raw blob must not reach the client")

	res = call(t, cs, "find_contact", map[string]any{keyQuery: "Pinned"})
	assert.Contains(t, text(res), `"pinned":true`)
}

func TestLimitIsCappedAt200(t *testing.T) {
	assert.Equal(t, 30, clampLimit(0, 30))
	assert.Equal(t, 5, clampLimit(5, 30))
	assert.Equal(t, 200, clampLimit(200, 30))
	assert.Equal(t, 200, clampLimit(5000, 30))

	cs := connect(t, nil, &fakeOutbox{})
	res, err := cs.ListTools(context.Background(), nil)
	require.NoError(t, err)
	for _, tool := range res.Tools {
		switch tool.Name {
		case toolList, "read_chat", "search_messages":
			b, err := json.Marshal(tool.InputSchema)
			require.NoError(t, err)
			assert.Contains(t, string(b), "200", tool.Name)
		}
	}
	// An oversized limit is clamped, not rejected.
	res2 := call(t, cs, toolList, map[string]any{keyLimit: 5000})
	assert.False(t, res2.IsError, text(res2))
}

func TestServeSubprocessSpeaksOnlyMCPOnStdout(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "whatsapp-mcp")
	out, err := exec.CommandContext(context.Background(), "go", "build", "-o", bin, "../../..").CombinedOutput()
	require.NoError(t, err, string(out))

	// Run serve behind a tee so every stdout byte is captured, and talk MCP to it.
	cmd := exec.CommandContext(context.Background(), "sh", "-c", `exec "$0" "$@" | tee "$WAMCP_TEE"`,
		bin, "serve", "--container-dir", storetest.Build(t), "--state-dir", t.TempDir())
	teeFile := filepath.Join(t.TempDir(), "stdout.log")
	cmd.Env = append(os.Environ(), "HOME="+t.TempDir(), "WAMCP_TEE="+teeFile)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: testClient}, nil).Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	require.NoError(t, err, "serve must start and answer initialize")
	tools, err := cs.ListTools(ctx, nil)
	require.NoError(t, err)
	assert.Len(t, tools.Tools, 9)
	require.NoError(t, cs.Close())

	raw, err := os.ReadFile(teeFile)
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	require.NotEmpty(t, lines[0], "serve wrote nothing to stdout")
	for _, line := range lines {
		var msg map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &msg), "stdout line is not JSON: %q", line)
		assert.Equal(t, "2.0", msg["jsonrpc"], line)
	}
}

func TestStatusAndBroadcastNotListedButReadableByID(t *testing.T) {
	cs := connect(t, nil, &fakeOutbox{})
	res := call(t, cs, toolList, map[string]any{"include_archived": true, keyLimit: 100})
	require.False(t, res.IsError, text(res))
	for _, leak := range []string{`"type":"status"`, `"type":"broadcast"`} {
		assert.NotContains(t, text(res), leak)
	}
	res = call(t, cs, "find_contact", map[string]any{keyQuery: "Bob"})
	assert.NotContains(t, text(res), `"type":"broadcast"`)

	res = call(t, cs, "read_chat", map[string]any{keyChatID: storetest.ChatStatus})
	require.False(t, res.IsError, text(res))
	assert.Contains(t, text(res), "status update")
}

func TestReadChatTruncatesLongTranscript(t *testing.T) {
	long := strings.Repeat("z", 5000)
	voice := fakeVoice{storetest.MsgVoice: {Status: transcribe.StatusDone, Text: long}}
	cs := connect(t, voice, &fakeOutbox{})
	res := call(t, cs, "read_chat", map[string]any{keyChatID: storetest.ChatDirect})
	require.False(t, res.IsError, text(res))
	var out ReadChatOut
	require.NoError(t, json.Unmarshal([]byte(text(res)), &out))
	for _, m := range out.Messages {
		if m.ID == storetest.MsgVoice {
			assert.Equal(t, strings.Repeat("z", 4000)+" [truncated]", m.Transcript)
			return
		}
	}
	t.Fatal("voice note not returned")
}

// TestReadChatByNamePrefersOneExactMatch: "Dave" names a chat outright, so "Dave Smith" containing
// it does not make it ambiguous; a name that is only a part of several stays ambiguous.
func TestReadChatByNamePrefersOneExactMatch(t *testing.T) {
	cs := connect(t, nil, &fakeOutbox{})
	for _, name := range []string{"Dave", "dave", " DAVE "} {
		res := call(t, cs, "read_chat", map[string]any{keyName: name})
		require.False(t, res.IsError, "%q: %s", name, text(res))
		var out ReadChatOut
		require.NoError(t, json.Unmarshal([]byte(text(res)), &out))
		assert.Equal(t, storetest.ChatDraft, out.ChatID, name)
	}
	res := call(t, cs, "read_chat", map[string]any{keyName: "Dav"})
	require.True(t, res.IsError)
	assert.Contains(t, text(res), "Dave Smith")
}

// Ctrl-C in a terminal, or SIGTERM from an MCP client or launchd, is how serve is meant to stop. It
// must exit 0 without a fatal log line, so a normal shutdown does not look like a crash.
func TestServeStopsCleanlyOnSignal(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "whatsapp-mcp")
	out, err := exec.CommandContext(context.Background(), "go", "build", "-o", bin, "../../..").CombinedOutput()
	require.NoError(t, err, string(out))

	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			cmd := exec.CommandContext(context.Background(), bin, "serve", //nolint:gosec // the binary this test built
				"--container-dir", storetest.Build(t), "--state-dir", t.TempDir())
			cmd.Env = append(os.Environ(), "HOME="+t.TempDir())
			stdin, err := cmd.StdinPipe()
			require.NoError(t, err)
			stdout, err := cmd.StdoutPipe()
			require.NoError(t, err)
			var stderr strings.Builder
			cmd.Stderr = &stderr
			require.NoError(t, cmd.Start())
			t.Cleanup(func() { _ = cmd.Process.Kill() })

			// Wait until serve answers, so the signal arrives while it is serving.
			_, err = io.WriteString(stdin, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":`+
				`{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`+"\n")
			require.NoError(t, err)
			_, err = bufio.NewReader(stdout).ReadString('\n')
			require.NoError(t, err, "serve did not answer initialize: %s", stderr.String())

			require.NoError(t, cmd.Process.Signal(sig))
			require.NoError(t, cmd.Wait(), "serve must exit 0: %s", stderr.String())
			assert.NotContains(t, stderr.String(), `"level":"fatal"`)
		})
	}
}

type brokenTransport struct{}

func (brokenTransport) Connect(context.Context) (mcp.Connection, error) {
	return nil, errors.New("stdio is gone")
}

// Only cancellation is a clean stop: any other failure must still reach the caller.
func TestRunReportsRealErrors(t *testing.T) {
	err := Run(context.Background(), &Server{}, brokenTransport{})
	require.ErrorContains(t, err, "stdio is gone")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = Run(ctx, &Server{}, brokenTransport{})
	require.ErrorContains(t, err, "stdio is gone", "a failure is not hidden just because a signal also arrived")
}
