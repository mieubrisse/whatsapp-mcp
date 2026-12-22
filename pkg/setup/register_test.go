package setup

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	testBin    = "/opt/homebrew/bin/whatsapp-mcp"
	testClaude = "/usr/local/bin/claude"
	testHome   = "/Users/someone"
	// testConfig is Claude Code's user config file in testHome, which does not exist.
	testConfig = testHome + "/.claude.json"
	getLine    = testClaude + " mcp get whatsapp"
	removeLine = testClaude + " mcp remove -s user whatsapp"
	addLine    = testClaude + " mcp add -s user whatsapp -- " + testBin + " serve"
	notFound   = `No MCP server named "whatsapp". Configured servers: github`
)

// reply is what a fake command prints and returns.
type reply struct {
	stdout, stderr string
	err            error
}

// recorder stands in for running commands; replies maps a joined command line to its reply.
type recorder struct {
	calls   []string
	dirs    []string
	replies map[string]reply
}

func (r *recorder) run(dir, name string, args ...string) (stdout, stderr []byte, err error) {
	line := strings.Join(append([]string{name}, args...), " ")
	r.calls = append(r.calls, line)
	r.dirs = append(r.dirs, dir)
	rep := r.replies[line]
	return []byte(rep.stdout), []byte(rep.stderr), rep.err
}

// foundClaude is a lookPath that finds claude at testClaude.
func foundClaude(string) (string, error) { return testClaude, nil }

// getOutput is what `claude mcp get whatsapp` prints (Claude Code 2.1.341) for a stdio server.
// scope is "user", "local" or "project"; env lines are KEY=value.
func getOutput(scope, command, args string, env ...string) string {
	out := "whatsapp:\n  Scope: " + scopeLabels[scope] + "\n  Status: ✔ Connected\n  Type: stdio\n  Command: " + command +
		"\n  Args: " + args + "\n"
	if len(env) > 0 {
		out += "  Environment:\n"
		for _, e := range env {
			out += "    " + e + "\n"
		}
	}
	return out + "\nTo remove this server, run: claude mcp remove whatsapp -s " + scope + "\n"
}

const (
	localScope   = "local"
	projectScope = "project"
)

// scopeLabels is how `claude mcp get` names each scope on its Scope line.
var scopeLabels = map[string]string{
	"user":       "User config (available in all your projects)",
	localScope:   "Local config (private to you in this project)",
	projectScope: "Project config (shared via .mcp.json)",
}

func registered(out string) *recorder {
	return &recorder{replies: map[string]reply{getLine: {stdout: out}}}
}

func TestRegisterClaudeCodeMissingCLI(t *testing.T) {
	r := &recorder{}
	lookPath := func(string) (string, error) { return "", errors.New("executable file not found in $PATH") }

	got, err := RegisterClaudeCode(r.run, lookPath, testHome, testConfig, testBin, Stdio)
	require.ErrorContains(t, err, "claude")
	require.Equal(t, Unchanged, got)
	require.Empty(t, r.calls)
}

func TestRegisterClaudeCodeAddsWhenAbsent(t *testing.T) {
	r := &recorder{replies: map[string]reply{getLine: {stderr: notFound, err: errors.New("exit status 1")}}}

	got, err := RegisterClaudeCode(r.run, foundClaude, testHome, testConfig, testBin, Stdio)
	require.NoError(t, err)
	require.Equal(t, Added, got)
	require.Equal(t, []string{getLine, addLine}, r.calls)
}

func TestRegisterClaudeCodeRunsGetFromHome(t *testing.T) {
	r := registered(getOutput("user", testBin, "serve"))

	_, err := RegisterClaudeCode(r.run, foundClaude, testHome, testConfig, testBin, Stdio)
	require.NoError(t, err)
	require.Equal(t, []string{testHome}, r.dirs, "local scope depends on the working directory, so get runs from home")
}

