package setup

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/swade1987/whatsapp-mcp/pkg/localhttp"
)

// Outcome says what a registration step did, so setup can tell the user.
type Outcome string

const (
	// Unchanged means the client already had the right entry and nothing was written.
	Unchanged Outcome = "unchanged"
	// Added means the client had no whatsapp entry and one was added.
	Added Outcome = "added"
	// Updated means the client's whatsapp entry ran another binary and now runs this one.
	Updated Outcome = "updated"
	// Switched means the client ran whatsapp-mcp itself (stdio) and now reaches the local HTTP server,
	// so the permissions macOS gave the client app for whatsapp-mcp are no longer needed.
	Switched Outcome = "switched from running whatsapp-mcp itself to the local server"
)

// Transport is how an MCP client reaches whatsapp-mcp.
type Transport int

const (
	// Stdio has every client run `<bin> serve`, so each client app needs the macOS permissions.
	Stdio Transport = iota
	// HTTP has Claude Code connect to the local server at ServerURL, with the token from
	// `<bin> headers`, and the other clients run `<bin> connect`, which forwards to that server.
	HTTP
)

// ServerURL is the local server's MCP endpoint, as clients reach it.
const ServerURL = "http://" + localhttp.DefaultAddr + localhttp.MCPPath

const (
	// serverName is the name whatsapp-mcp is registered under in every MCP client.
	serverName = "whatsapp"
	// userScope is the Claude Code scope setup registers in.
	userScope = "user"
	// serveArg is the subcommand every client runs with Stdio.
	serveArg = "serve"
	// connectArg is the subcommand Claude Desktop and Cursor run with HTTP.
	connectArg = "connect"
)

// Runner runs name with args in dir and returns what it wrote to standard output and standard error.
type Runner func(dir, name string, args ...string) (stdout, stderr []byte, err error)

// RegisterClaudeCode registers whatsapp-mcp with Claude Code in user scope. With Stdio the entry runs
// bin, as `claude mcp add -s user whatsapp -- <bin> serve`. With HTTP it is added with
// `claude mcp add-json --scope user whatsapp '{"type":"http","url":ServerURL,"headersHelper":"'<bin>' headers"}'`.
// lookPath finds a command on PATH; home is the directory `claude mcp get` runs from, because which
// local-scope entry it reports depends on it.
//
// An existing entry is handled by its scope and contents, as `claude mcp get whatsapp` reports them.
// With Stdio:
//   - In user scope, running bin with serve as its first argument: unchanged, whatever else it sets.
//   - In user scope, running another binary with exactly `serve`, or with no arguments (which includes
//     an HTTP entry): removed and added again for bin, keeping its environment variables, and the
//     outcome is Updated.
//   - In user scope, with arguments that do not start with serve: left alone, and the error says so.
//   - In user scope, running another binary with more arguments: left alone, and the error gives the
//     commands to update it by hand. get prints arguments joined by spaces, so an argument that
//     contains a space (such as a path under Application Support) cannot be rebuilt exactly.
//
// With HTTP:
//   - An entry whose URL is ServerURL, in any scope: unchanged. get does not print the headersHelper,
//     so it is not compared.
//   - In user scope, running any binary with exactly `serve`, or with no arguments, and no environment
//     variables: removed and added as an HTTP entry, and the outcome is Switched.
//   - In user scope, anything else (a stdio entry with more arguments or environment variables, which
//     the server would not get, or another URL): left alone, and the error says how to replace it or
//     keep it with `whatsapp-mcp setup --stdio`.
//
// With either, an entry in local or project scope wins over user scope, so the user scope is not
// touched. If that entry is stale, the error names its scope and the command to remove it.
//
// If the claude CLI is missing, nothing is run and the error names it. Errors include claude's stderr.
func RegisterClaudeCode(run Runner, lookPath func(string) (string, error), home, bin string, transport Transport) (Outcome, error) {
	claude, err := lookPath("claude")
	if err != nil {
		return Unchanged, fmt.Errorf("the claude command was not found on PATH, so Claude Code cannot be registered; "+
			"install Claude Code first: %w", err)
	}
	add, addCmd := func(env []string) []string { return addArgs(bin, env) }, "claude mcp add"
	if transport == HTTP {
		add, addCmd = func([]string) []string { return addJSONArgs(bin) }, "claude mcp add-json"
	}
	out, errOut, err := run(home, claude, "mcp", "get", serverName)
	if err != nil {
		if !bytes.Contains(errOut, []byte("No MCP server named")) {
			return Unchanged, commandError("claude mcp get "+serverName, errOut, err)
		}
		if _, errOut, err := run(home, claude, add(nil)...); err != nil {
			return Unchanged, commandError(addCmd, errOut, err)
		}
		return Added, nil
	}

	e := parseMCPGet(out)
	outcome, err := claudeCodeChange(&e, bin, transport)
	if err != nil || outcome == Unchanged {
		return outcome, err
	}
	if _, errOut, err := run(home, claude, "mcp", "remove", "-s", "user", serverName); err != nil {
		return Unchanged, commandError("claude mcp remove -s user "+serverName, errOut, err)
	}
	if _, errOut, err := run(home, claude, add(e.env)...); err != nil {
		return Unchanged, fmt.Errorf("the old whatsapp entry was removed from Claude Code, but adding the new one failed; "+
			"run setup again: %w", commandError(addCmd, errOut, err))
	}
	return outcome, nil
}

