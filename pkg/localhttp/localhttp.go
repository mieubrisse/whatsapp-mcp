// Package localhttp holds what the local HTTP server (`whatsapp-mcp serve --http`) and its clients
// (`whatsapp-mcp headers`, `whatsapp-mcp connect`) must agree on: the default address, the MCP path,
// the loopback rule, and the bearer token file. It imports nothing that opens WhatsApp's data, so a
// client can use it without pulling in the store or the drafter.
package localhttp

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

const (
	// DefaultAddr is the address the LaunchAgent serves on unless told otherwise.
	DefaultAddr = "127.0.0.1:47613"

	// MCPPath is the path the MCP endpoint is served at.
	MCPPath = "/mcp"

	// TokenFile is the name, in the state directory, of the file holding the bearer token HTTP clients send.
	TokenFile = "http-token"

	// LauncherName is the file in the state directory that the server's LaunchAgent runs, and so the
	// one that needs Full Disk Access when serve runs under launchd. The launcher picks `serve --http`
	// because it has this name.
	LauncherName = "whatsapp-mcp-server"

	// ServerLabel is the launchd label of the job that keeps the server running, as
	// `launchctl kickstart -k gui/<uid>/<label>` takes it.
	ServerLabel = "com.swade1987.whatsapp-mcp.server"

	tokenBytes = 32 // 256 bits, hex-encoded in the file
)

// getuid is os.Getuid, replaceable in tests.
var getuid = os.Getuid

// LauncherPath is where the server's launcher lives in stateDir.
func LauncherPath(stateDir string) string { return filepath.Join(stateDir, LauncherName) }

// TokenPath is where the bearer token for `serve --http` lives in stateDir.
func TokenPath(stateDir string) string { return filepath.Join(stateDir, TokenFile) }

// CheckLoopback accepts a host:port whose host is a loopback IP address (127.0.0.0/8 or ::1) and
// refuses anything else, including names such as localhost, which a resolver could point elsewhere.
// flag names the option addr came from, for the error message.
func CheckLoopback(flag, addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("%s %q is not host:port: %w", flag, addr, err)
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("%s %q: the host must be a loopback IP address such as 127.0.0.1, "+
			"because anything that can reach the port can read your WhatsApp chats", flag, addr)
	}
	if p, err := strconv.Atoi(port); err != nil || p < 1 || p > 65535 {
		return fmt.Errorf("%s %q: the port must be a number from 1 to 65535", flag, addr)
	}
	return nil
}

// LoadOrCreateToken returns the bearer token in stateDir, creating it (mode 0600) if it does not exist.
// stateDir is created with mode 0700 if missing. An existing token file is refused, never repaired
// here, if it is a symlink, is not a regular file, is owned by another user, can be read by other
// users, or does not hold a token. The first three mean something other than whatsapp-mcp may have
// put it there, so the user must remove it; the last two are the user's own file, which SetUpToken
// (run by `whatsapp-mcp setup`) replaces.
func LoadOrCreateToken(stateDir string) (string, error) {
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return "", fmt.Errorf("create %s: %w", stateDir, err)
	}
	path := TokenPath(stateDir)
	tok, err := readToken(path)
	if err == nil {
		return tok, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	raw := make([]byte, tokenBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate HTTP token: %w", err)
	}
	tok = hex.EncodeToString(raw)
	if err := writeTokenOnce(path, tok); errors.Is(err, fs.ErrExist) {
		return readToken(path) // another process created it first
	} else if err != nil {
		return "", err
	}
	return tok, nil
}

// writeTokenOnce writes tok to a temporary file beside path (mode 0600), then hard-links it to path,
// which fails with fs.ErrExist if path already exists. path therefore never exists half-written: a
// process that dies part-way leaves at most a stray temporary file, never an empty token that would
// make every later start fail.
func writeTokenOnce(path, tok string) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+TokenFile+".*.tmp") // CreateTemp makes it mode 0600
	if err != nil {
		return fmt.Errorf("create a temporary token file: %w", err)
	}
	tmp := f.Name()
	defer func() { _ = os.Remove(tmp) }()
	if _, err := f.WriteString(tok + "\n"); err != nil {
		_ = f.Close()
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	if err := os.Link(tmp, path); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return err
		}
		return fmt.Errorf("create %s: %w", path, err)
	}
	return nil
}

