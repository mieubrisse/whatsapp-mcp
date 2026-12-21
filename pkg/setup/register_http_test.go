package setup

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	testURL = "http://127.0.0.1:47613/mcp"
	// addJSONLine is the add-json command for testBin, its JSON passed as one argument with no shell in between.
	addJSONLine = testClaude + ` mcp add-json --scope user whatsapp {"type":"http","url":"` + testURL +
		`","headersHelper":"'` + testBin + `' headers"}`
)

// httpGetOutput is what `claude mcp get whatsapp` is taken to print for an HTTP server: its Type and
// URL lines. This shape is read from the labels in Claude Code 2.1.353's binary, not from a real run.
func httpGetOutput(scope, url string) string {
	return "whatsapp:\n  Scope: " + scopeLabels[scope] + "\n  Status: ✔ Connected\n  Type: http\n  URL: " + url +
		"\n\nTo remove this server, run: claude mcp remove whatsapp -s " + scope + "\n"
}

func TestRegisterClaudeCodeHTTPAddsWhenAbsent(t *testing.T) {
	r := &recorder{replies: map[string]reply{getLine: {stderr: notFound, err: errors.New("exit status 1")}}}

	got, err := RegisterClaudeCode(r.run, foundClaude, testHome, testBin, HTTP)
	require.NoError(t, err)
	require.Equal(t, Added, got)
	require.Equal(t, []string{getLine, addJSONLine}, r.calls)
}

func TestRegisterClaudeCodeHTTPQuotesTheHelper(t *testing.T) {
	const bin = "/Users/some one/it's/whatsapp-mcp"
	r := &recorder{replies: map[string]reply{getLine: {stderr: notFound, err: errors.New("exit status 1")}}}

	_, err := RegisterClaudeCode(r.run, foundClaude, testHome, bin, HTTP)
	require.NoError(t, err)
	require.Equal(t, testClaude+` mcp add-json --scope user whatsapp {"type":"http","url":"`+testURL+
		`","headersHelper":"'/Users/some one/it'\\''s/whatsapp-mcp' headers"}`, r.calls[1],
		"Claude Code runs headersHelper through a shell, so the path is single-quoted")
}

func TestRegisterClaudeCodeHTTPUnchangedWhenRegistered(t *testing.T) {
	for _, scope := range []string{userScope, localScope} {
		t.Run(scope, func(t *testing.T) {
			r := registered(httpGetOutput(scope, testURL))

			got, err := RegisterClaudeCode(r.run, foundClaude, testHome, testBin, HTTP)
			require.NoError(t, err)
			require.Equal(t, Unchanged, got)
			require.Equal(t, []string{getLine}, r.calls)
		})
	}
}

// TestRegisterClaudeCodeHTTPSwitchesStdioEntry is a user of an earlier release rerunning setup.
func TestRegisterClaudeCodeHTTPSwitchesStdioEntry(t *testing.T) {
	for _, command := range []string{testBin, "/old/whatsapp-mcp"} {
		for _, args := range []string{"serve", ""} {
			t.Run(command+" "+args, func(t *testing.T) {
				r := registered(getOutput("user", command, args))

				got, err := RegisterClaudeCode(r.run, foundClaude, testHome, testBin, HTTP)
				require.NoError(t, err)
				require.Equal(t, Switched, got)
				require.Equal(t, []string{getLine, removeLine, addJSONLine}, r.calls)
			})
		}
	}
}

// TestRegisterClaudeCodeHTTPKeepsStdioEntryItWouldChange: arguments or environment would be lost, since
// the server under launchd takes neither, so setup leaves the entry and says how to choose.
func TestRegisterClaudeCodeHTTPKeepsStdioEntryItWouldChange(t *testing.T) {
	for name, out := range map[string]string{
		"extra args":  getOutput("user", testBin, "serve --state-dir /Users/someone/state"),
		"environment": getOutput("user", testBin, "serve", "LOGLEVEL=debug"),
		"other args":  getOutput("user", testBin, "foo serve"),
	} {
		t.Run(name, func(t *testing.T) {
			r := registered(out)

			got, err := RegisterClaudeCode(r.run, foundClaude, testHome, testBin, HTTP)
			require.Equal(t, Unchanged, got)
			require.ErrorContains(t, err, "claude mcp remove whatsapp -s user")
			require.ErrorContains(t, err, "--stdio")
			require.Equal(t, []string{getLine}, r.calls)
		})
	}
}