func TestRegisterClaudeCodeReportsGetFailure(t *testing.T) {
	r := &recorder{replies: map[string]reply{getLine: {stderr: "permission denied reading config", err: errors.New("exit status 1")}}}

	_, err := RegisterClaudeCode(r.run, foundClaude, testHome, testConfig, testBin, Stdio)
	require.ErrorContains(t, err, "permission denied reading config")
	require.Equal(t, []string{getLine}, r.calls, "nothing is added when get fails for another reason")
}

func TestRegisterClaudeCodeSkipsWhenRegistered(t *testing.T) {
	r := registered(getOutput("user", testBin, "serve"))

	got, err := RegisterClaudeCode(r.run, foundClaude, testHome, testConfig, testBin, Stdio)
	require.NoError(t, err)
	require.Equal(t, Unchanged, got)
	require.Equal(t, []string{getLine}, r.calls)
}

func TestRegisterClaudeCodeKeepsExtraArgsWhenCurrent(t *testing.T) {
	r := registered(getOutput("user", testBin, "serve --state-dir /Users/someone/state", "LOGLEVEL=debug"))

	got, err := RegisterClaudeCode(r.run, foundClaude, testHome, testConfig, testBin, Stdio)
	require.NoError(t, err)
	require.Equal(t, Unchanged, got)
	require.Equal(t, []string{getLine}, r.calls)
}

// TestRegisterClaudeCodeKeepsStaleCommandWithEnv: adding the entry again would put its environment
// values on claude's command line, where other users of the Mac can see them, so setup leaves it alone,
// names the variables and never their values, and says where the manual steps are.
func TestRegisterClaudeCodeKeepsStaleCommandWithEnv(t *testing.T) {
	for name, args := range map[string]string{
		"serve": serveArg, "more arguments": serveArg + " --state-dir /Users/someone/state", "no arguments": "",
	} {
		t.Run(name, func(t *testing.T) {
			r := registered(getOutput("user", "/old/whatsapp-mcp", args, "API_TOKEN=invented-1", "PATH=/invented/bin:/usr/bin"))

			got, err := RegisterClaudeCode(r.run, foundClaude, testHome, testConfig, testBin, Stdio)
			require.Equal(t, Unchanged, got)
			require.ErrorContains(t, err, "/old/whatsapp-mcp")
			require.ErrorContains(t, err, testBin)
			require.ErrorContains(t, err, "API_TOKEN, PATH")
			require.ErrorContains(t, err, testConfig)
			require.ErrorContains(t, err, secretSettingsURL)
			require.NotContains(t, err.Error(), "invented-1", "an environment value never appears in setup's output")
			require.NotContains(t, err.Error(), "/invented/bin", "an environment value never appears in setup's output")
			require.Equal(t, []string{getLine}, r.calls, "nothing is removed or added")
		})
	}
}

// TestRegisterClaudeCodeReplacesStaleCommandKeepingPath: PATH, which the configuration guide tells stdio
// users to set, is not a secret, so an entry whose only variable is PATH is updated and keeps it.
func TestRegisterClaudeCodeReplacesStaleCommandKeepingPath(t *testing.T) {
	r := registered(getOutput("user", "/old/whatsapp-mcp", serveArg, "PATH=/invented/bin:/usr/bin"))

	got, err := RegisterClaudeCode(r.run, foundClaude, testHome, testConfig, testBin, Stdio)
	require.NoError(t, err)
	require.Equal(t, Updated, got)
	require.Equal(t, []string{
		getLine,
		removeLine,
		testClaude + " mcp add -s user whatsapp -e PATH=/invented/bin:/usr/bin -- " + testBin + " serve",
	}, r.calls)
}