// claudeCodeChange decides what RegisterClaudeCode does to the existing entry e: nothing (Unchanged,
// or an error saying why it was left alone), or remove it and add the new one (Updated or Switched).
func claudeCodeChange(e *mcpEntry, bin string, transport Transport) (Outcome, error) {
	if transport == HTTP {
		return claudeCodeHTTPChange(e)
	}
	runsServe := e.args == serveArg || strings.HasPrefix(e.args, serveArg+" ")
	switch {
	case e.command == bin && runsServe:
		return Unchanged, nil
	case e.scope != userScope:
		return Unchanged, otherScopeError(e)
	case e.args != "" && !runsServe:
		return Unchanged, fmt.Errorf("the whatsapp server registered with Claude Code runs %q with arguments %q, which do not start "+
			"with %q, so setup cannot tell what it runs and left it alone; remove it with `claude mcp remove whatsapp -s user` "+
			"and run setup again", e.command, e.args, serveArg)
	case e.args != "" && e.args != serveArg:
		return Unchanged, fmt.Errorf("the whatsapp server registered with Claude Code runs %q with arguments %q, so setup left it alone "+
			"rather than guess where one argument ends and the next begins. To update it, run `claude mcp remove whatsapp -s user`, "+
			"then `%s`, and before running that, append your other arguments to it, quoting any that contain spaces: %s "+
			"(the command shows your environment values, as claude mcp get does)",
			e.command, e.args, manualAdd(bin, e.env), strings.TrimPrefix(e.args, serveArg+" "))
	}
	return Updated, nil
}

// claudeCodeHTTPChange is claudeCodeChange for HTTP.
func claudeCodeHTTPChange(e *mcpEntry) (Outcome, error) {
	switch {
	case e.url == ServerURL:
		return Unchanged, nil
	case e.scope != userScope:
		return Unchanged, otherScopeError(e)
	case e.url == "" && (e.args == "" || e.args == serveArg) && len(e.env) == 0:
		return Switched, nil
	}
	what := e.describe()
	if e.url == "" && e.args != "" {
		what += fmt.Sprintf(" with arguments %q", e.args)
	}
	if len(e.env) > 0 {
		what += " with environment variables"
	}
	return Unchanged, fmt.Errorf("the whatsapp server registered with Claude Code %s, which switching it to the local server "+
		"would lose, so setup left it alone. To use the local server, run `claude mcp remove whatsapp -s user` and run setup "+
		"again; to keep Claude Code running whatsapp-mcp itself, run `whatsapp-mcp setup --stdio`", what)
}

