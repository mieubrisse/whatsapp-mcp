package setup

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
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

	got, err := RegisterClaudeCode(r.run, foundClaude, testHome, testConfig, testBin, HTTP)
	require.NoError(t, err)
	require.Equal(t, Added, got)
	require.Equal(t, []string{getLine, addJSONLine}, r.calls)
}

func TestRegisterClaudeCodeHTTPQuotesTheHelper(t *testing.T) {
	const bin = "/Users/some one/it's/whatsapp-mcp"
	r := &recorder{replies: map[string]reply{getLine: {stderr: notFound, err: errors.New("exit status 1")}}}

	_, err := RegisterClaudeCode(r.run, foundClaude, testHome, testConfig, bin, HTTP)
	require.NoError(t, err)
	require.Equal(t, testClaude+` mcp add-json --scope user whatsapp {"type":"http","url":"`+testURL+
		`","headersHelper":"'/Users/some one/it'\\''s/whatsapp-mcp' headers"}`, r.calls[1],
		"Claude Code runs headersHelper through a shell, so the path is single-quoted")
}

func TestRegisterClaudeCodeHTTPUnchangedWhenRegistered(t *testing.T) {
	for _, scope := range []string{userScope, localScope} {
		t.Run(scope, func(t *testing.T) {
			r := registered(httpGetOutput(scope, testURL))

			got, err := RegisterClaudeCode(r.run, foundClaude, testHome, testConfig, testBin, HTTP)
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

				got, err := RegisterClaudeCode(r.run, foundClaude, testHome, testConfig, testBin, HTTP)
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

			got, err := RegisterClaudeCode(r.run, foundClaude, testHome, testConfig, testBin, HTTP)
			require.Equal(t, Unchanged, got)
			require.ErrorContains(t, err, "claude mcp remove whatsapp -s user")
			require.ErrorContains(t, err, "--stdio")
			require.Equal(t, []string{getLine}, r.calls)
		})
	}
}

func TestRegisterClaudeCodeHTTPKeepsAnotherServer(t *testing.T) {
	r := registered(httpGetOutput("user", "https://example.invalid/mcp"))

	got, err := RegisterClaudeCode(r.run, foundClaude, testHome, testConfig, testBin, HTTP)
	require.Equal(t, Unchanged, got)
	require.ErrorContains(t, err, "https://example.invalid/mcp")
	require.ErrorContains(t, err, "claude mcp remove whatsapp -s user")
	require.Equal(t, []string{getLine}, r.calls)
}

func TestRegisterClaudeCodeHTTPLeavesOtherScopes(t *testing.T) {
	r := registered(getOutput("project", testBin, "serve"))

	got, err := RegisterClaudeCode(r.run, foundClaude, testHome, testConfig, testBin, HTTP)
	require.Equal(t, Unchanged, got)
	require.ErrorContains(t, err, "claude mcp remove whatsapp -s project")
	require.Equal(t, []string{getLine}, r.calls)
}

func TestRegisterClaudeCodeHTTPAddFailsAfterRemove(t *testing.T) {
	r := registered(getOutput("user", testBin, "serve"))
	r.replies[addJSONLine] = reply{stderr: "disk full", err: errors.New("exit status 2")}

	_, err := RegisterClaudeCode(r.run, foundClaude, testHome, testConfig, testBin, HTTP)
	require.ErrorContains(t, err, "removed")
	require.ErrorContains(t, err, "disk full")
}