// TestRegisterClaudeCodeKeepsStaleCommandWithPathAndMore: PATH alongside any other variable, or a PATH
// whose value claude mcp get hid, is left alone like any other variable, and no value is printed.
func TestRegisterClaudeCodeKeepsStaleCommandWithPathAndMore(t *testing.T) {
	for name, env := range map[string][]string{
		"PATH and another":  {"PATH=/invented/bin", "LOGLEVEL=invented-2"},
		"redacted PATH":     {"PATH=[REDACTED]"},
		"PATH in lowercase": {"path=/invented/bin"},
		"two PATHs":         {"PATH=/invented/bin", "PATH=/invented/other"},
		"empty PATH":        {"PATH="},
		"relative element":  {"PATH=/invented/bin:invented/other"},
		"empty element":     {"PATH=/invented/bin::/invented/other"},
		"masked PATH":       {"PATH=*****"},
	} {
		t.Run(name, func(t *testing.T) {
			r := registered(getOutput("user", "/old/whatsapp-mcp", serveArg, env...))

			got, err := RegisterClaudeCode(r.run, foundClaude, testHome, testConfig, testBin, Stdio)
			require.Equal(t, Unchanged, got)
			require.ErrorContains(t, err, secretSettingsURL)
			for _, v := range []string{"/invented/bin", "invented-2", "[REDACTED]", "/invented/other"} {
				require.NotContains(t, err.Error(), v, "an environment value never appears in setup's output")
			}
			require.Equal(t, []string{getLine}, r.calls, "nothing is removed or added")
		})
	}
}

// TestRegisterClaudeCodeRefusesStaleCommandWithExtraArgsKeepingPath: the command setup prints for an
// entry with more arguments keeps a PATH it could carry over, quoted for a shell.
func TestRegisterClaudeCodeRefusesStaleCommandWithExtraArgsKeepingPath(t *testing.T) {
	r := registered(getOutput("user", "/old/whatsapp-mcp", serveArg+" --state-dir /Users/someone/state", "PATH=/invented/my bin:/usr/bin"))

	got, err := RegisterClaudeCode(r.run, foundClaude, testHome, testConfig, testBin, Stdio)
	require.Equal(t, Unchanged, got)
	require.ErrorContains(t, err, `claude mcp add -s user whatsapp -e 'PATH=/invented/my bin:/usr/bin' -- '`+testBin+`' serve`)
	require.Equal(t, []string{getLine}, r.calls)
}

// TestRegisterClaudeCodeKeepsCurrentCommandWithoutServeAndEnv: the entry runs this whatsapp-mcp but
// without serve, so the message says serve is missing rather than that the path differs.
func TestRegisterClaudeCodeKeepsCurrentCommandWithoutServeAndEnv(t *testing.T) {
	r := registered(getOutput("user", testBin, "", "API_TOKEN=invented-1"))

	got, err := RegisterClaudeCode(r.run, foundClaude, testHome, testConfig, testBin, Stdio)
	require.Equal(t, Unchanged, got)
	require.ErrorContains(t, err, "without the argument \"serve\"")
	require.ErrorContains(t, err, `"args"`)
	require.NotContains(t, err.Error(), "not this whatsapp-mcp")
	require.NotContains(t, err.Error(), "invented-1")
	require.ErrorContains(t, err, secretSettingsURL)
	require.Equal(t, []string{getLine}, r.calls)
}

// TestRegisterClaudeCodeStdioNeverPutsEnvOnACommandLine: whatever entry setup finds, no command it runs
// carries an environment variable.
func TestRegisterClaudeCodeStdioNeverPutsEnvOnACommandLine(t *testing.T) {
	for _, out := range []string{
		getOutput("user", "/old/whatsapp-mcp", "serve", "API_TOKEN=invented-1"),
		getOutput("user", testBin, "serve", "API_TOKEN=invented-1"),
		getOutput("user", "/old/whatsapp-mcp", "", "API_TOKEN=invented-1"),
	} {
		r := registered(out)
		_, _ = RegisterClaudeCode(r.run, foundClaude, testHome, testConfig, testBin, Stdio)
		for _, call := range r.calls {
			require.NotContains(t, call, "invented-1")
			require.NotContains(t, call, " -e ")
		}
	}
}