// otherScopeError says why an entry in local or project scope, which wins over user scope, was left alone.
func otherScopeError(e *mcpEntry) error {
	return fmt.Errorf("the whatsapp server registered with Claude Code in %s scope %s and takes priority over "+
		"user scope, so setup left it alone; remove it with `claude mcp remove whatsapp -s %s` and run setup again",
		e.scope, e.describe(), e.scope)
}

// addJSONArgs is the argument list for `claude mcp add-json` registering the local server, with bin's
// headers subcommand as the headersHelper. Claude Code runs the helper through a shell, so bin is quoted.
func addJSONArgs(bin string) []string {
	cfg, _ := encode(struct { //nolint:errchkjson // three strings always encode
		Type          string `json:"type"`
		URL           string `json:"url"`
		HeadersHelper string `json:"headersHelper"`
	}{"http", ServerURL, shellQuote(bin) + " headers"}, "")
	return []string{"mcp", "add-json", "--scope", "user", serverName, string(cfg)}
}

// addArgs is the argument list for `claude mcp add` registering bin with env (KEY=value entries).
func addArgs(bin string, env []string) []string {
	args := []string{"mcp", "add", "-s", "user", serverName}
	for _, kv := range env {
		args = append(args, "-e", kv)
	}
	return append(args, "--", bin, serveArg)
}

// manualAdd is a shell command that adds bin with env (KEY=value entries) in user scope, each value single-quoted.
func manualAdd(bin string, env []string) string {
	cmd := "claude mcp add -s user " + serverName
	for _, kv := range env {
		cmd += " -e " + shellQuote(kv)
	}
	return cmd + " -- " + shellQuote(bin) + " " + serveArg
}

// shellQuote single-quotes s for a POSIX shell.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// commandError describes a failed command, including what it wrote to stderr.
func commandError(what string, stderr []byte, err error) error {
	if msg := strings.TrimSpace(string(stderr)); msg != "" {
		return fmt.Errorf("%s: %s: %w", what, msg, err)
	}
	return fmt.Errorf("%s: %w", what, err)
}

// mcpEntry is what `claude mcp get` reports about a server.
type mcpEntry struct {
	scope, command, args, url string
	env                       []string
}

// describe says what the entry runs or points at, for messages.
func (e *mcpEntry) describe() string {
	if e.url != "" {
		return "points at " + e.url
	}
	return fmt.Sprintf("runs %q", e.command)
}

// parseMCPGet reads the Scope, Command, Args, URL and Environment lines from `claude mcp get` output.
// The scope is "user", "local" or "project" (the first word of the Scope line, lower-cased).
func parseMCPGet(out []byte) mcpEntry {
	var e mcpEntry
	inEnv := false
	for _, line := range strings.Split(string(out), "\n") {
		indented := strings.HasPrefix(line, "    ")
		line = strings.TrimSpace(line)
		if inEnv && indented && line != "" {
			e.env = append(e.env, line)
			continue
		}
		inEnv = false
		if v, ok := strings.CutPrefix(line, "Scope:"); ok {
			if f := strings.Fields(v); len(f) > 0 {
				e.scope = strings.ToLower(f[0])
			}
		} else if v, ok := strings.CutPrefix(line, "URL:"); ok {
			e.url = strings.TrimSpace(v)
		} else if v, ok := strings.CutPrefix(line, "Command:"); ok {
			e.command = strings.TrimSpace(v)
		} else if v, ok := strings.CutPrefix(line, "Args:"); ok {
			e.args = strings.TrimSpace(v)
		} else if line == "Environment:" {
			inEnv = true
		}
	}
	return e
}