func TestRegisterClaudeCodeHTTPKeepsAnotherServer(t *testing.T) {
	r := registered(httpGetOutput("user", "https://example.invalid/mcp"))

	got, err := RegisterClaudeCode(r.run, foundClaude, testHome, testBin, HTTP)
	require.Equal(t, Unchanged, got)
	require.ErrorContains(t, err, "https://example.invalid/mcp")
	require.ErrorContains(t, err, "claude mcp remove whatsapp -s user")
	require.Equal(t, []string{getLine}, r.calls)
}

func TestRegisterClaudeCodeHTTPLeavesOtherScopes(t *testing.T) {
	r := registered(getOutput("project", testBin, "serve"))

	got, err := RegisterClaudeCode(r.run, foundClaude, testHome, testBin, HTTP)
	require.Equal(t, Unchanged, got)
	require.ErrorContains(t, err, "claude mcp remove whatsapp -s project")
	require.Equal(t, []string{getLine}, r.calls)
}

func TestRegisterClaudeCodeHTTPAddFailsAfterRemove(t *testing.T) {
	r := registered(getOutput("user", testBin, "serve"))
	r.replies[addJSONLine] = reply{stderr: "disk full", err: errors.New("exit status 2")}

	_, err := RegisterClaudeCode(r.run, foundClaude, testHome, testBin, HTTP)
	require.ErrorContains(t, err, "removed")
	require.ErrorContains(t, err, "disk full")
}

// TestRegisterClaudeCodeStdioReplacesHTTPEntry is `setup --stdio` after an HTTP setup.
func TestRegisterClaudeCodeStdioReplacesHTTPEntry(t *testing.T) {
	r := registered(httpGetOutput("user", testURL))

	got, err := RegisterClaudeCode(r.run, foundClaude, testHome, testBin, Stdio)
	require.NoError(t, err)
	require.Equal(t, Updated, got)
	require.Equal(t, []string{getLine, removeLine, addLine}, r.calls)
}

func TestRegisterJSONClientHTTP(t *testing.T) {
	connect := `{"mcpServers": {"whatsapp": {"command": "` + testBin + `", "args": ["connect"]}}}`
	for name, tc := range map[string]struct {
		before, after string
		want          Outcome
	}{
		"new": {`{}`, connect, Added},
		"stdio": {`{"mcpServers": {"whatsapp": {"command": "/old/whatsapp-mcp", "args": ["serve"], "env": {"A": "1"}}}}`,
			`{"mcpServers": {"whatsapp": {"command": "` + testBin + `", "args": ["connect"], "env": {"A": "1"}}}}`, Switched},
		"no args": {`{"mcpServers": {"whatsapp": {"command": "` + testBin + `"}}}`, connect, Switched},
		"current": {connect, connect, Unchanged},
		"connect elsewhere": {`{"mcpServers": {"whatsapp": {"command": "/old/whatsapp-mcp", "args": ["connect", "--addr", "127.0.0.1:1"]}}}`,
			`{"mcpServers": {"whatsapp": {"command": "` + testBin + `", "args": ["connect", "--addr", "127.0.0.1:1"]}}}`, Updated},
	} {
		t.Run(name, func(t *testing.T) {
			path := writeConfig(t, tc.before)

			got, _, err := RegisterJSONClient(path, testBin, HTTP)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
			require.JSONEq(t, tc.after, readFile(t, path))
		})
	}
}

func TestRegisterJSONClientHTTPKeepsEntriesItWouldChange(t *testing.T) {
	for name, body := range map[string]string{
		"serve with args": `{"mcpServers": {"whatsapp": {"command": "/old/whatsapp-mcp", "args": ["serve", "--state-dir", "/s"]}}}`,
		"other args":      `{"mcpServers": {"whatsapp": {"command": "/old/whatsapp-mcp", "args": ["backup"]}}}`,
		"remote":          `{"mcpServers": {"whatsapp": {"url": "https://example.invalid/mcp"}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			path := writeConfig(t, body)

			got, _, err := RegisterJSONClient(path, testBin, HTTP)
			require.Equal(t, Unchanged, got)
			require.ErrorContains(t, err, path)
			require.Equal(t, body, readFile(t, path))
		})
	}
}

// TestRegisterJSONClientStdioReplacesConnect is `setup --stdio` after an HTTP setup.
func TestRegisterJSONClientStdioReplacesConnect(t *testing.T) {
	path := writeConfig(t, `{"mcpServers": {"whatsapp": {"command": "`+testBin+`", "args": ["connect"]}}}`)

	got, _, err := RegisterJSONClient(path, testBin, Stdio)
	require.NoError(t, err)
	require.Equal(t, Updated, got)
	require.JSONEq(t, `{"mcpServers": {"whatsapp": {"command": "`+testBin+`", "args": ["serve"]}}}`, readFile(t, path))
}