func TestRegisterClaudeCodeRefusesStaleCommandWithExtraArgs(t *testing.T) {
	const bin = "/Users/some one/bin/whatsapp-mcp"
	r := registered(getOutput("user", "/old/whatsapp-mcp", "serve --state-dir /Users/someone/my state"))

	got, err := RegisterClaudeCode(r.run, foundClaude, testHome, testConfig, bin, Stdio)
	require.Equal(t, Unchanged, got)
	require.ErrorContains(t, err, "claude mcp remove whatsapp -s user")
	require.ErrorContains(t, err, `claude mcp add -s user whatsapp -- '`+bin+`' serve`)
	_, appended, found := strings.Cut(err.Error(), "quoting any that contain spaces: ")
	require.True(t, found, err.Error())
	require.Equal(t, "--state-dir /Users/someone/my state", appended, "only the arguments after serve are to be appended")
	require.Equal(t, []string{getLine}, r.calls, "arguments cannot be rebuilt exactly from get's output, so nothing is changed")
}

func TestRegisterClaudeCodeRefusesStaleCommandNotRunningServe(t *testing.T) {
	r := registered(getOutput("user", "/old/whatsapp-mcp", "foo serve"))

	got, err := RegisterClaudeCode(r.run, foundClaude, testHome, testConfig, testBin, Stdio)
	require.Equal(t, Unchanged, got)
	require.ErrorContains(t, err, `"foo serve"`)
	require.ErrorContains(t, err, "do not start with \"serve\"")
	require.NotContains(t, err.Error(), "append", "there is nothing safe to append after serve")
	require.Equal(t, []string{getLine}, r.calls)
}

func TestRegisterClaudeCodeReplacesStaleCommandWithNoArgs(t *testing.T) {
	r := registered(getOutput("user", "/old/whatsapp-mcp", ""))

	got, err := RegisterClaudeCode(r.run, foundClaude, testHome, testConfig, testBin, Stdio)
	require.NoError(t, err)
	require.Equal(t, Updated, got)
	require.Equal(t, []string{getLine, removeLine, addLine}, r.calls)
}

func TestRegisterClaudeCodeLeavesOtherScopes(t *testing.T) {
	for _, scope := range []string{"local", "project"} {
		t.Run(scope, func(t *testing.T) {
			r := registered(getOutput(scope, "/old/whatsapp-mcp", "serve"))

			got, err := RegisterClaudeCode(r.run, foundClaude, testHome, testConfig, testBin, Stdio)
			require.Equal(t, Unchanged, got)
			require.ErrorContains(t, err, scope)
			require.ErrorContains(t, err, "claude mcp remove whatsapp -s "+scope)
			require.Equal(t, []string{getLine}, r.calls, "the user scope is not touched while another scope wins")
		})
	}
}

func TestRegisterClaudeCodeCurrentInLocalScope(t *testing.T) {
	r := registered(getOutput("local", testBin, "serve"))

	got, err := RegisterClaudeCode(r.run, foundClaude, testHome, testConfig, testBin, Stdio)
	require.NoError(t, err)
	require.Equal(t, Unchanged, got)
	require.Equal(t, []string{getLine}, r.calls)
}

func TestRegisterClaudeCodeReportsRemoveFailure(t *testing.T) {
	r := registered(getOutput("user", "/old/whatsapp-mcp", "serve"))
	r.replies[removeLine] = reply{stderr: "config file is locked", err: errors.New("exit status 1")}

	_, err := RegisterClaudeCode(r.run, foundClaude, testHome, testConfig, testBin, Stdio)
	require.ErrorContains(t, err, "config file is locked")
	require.Equal(t, []string{getLine, removeLine}, r.calls)
}

func TestRegisterClaudeCodeReportsAddFailure(t *testing.T) {
	r := &recorder{replies: map[string]reply{
		getLine: {stderr: notFound, err: errors.New("exit status 1")},
		addLine: {stderr: "invalid server name", err: errors.New("exit status 2")},
	}}

	_, err := RegisterClaudeCode(r.run, foundClaude, testHome, testConfig, testBin, Stdio)
	require.ErrorContains(t, err, "invalid server name")
}