// TestRegisterClaudeCodeStdioReplacesHTTPEntry is `setup --stdio` after an HTTP setup.
func TestRegisterClaudeCodeStdioReplacesHTTPEntry(t *testing.T) {
	r := registered(httpGetOutput("user", testURL))

	got, err := RegisterClaudeCode(r.run, foundClaude, testHome, testConfig, testBin, Stdio)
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

// claudeConfig writes a Claude Code user config file whose top-level mcpServers holds entry as the
// whatsapp server, and returns its path.
func claudeConfig(t *testing.T, entry string) string {
	t.Helper()
	return writeConfig(t, `{"numStartups": 3, "mcpServers": {"github": {"type": "stdio", "command": "gh"}, "whatsapp": `+entry+`}}`)
}

// httpEntry is the user-scope entry setup adds, with helper as its headersHelper.
func httpEntry(helper string) string {
	h, _ := json.Marshal(helper)
	return `{"type": "http", "url": "` + testURL + `", "headersHelper": ` + string(h) + `}`
}

// TestRegisterClaudeCodeHTTPUnchangedWhenHelperMatches: the headersHelper in Claude Code's config runs
// this binary, so a rerun changes nothing.
func TestRegisterClaudeCodeHTTPUnchangedWhenHelperMatches(t *testing.T) {
	for name, helper := range map[string]string{
		"as setup writes it": "'" + testBin + "' headers",
		"unquoted":           testBin + " headers",
	} {
		t.Run(name, func(t *testing.T) {
			r := registered(httpGetOutput("user", testURL))

			got, err := RegisterClaudeCode(r.run, foundClaude, testHome, claudeConfig(t, httpEntry(helper)), testBin, HTTP)
			require.NoError(t, err)
			require.Equal(t, Unchanged, got)
			require.Equal(t, []string{getLine}, r.calls)
		})
	}
}

// TestRegisterClaudeCodeHTTPReplacesMovedHelper is whatsapp-mcp moved, for example from make install to
// Homebrew: the entry's headersHelper still runs the old path, so setup adds the entry again for bin.
func TestRegisterClaudeCodeHTTPReplacesMovedHelper(t *testing.T) {
	for name, helper := range map[string]string{
		"as setup writes it": "'/Users/someone/go/bin/whatsapp-mcp' headers",
		"with a quote":       `'/Users/some one/it'\''s/whatsapp-mcp' headers`,
		"unquoted":           "/Users/someone/go/bin/whatsapp-mcp headers",
	} {
		t.Run(name, func(t *testing.T) {
			r := registered(httpGetOutput("user", testURL))

			got, err := RegisterClaudeCode(r.run, foundClaude, testHome, claudeConfig(t, httpEntry(helper)), testBin, HTTP)
			require.NoError(t, err)
			require.Equal(t, Updated, got)
			require.Equal(t, []string{getLine, removeLine, addJSONLine}, r.calls)
		})
	}
}

// TestRegisterClaudeCodeHTTPReplacesMovedHelperKeepingSettings: settings setup does not write, and that
// cannot hold a secret, are carried over into the entry it adds again, so the user loses nothing.
func TestRegisterClaudeCodeHTTPReplacesMovedHelperKeepingSettings(t *testing.T) {
	entry := `{"type": "http", "url": "` + testURL + `", "headersHelper": "'/old/whatsapp-mcp' headers", "timeout": 5000}`
	r := registered(httpGetOutput("user", testURL))

	got, err := RegisterClaudeCode(r.run, foundClaude, testHome, claudeConfig(t, entry), testBin, HTTP)
	require.NoError(t, err)
	require.Equal(t, Updated, got)
	require.Len(t, r.calls, 3)
	require.Equal(t, []string{getLine, removeLine}, r.calls[:2])
	prefix := testClaude + " mcp add-json --scope user whatsapp "
	require.True(t, strings.HasPrefix(r.calls[2], prefix), r.calls[2])
	require.JSONEq(t, `{"type": "http", "url": "`+testURL+`", "headersHelper": "'`+testBin+`' headers", "timeout": 5000}`,
		strings.TrimPrefix(r.calls[2], prefix))
}

// TestRegisterClaudeCodeHTTPKeepsMovedHelperWithSecrets: a setting that may hold a secret would be on
// claude's command line, where other users of the Mac can see it, so setup leaves the entry alone and
// says how to replace it.
func TestRegisterClaudeCodeHTTPKeepsMovedHelperWithSecrets(t *testing.T) {
	for _, key := range []string{"headers", "env", "oauth", "apiKey", "Client_Secret", "accessToken", "PASSWORD"} {
		t.Run(key, func(t *testing.T) {
			entry := `{"type": "http", "url": "` + testURL + `", "headersHelper": "'/old/whatsapp-mcp' headers", "timeout": 5000, "` +
				key + `": {"X-Api-Key": "invented-1"}}`
			config := claudeConfig(t, entry)
			r := registered(httpGetOutput("user", testURL))

			got, err := RegisterClaudeCode(r.run, foundClaude, testHome, config, testBin, HTTP)
			require.Equal(t, Unchanged, got)
			require.ErrorContains(t, err, "/old/whatsapp-mcp")
			require.ErrorContains(t, err, key)
			require.ErrorContains(t, err, config)
			require.ErrorContains(t, err, `"headersHelper": "'`+testBin+`' headers"`)
			require.ErrorContains(t, err, "claude mcp remove whatsapp -s user")
			require.ErrorContains(t, err, "claude mcp add-json --scope user whatsapp")
			require.ErrorContains(t, err, secretSettingsURL)
			require.NotContains(t, err.Error(), "invented-1", "a secret's value never appears in setup's output")
			require.Equal(t, []string{getLine}, r.calls)
		})
	}
}

// TestRegisterClaudeCodeHTTPReadsHelperBesideAMalformedServer: another server's entry being unreadable
// does not stop setup reading the whatsapp one.
func TestRegisterClaudeCodeHTTPReadsHelperBesideAMalformedServer(t *testing.T) {
	config := writeConfig(t, `{"mcpServers": {"other": "x", "whatsapp": `+httpEntry("'/old/whatsapp-mcp' headers")+`}}`)
	r := registered(httpGetOutput("user", testURL))

	got, err := RegisterClaudeCode(r.run, foundClaude, testHome, config, testBin, HTTP)
	require.NoError(t, err)
	require.Equal(t, Updated, got)
	require.Equal(t, []string{getLine, removeLine, addJSONLine}, r.calls)
}

// TestRegisterClaudeCodeHTTPFallsBackWithoutHelper: whenever Claude Code's config does not say which
// binary the user-scope entry runs, setup does what it did before it read the file: unchanged.
func TestRegisterClaudeCodeHTTPFallsBackWithoutHelper(t *testing.T) {
	old := httpEntry("'/old/whatsapp-mcp' headers")
	for name, config := range map[string]string{
		"missing":                    filepath.Join(t.TempDir(), ".claude.json"),
		"unreadable":                 t.TempDir(),
		"malformed":                  writeConfig(t, `{"mcpServers": {"whatsapp": `+old+`,}}`),
		"not an object":              writeConfig(t, `[]`),
		"no mcpServers":              writeConfig(t, `{"numStartups": 3}`),
		"mcpServers not an object":   writeConfig(t, `{"mcpServers": []}`),
		"no whatsapp entry":          writeConfig(t, `{"mcpServers": {}}`),
		"entry not an object":        claudeConfig(t, `"x"`),
		"no headersHelper":           claudeConfig(t, `{"type": "http", "url": "`+testURL+`"}`),
		"headersHelper not a string": claudeConfig(t, `{"type": "http", "url": "`+testURL+`", "headersHelper": 1}`),
		"another url":                claudeConfig(t, strings.Replace(old, testURL, "http://127.0.0.1:1/mcp", 1)),
		"helper of another form":     claudeConfig(t, httpEntry("sh -c '/old/whatsapp-mcp headers'")),
		"helper on PATH":             claudeConfig(t, httpEntry("whatsapp-mcp headers")),
		"quoted helper on PATH":      claudeConfig(t, httpEntry("'whatsapp-mcp' headers")),
		"helper not headers":         claudeConfig(t, httpEntry("'/old/whatsapp-mcp' connect")),
		"only in local scope":        writeConfig(t, `{"mcpServers": {}, "projects": {"`+testHome+`": {"mcpServers": {"whatsapp": `+old+`}}}}`),
	} {
		t.Run(name, func(t *testing.T) {
			r := registered(httpGetOutput("user", testURL))

			got, err := RegisterClaudeCode(r.run, foundClaude, testHome, config, testBin, HTTP)
			require.NoError(t, err)
			require.Equal(t, Unchanged, got)
			require.Equal(t, []string{getLine}, r.calls)
		})
	}
}

// TestRegisterClaudeCodeHTTPIgnoresHelperWhenAnotherScopeWins: the entry Claude Code uses is in local or
// project scope, so the user-scope entry in the config file is not what runs and is left as it is.
func TestRegisterClaudeCodeHTTPIgnoresHelperWhenAnotherScopeWins(t *testing.T) {
	for _, scope := range []string{localScope, projectScope} {
		t.Run(scope, func(t *testing.T) {
			r := registered(httpGetOutput(scope, testURL))

			got, err := RegisterClaudeCode(r.run, foundClaude, testHome, claudeConfig(t, httpEntry("'/old/whatsapp-mcp' headers")), testBin, HTTP)
			require.NoError(t, err)
			require.Equal(t, Unchanged, got)
			require.Equal(t, []string{getLine}, r.calls)
		})
	}
}

func TestClaudeCodeConfig(t *testing.T) {
	require.Equal(t, "/Users/someone/.claude.json", ClaudeCodeConfig(testHome, ""))
	require.Equal(t, "/elsewhere/claude/.claude.json", ClaudeCodeConfig(testHome, "/elsewhere/claude"))
	require.Equal(t, "/Users/someone/rel/.claude.json", ClaudeCodeConfig(testHome, "rel"),
		"setup runs claude from home, so a relative CLAUDE_CONFIG_DIR is relative to home")
}

// TestSecretSettingsURLNamesAHeading keeps the link in setup's message pointing at a real section. Keep
// the guide's repository path (docs/troubleshooting.md) in the ReadFile call, so a pull request that
// edits the guide still runs this test.
func TestSecretSettingsURLNamesAHeading(t *testing.T) {
	data, err := os.ReadFile("../../docs/troubleshooting.md")
	require.NoError(t, err)
	_, anchor, _ := strings.Cut(secretSettingsURL, "#")
	require.Equal(t, "setup-left-claude-codes-entry-alone-because-it-may-hold-a-secret", anchor)
	require.Contains(t, string(data), "\n### Setup left Claude Code's entry alone because it may hold a secret\n")
}