// RegisterJSONClient points mcpServers.whatsapp at bin in the JSON config at configPath, as used by
// Claude Desktop and Cursor: with Stdio it runs `<bin> serve`, and with HTTP `<bin> connect`.
//
// Only the entry's command is set, and args if it has none. Its other keys (env, for example) are
// kept, and so are args that start with the transport's subcommand. Switching transport rewrites
// args that are exactly the other subcommand: ["serve"] becomes ["connect"] with HTTP, an outcome of
// Switched, and ["connect"] becomes ["serve"] with Stdio. An existing entry with no args also counts as
// Switched with HTTP. An entry with other args, or a url (a remote server), is refused rather than
// rewritten. Everything else in the file is kept,
// though a rewritten file has its keys sorted and indented by two spaces, and a key that appears
// twice in an object keeps only its last value (as JSON parsers read it anyway).
//
// Before an existing file is first rewritten, it is copied to <file>.bak with the same mode. An existing
// .bak is never replaced, so it keeps the original config. Whenever an existing file is rewritten, the
// .bak's path is returned as backup, so the caller can say where the original is.
// The new file is written to a temporary file and renamed into place. A missing
// file is created with mode 0600, in a 0700 directory if that is missing too; an empty file counts as
// {}. A symlink is followed so the file it points to is updated; a symlink to a missing file is left
// alone. A file that cannot be read as a JSON object (including JSON with comments) is never
// changed, and the error names it.
func RegisterJSONClient(configPath, bin string, transport Transport) (outcome Outcome, backup string, err error) {
	target, existing, mode, err := readConfig(configPath)
	if err != nil {
		return Unchanged, "", err
	}
	root, servers, entry, had, err := decodeConfig(configPath, existing)
	if err != nil {
		return Unchanged, "", err
	}
	changed, switched, err := setEntry(entry, bin, transport)
	if err != nil {
		return Unchanged, "", fmt.Errorf("%s was left unchanged because its mcpServers.whatsapp entry %w", configPath, err)
	}
	if !changed {
		return Unchanged, "", nil
	}
	if servers[serverName], err = encode(entry, ""); err != nil {
		return Unchanged, "", err
	}
	if root["mcpServers"], err = encode(servers, ""); err != nil {
		return Unchanged, "", err
	}
	out, err := encode(root, "  ")
	if err != nil {
		return Unchanged, "", err
	}
	if backup, err = backUp(target, existing, mode); err != nil {
		return Unchanged, "", fmt.Errorf("back up %s: %w", configPath, err)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return Unchanged, backup, fmt.Errorf("create %s: %w", filepath.Dir(target), err)
	}
	if err := replaceFile(target, bytes.NewReader(append(out, '\n')), mode); err != nil {
		return Unchanged, backup, fmt.Errorf("write %s: %w", configPath, err)
	}
	switch {
	case !had:
		return Added, backup, nil
	case switched:
		return Switched, backup, nil
	}
	return Updated, backup, nil
}

// decodeConfig parses a client config into its top level, its mcpServers object and the whatsapp
// entry (empty, with had false, if there is none). Each must be a JSON object.
func decodeConfig(configPath string, existing []byte) (root, servers, entry map[string]json.RawMessage, had bool, err error) {
	unreadable := func(what string, err error) error {
		return fmt.Errorf("%s was left unchanged because %s could not be read as a JSON object (%v)", configPath, what, err)
	}
	root, servers, entry = map[string]json.RawMessage{}, map[string]json.RawMessage{}, map[string]json.RawMessage{}
	if len(bytes.TrimSpace(existing)) > 0 {
		if root, err = decodeObject(existing); err != nil {
			return nil, nil, nil, false, fmt.Errorf("%w; JSON with comments or trailing commas is not supported, "+
				"so fix or move the file and run setup again", unreadable("it", err))
		}
	}
	if raw, ok := root["mcpServers"]; ok {
		if servers, err = decodeObject(raw); err != nil {
			return nil, nil, nil, false, unreadable("its mcpServers entry", err)
		}
	}
	var raw json.RawMessage
	if raw, had = servers[serverName]; had {
		if entry, err = decodeObject(raw); err != nil {
			return nil, nil, nil, false, unreadable("its mcpServers.whatsapp entry", err)
		}
	}
	return root, servers, entry, had, nil
}