// badTokenError is a token file that is a regular file owned by this user but fails the remaining
// checks: it can be read by other users, or does not hold a token. Only this user could have written
// it, so SetUpToken may replace it.
type badTokenError struct{ path, reason string }

func (e *badTokenError) Error() string {
	return fmt.Sprintf("%s %s; run `whatsapp-mcp setup` to replace it with a new token", e.path, e.reason)
}

// TokenSetup says what SetUpToken did.
type TokenSetup int

const (
	// TokenKept means the existing token was valid and is still in use.
	TokenKept TokenSetup = iota
	// TokenCreated means there was no token, and one was made.
	TokenCreated
	// TokenReplaced means the token file was unusable and was replaced with a new token.
	TokenReplaced
)

// SetUpToken makes sure stateDir holds a usable token, for `whatsapp-mcp setup`. It works as
// LoadOrCreateToken does, except that a token file that is a regular file owned by this user, but can
// be read by other users or does not hold a token, is removed and replaced with a new token; why is
// then the reason it was replaced. A token others could read is never kept, since it may have been
// seen. A symlink, anything that is not a regular file, or a file owned by another user is still
// refused and left in place, because it may not be whatsapp-mcp's to remove.
func SetUpToken(stateDir string) (result TokenSetup, why string, err error) {
	path := TokenPath(stateDir)
	_, statErr := os.Lstat(path)
	_, err = LoadOrCreateToken(stateDir)
	switch {
	case err == nil && errors.Is(statErr, fs.ErrNotExist):
		return TokenCreated, "", nil
	case err == nil:
		return TokenKept, "", nil
	}
	var bad *badTokenError
	if !errors.As(err, &bad) {
		return TokenKept, "", err
	}
	if err := os.Remove(path); err != nil {
		return TokenKept, "", fmt.Errorf("remove %s: %w", path, err)
	}
	if _, err := LoadOrCreateToken(stateDir); err != nil {
		return TokenKept, "", err
	}
	return TokenReplaced, bad.reason, nil
}

// ReadToken returns the bearer token in stateDir without creating one. A missing file wraps fs.ErrNotExist.
func ReadToken(stateDir string) (string, error) { return readToken(TokenPath(stateDir)) }

// readToken reads and checks the token file at path. A missing file wraps fs.ErrNotExist.
func readToken(path string) (string, error) {
	// O_NOFOLLOW refuses a symlink, and O_NONBLOCK stops a FIFO from hanging the open. Everything below
	// reads the one open file, so the file checked is the file read.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, syscall.ELOOP) {
		return "", fmt.Errorf("%s is not a regular file; remove it, then run `whatsapp-mcp setup` to make a new token", path)
	}
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file; remove it, then run `whatsapp-mcp setup` to make a new token", path)
	}
	if st, ok := info.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != getuid() {
		return "", fmt.Errorf("%s is not owned by you; remove it, then run `whatsapp-mcp setup` to make a new token", path)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return "", &badTokenError{path, fmt.Sprintf("can be read by other users (mode %v)", info.Mode().Perm())}
	}
	b, err := io.ReadAll(io.LimitReader(f, 1024))
	if err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	tok := strings.TrimSpace(string(b))
	if _, err := hex.DecodeString(tok); err != nil || len(tok) != 2*tokenBytes {
		return "", &badTokenError{path, "does not hold a whatsapp-mcp token"}
	}
	return tok, nil
}

// DefaultStateDir is where whatsapp-mcp keeps its state (the token, transcripts, the launchers):
// ~/Library/Application Support/whatsapp-mcp.
func DefaultStateDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "Application Support", "whatsapp-mcp")
}