func TestRegisterClaudeCodeAddFailsAfterRemove(t *testing.T) {
	r := registered(getOutput("user", "/old/whatsapp-mcp", "serve"))
	r.replies[addLine] = reply{stderr: "disk full", err: errors.New("exit status 2")}

	_, err := RegisterClaudeCode(r.run, foundClaude, testHome, testConfig, testBin, Stdio)
	require.ErrorContains(t, err, "removed")
	require.ErrorContains(t, err, "disk full")
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(b)
}

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "mcp.json")
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	return path
}

func TestRegisterJSONClientPreservesOtherKeys(t *testing.T) {
	path := writeConfig(t, `{
  "globalShortcut": "Ctrl+Space",
  "mcpServers": {
    "github": {"command": "gh-mcp", "args": ["stdio"], "env": {"TOKEN": "x"}}
  }
}`)

	got, _, err := RegisterJSONClient(path, testBin, Stdio)
	require.NoError(t, err)
	require.Equal(t, Added, got)
	require.JSONEq(t, `{
  "globalShortcut": "Ctrl+Space",
  "mcpServers": {
    "github": {"command": "gh-mcp", "args": ["stdio"], "env": {"TOKEN": "x"}},
    "whatsapp": {"command": "`+testBin+`", "args": ["serve"]}
  }
}`, readFile(t, path))
}

func TestRegisterJSONClientKeepsHTMLCharactersAsWritten(t *testing.T) {
	path := writeConfig(t, `{"mcpServers": {"web": {"command": "x", "args": ["--url", "https://a.example/?q=1&r=<2>"]}}}`)

	_, _, err := RegisterJSONClient(path, testBin, Stdio)
	require.NoError(t, err)
	require.Contains(t, readFile(t, path), `https://a.example/?q=1&r=<2>`)
}

func TestRegisterJSONClientIdempotent(t *testing.T) {
	path := writeConfig(t, `{"mcpServers": {"other": {"command": "x"}}}`)

	got, _, err := RegisterJSONClient(path, testBin, Stdio)
	require.NoError(t, err)
	require.Equal(t, Added, got)
	first := readFile(t, path)
	require.NoError(t, os.Remove(path+".bak"))

	got, backup, err := RegisterJSONClient(path, testBin, Stdio)
	require.NoError(t, err)
	require.Equal(t, Unchanged, got)
	require.Empty(t, backup)
	require.Equal(t, first, readFile(t, path))
	require.NoFileExists(t, path+".bak", "nothing is backed up when nothing is written")
}

func TestRegisterJSONClientKeepsEntrySettings(t *testing.T) {
	path := writeConfig(t, `{"mcpServers": {"whatsapp": {
  "command": "/old/whatsapp-mcp",
  "args": ["serve", "--state-dir", "/Users/someone/my state"],
  "env": {"LOGLEVEL": "debug"},
  "disabled": false
}}}`)

	got, _, err := RegisterJSONClient(path, testBin, Stdio)
	require.NoError(t, err)
	require.Equal(t, Updated, got)
	require.JSONEq(t, `{"mcpServers": {"whatsapp": {
  "command": "`+testBin+`",
  "args": ["serve", "--state-dir", "/Users/someone/my state"],
  "env": {"LOGLEVEL": "debug"},
  "disabled": false
}}}`, readFile(t, path))
}

func TestRegisterJSONClientUnchangedWithExtraArgs(t *testing.T) {
	body := `{"mcpServers": {"whatsapp": {"command": "` + testBin + `", "args": ["serve", "--state-dir", "/s"], "env": {"A": "1"}}}}`
	path := writeConfig(t, body)

	got, _, err := RegisterJSONClient(path, testBin, Stdio)
	require.NoError(t, err)
	require.Equal(t, Unchanged, got)
	require.Equal(t, body, readFile(t, path))
}