// setEntry points entry at bin for transport and reports whether it changed, and whether it switched
// from stdio to HTTP. args is set to the transport's subcommand if missing, kept if it starts with it,
// and replaced if it is exactly the other transport's. An entry for a remote server (url) or with
// other args is an error, since rewriting it would discard what it was set up to do.
func setEntry(entry map[string]json.RawMessage, bin string, transport Transport) (changed, switched bool, err error) {
	if _, ok := entry["url"]; ok {
		return false, false, errors.New("is set up as a remote server (it has a url), not a command setup can update")
	}
	want, other := serveArg, connectArg
	if transport == HTTP {
		want, other = connectArg, serveArg
	}
	var args []any
	if raw, ok := entry["args"]; ok && string(raw) != "null" {
		if json.Unmarshal(raw, &args) != nil {
			return false, false, fmt.Errorf("has args %s, which must be a list such as [%q], so setup cannot tell what it runs", raw, want)
		}
		switch {
		case len(args) == 0 || args[0] == want:
		case len(args) == 1 && args[0] == other:
			args = nil
		case args[0] == other:
			return false, false, fmt.Errorf("has args %s, which setup cannot carry over to %q; remove the entry and run setup again, "+
				"or run setup %s to keep it", raw, want, map[Transport]string{HTTP: "with --stdio", Stdio: "without --stdio"}[transport])
		default:
			return false, false, fmt.Errorf("has args %s, which do not start with %q, so setup cannot tell what it runs", raw, want)
		}
	}
	if len(args) == 0 {
		_, had := entry["command"]
		switched = transport == HTTP && had
		entry["args"], _ = json.Marshal([]string{want}) //nolint:errchkjson // marshaling strings cannot fail
		changed = true
	}
	var command string
	if json.Unmarshal(entry["command"], &command) != nil || command != bin {
		entry["command"], _ = json.Marshal(bin) //nolint:errchkjson // marshaling a string cannot fail
		changed = true
	}
	return changed, switched, nil
}

// readConfig resolves configPath through any symlink and reads it. A missing file reads as nil, with
// mode 0600 for when it is created. A symlink whose target is missing is an error.
func readConfig(configPath string) (target string, data []byte, mode os.FileMode, err error) {
	if info, err := os.Lstat(configPath); errors.Is(err, os.ErrNotExist) {
		return configPath, nil, 0o600, nil
	} else if err != nil {
		return "", nil, 0, fmt.Errorf("check %s: %w", configPath, err)
	} else if info.Mode()&os.ModeSymlink != 0 {
		if target, err = filepath.EvalSymlinks(configPath); err != nil {
			dest, _ := os.Readlink(configPath)
			return "", nil, 0, fmt.Errorf("%s is a symlink to %s, which could not be opened (%v), so it was left unchanged; "+
				"create that file or remove the link, then run setup again", configPath, dest, err)
		}
	} else {
		target = configPath
	}
	info, err := os.Stat(target)
	if err != nil {
		return "", nil, 0, fmt.Errorf("stat %s: %w", configPath, err)
	}
	if data, err = os.ReadFile(target); err != nil {
		return "", nil, 0, fmt.Errorf("read %s: %w", configPath, err)
	}
	return target, data, info.Mode().Perm(), nil
}

// backUp copies data, the current contents of target, to target+".bak" with mode, unless that file
// already exists: the first backup holds the config as it was before setup ever changed it. It
// returns the backup's path, whether written now or already there, or "" if target did not exist.
func backUp(target string, data []byte, mode os.FileMode) (string, error) {
	if data == nil {
		return "", nil
	}
	backup := target + ".bak"
	if _, err := os.Lstat(backup); err == nil {
		return backup, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err := replaceFile(backup, bytes.NewReader(data), mode); err != nil {
		return "", err
	}
	return backup, nil
}

// decodeObject decodes data, failing unless it is a JSON object.
func decodeObject(data []byte) (map[string]json.RawMessage, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(data, &m); err != nil {
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) {
			return nil, fmt.Errorf("found %s", typeErr.Value)
		}
		return nil, err
	}
	if m == nil {
		return nil, errors.New("found null")
	}
	return m, nil
}

// encode marshals v without HTML escaping, so characters such as & and < in other entries are kept as written.
func encode(v any, indent string) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", indent)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}