func TestRegisterJSONClientRefusesArgsNotStartingWithServe(t *testing.T) {
	body := `{"mcpServers": {"whatsapp": {"command": "/old/whatsapp-mcp", "args": ["backup"]}}}`
	path := writeConfig(t, body)

	got, _, err := RegisterJSONClient(path, testBin, Stdio)
	require.Equal(t, Unchanged, got)
	require.ErrorContains(t, err, path)
	require.ErrorContains(t, err, "serve")
	require.Equal(t, body, readFile(t, path))
}

func TestRegisterJSONClientRefusesArgsNotAList(t *testing.T) {
	body := `{"mcpServers": {"whatsapp": {"command": "/old/whatsapp-mcp", "args": "serve"}}}`
	path := writeConfig(t, body)

	got, _, err := RegisterJSONClient(path, testBin, Stdio)
	require.Equal(t, Unchanged, got)
	require.ErrorContains(t, err, "must be a list")
	require.Equal(t, body, readFile(t, path))
}

func TestRegisterJSONClientAddsServeWhenArgsMissing(t *testing.T) {
	path := writeConfig(t, `{"mcpServers": {"whatsapp": {"command": "/old/whatsapp-mcp", "env": {"A": "1"}}}}`)

	got, _, err := RegisterJSONClient(path, testBin, Stdio)
	require.NoError(t, err)
	require.Equal(t, Updated, got)
	require.JSONEq(t, `{"mcpServers": {"whatsapp": {"command": "`+testBin+`", "args": ["serve"], "env": {"A": "1"}}}}`, readFile(t, path))
}

func TestRegisterJSONClientRefusesRemoteEntry(t *testing.T) {
	body := `{"mcpServers": {"whatsapp": {"url": "https://example.invalid/mcp"}}}`
	path := writeConfig(t, body)

	got, _, err := RegisterJSONClient(path, testBin, Stdio)
	require.Equal(t, Unchanged, got)
	require.ErrorContains(t, err, "url")
	require.Equal(t, body, readFile(t, path))
}

func TestRegisterJSONClientErrorsDoNotNameGoTypes(t *testing.T) {
	path := writeConfig(t, `{"mcpServers": []}`)

	_, _, err := RegisterJSONClient(path, testBin, Stdio)
	require.ErrorContains(t, err, "array")
	require.NotContains(t, err.Error(), "map[")
	require.NotContains(t, err.Error(), "Go value")
}

func TestRegisterJSONClientKeepsFirstBackup(t *testing.T) {
	original := `{"mcpServers": {"whatsapp": {"command": "/first/whatsapp-mcp", "args": ["serve"]}}}`
	path := writeConfig(t, original)

	_, backup, err := RegisterJSONClient(path, testBin, Stdio)
	require.NoError(t, err)
	require.Equal(t, path+".bak", backup)

	second := `{"mcpServers": {"whatsapp": {"command": "/second/whatsapp-mcp", "args": ["serve"]}}}`
	require.NoError(t, os.WriteFile(path, []byte(second), 0o600))
	got, backup, err := RegisterJSONClient(path, testBin, Stdio)
	require.NoError(t, err)
	require.Equal(t, Updated, got)
	require.Equal(t, path+".bak", backup, "the existing backup still holds the original, so its path is returned")
	require.Equal(t, original, readFile(t, path+".bak"))
}

func TestRegisterJSONClientRefusesUnparseable(t *testing.T) {
	for name, body := range map[string]string{
		"invalid JSON":           `{"mcpServers": {,}`,
		"not an object":          `["mcpServers"]`,
		"mcpServers not object":  `{"mcpServers": []}`,
		"null":                   `null`,
		"trailing garbage":       `{} {}`,
		"whatsapp not an object": `{"mcpServers": {"whatsapp": "serve"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			path := writeConfig(t, body)

			got, _, err := RegisterJSONClient(path, testBin, Stdio)
			require.ErrorContains(t, err, path)
			require.Equal(t, Unchanged, got)
			require.Equal(t, body, readFile(t, path))
			require.NoFileExists(t, path+".bak")
		})
	}
}

func TestRegisterJSONClientExplainsComments(t *testing.T) {
	path := writeConfig(t, "{\n  // my servers\n  \"mcpServers\": {}\n}")

	_, _, err := RegisterJSONClient(path, testBin, Stdio)
	require.ErrorContains(t, err, "comments")
}

func TestRegisterJSONClientCreatesMissingFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), ".cursor")
	path := filepath.Join(dir, "mcp.json")

	got, backup, err := RegisterJSONClient(path, testBin, Stdio)
	require.NoError(t, err)
	require.Equal(t, Added, got)
	require.Empty(t, backup)
	require.JSONEq(t, `{"mcpServers": {"whatsapp": {"command": "`+testBin+`", "args": ["serve"]}}}`, readFile(t, path))
	requireMode(t, path, 0o600)
	requireMode(t, dir, 0o700)
}

func TestRegisterJSONClientTreatsEmptyFileAsEmptyConfig(t *testing.T) {
	path := writeConfig(t, "  \n")

	got, _, err := RegisterJSONClient(path, testBin, Stdio)
	require.NoError(t, err)
	require.Equal(t, Added, got)
	require.JSONEq(t, `{"mcpServers": {"whatsapp": {"command": "`+testBin+`", "args": ["serve"]}}}`, readFile(t, path))
}

func TestRegisterJSONClientBacksUpBeforeRewriting(t *testing.T) {
	body := `{"mcpServers": {"other": {"command": "x"}}}`
	path := writeConfig(t, body)
	require.NoError(t, os.Chmod(path, 0o640))

	_, backup, err := RegisterJSONClient(path, testBin, Stdio)
	require.NoError(t, err)
	require.Equal(t, path+".bak", backup)
	require.Equal(t, body, readFile(t, backup))
	requireMode(t, backup, 0o640)
}

func TestRegisterJSONClientReplacesRatherThanOverwrites(t *testing.T) {
	path := writeConfig(t, `{}`)
	before, err := os.Stat(path)
	require.NoError(t, err)

	_, _, err = RegisterJSONClient(path, testBin, Stdio)
	require.NoError(t, err)
	after, err := os.Stat(path)
	require.NoError(t, err)
	require.False(t, os.SameFile(before, after), "the new config is renamed into place, never written over the old one")
}

func TestRegisterJSONClientFailsCleanlyInReadOnlyDir(t *testing.T) {
	body := `{"mcpServers": {}}`
	path := writeConfig(t, body)
	dir := filepath.Dir(path)
	require.NoError(t, os.Chmod(dir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	_, _, err := RegisterJSONClient(path, testBin, Stdio)
	require.ErrorContains(t, err, path)
	require.Equal(t, body, readFile(t, path))
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1, "no temporary or backup files are left behind")
}

func TestRegisterJSONClientKeepsModeAndSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "dotfiles-mcp.json")
	require.NoError(t, os.WriteFile(target, []byte(`{}`), 0o644)) //nolint:gosec // a readable mode the write must keep
	link := filepath.Join(dir, "mcp.json")
	require.NoError(t, os.Symlink(target, link))

	got, _, err := RegisterJSONClient(link, testBin, Stdio)
	require.NoError(t, err)
	require.Equal(t, Added, got)

	info, err := os.Lstat(link)
	require.NoError(t, err)
	require.NotZero(t, info.Mode()&os.ModeSymlink, "the symlink must survive")
	requireMode(t, target, 0o644)
	require.Contains(t, readFile(t, target), testBin)
}

func TestRegisterJSONClientRefusesDanglingSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "dotfiles", "mcp.json")
	link := filepath.Join(dir, "mcp.json")
	require.NoError(t, os.Symlink(target, link))

	_, _, err := RegisterJSONClient(link, testBin, Stdio)
	require.ErrorContains(t, err, target)
	info, err := os.Lstat(link)
	require.NoError(t, err)
	require.NotZero(t, info.Mode()&os.ModeSymlink, "the dangling symlink is left as it was")
	require.NoFileExists(t, target)
}
