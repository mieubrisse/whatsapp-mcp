package serve

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.uber.org/zap"
)

const (
	// DefaultHTTPAddr is the address the LaunchAgent serves on unless told otherwise.
	DefaultHTTPAddr = "127.0.0.1:47613"

	// TokenFile is the name, in the state directory, of the file holding the bearer token HTTP clients send.
	TokenFile = "http-token"

	tokenBytes      = 32 // 256 bits, hex-encoded in the file
	shutdownTimeout = 5 * time.Second
	headerTimeout   = 10 * time.Second
)

// getuid is os.Getuid, replaceable in tests.
var getuid = os.Getuid

// TokenPath is where the bearer token for `serve --http` lives in stateDir.
func TokenPath(stateDir string) string { return filepath.Join(stateDir, TokenFile) }

// CheckLoopback accepts a host:port whose host is a loopback IP address (127.0.0.0/8 or ::1) and
// refuses anything else, including names such as localhost, which a resolver could point elsewhere.
func CheckLoopback(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("--http %q is not host:port: %w", addr, err)
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("--http %q: the host must be a loopback IP address such as 127.0.0.1, "+
			"because anything that can reach the port can read your WhatsApp chats", addr)
	}
	if port == "" {
		return fmt.Errorf("--http %q has no port", addr)
	}
	return nil
}

// LoadOrCreateToken returns the bearer token in stateDir, creating it (mode 0600) if it does not exist.
// stateDir is created with mode 0700 if missing. An existing token file that is a symlink, is not a
// regular file, is owned by another user, can be read by other users, or does not hold a token is
// refused rather than repaired,
// because any of those means something other than whatsapp-mcp wrote it.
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

// ReadToken returns the bearer token in stateDir without creating one. A missing file wraps fs.ErrNotExist.
func ReadToken(stateDir string) (string, error) { return readToken(TokenPath(stateDir)) }

// readToken reads and checks the token file at path. A missing file wraps fs.ErrNotExist.
func readToken(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file; remove it and run whatsapp-mcp again to make a new token", path)
	}
	if st, ok := info.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != getuid() {
		return "", fmt.Errorf("%s is not owned by you; remove it and run whatsapp-mcp again to make a new token", path)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("%s can be read by other users (mode %v); remove it and run whatsapp-mcp again to make a new token",
			path, info.Mode().Perm())
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	tok := strings.TrimSpace(string(b))
	if _, err := hex.DecodeString(tok); err != nil || len(tok) != 2*tokenBytes {
		return "", fmt.Errorf("%s does not hold a whatsapp-mcp token; remove it and run whatsapp-mcp again to make a new one", path)
	}
	return tok, nil
}

// allowedHosts lists the loopback Host header values a request to a server listening on addr may
// carry: the address itself and localhost with the same port. Anything else, unless --allow-host
// names it, is a DNS rebinding attempt or a misdirected request.
func allowedHosts(addr net.Addr) []string {
	_, port, err := net.SplitHostPort(addr.String())
	if err != nil {
		return []string{strings.ToLower(addr.String())}
	}
	return []string{
		strings.ToLower(addr.String()),
		"localhost:" + port,
		"127.0.0.1:" + port,
		"[::1]:" + port,
	}
}

// Access says which requests the HTTP server admits.
type Access struct {
	// Token is the server's own bearer token, admitted only on a loopback Host.
	Token string
	// ProxyHosts are the extra Host values that --allow-host names, for a reverse proxy on the same Mac
	// (such as `tailscale serve`) that forwards the Host its client asked for. A request on one of them is
	// admitted only with a client token from ClientsDir, never with Token.
	ProxyHosts []string
	// ClientsDir holds the SHA-256 of each client token (see clients.go).
	ClientsDir string
}

// guard admits a request only if it carries no sign of coming from a web browser, names an allowed
// host, and presents the token that host takes: Token on a loopback host, a client token on a proxy
// host. A web page can make the browser send requests to 127.0.0.1, but browsers always add an Origin
// or Sec-Fetch-Site header to them, and cannot learn a token. Responses never echo a token or say how
// close a guess was.
func guard(next http.Handler, acc *Access, loopbackHosts []string) http.Handler {
	want := []byte("Bearer " + acc.Token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" {
			http.Error(w, "requests from web browsers are refused", http.StatusForbidden)
			return
		}
		auth := r.Header.Get("Authorization")
		switch {
		case hostAllowed(r.Host, loopbackHosts):
			if subtle.ConstantTimeCompare([]byte(auth), want) == 1 {
				next.ServeHTTP(w, r)
				return
			}
		case hostAllowed(r.Host, acc.ProxyHosts):
			if name, ok := matchClient(acc.ClientsDir, auth); ok {
				zap.L().Info("admitted HTTP client", zap.String("client", name))
				next.ServeHTTP(w, r)
				return
			}
		default:
			http.Error(w, "host not allowed", http.StatusForbidden)
			return
		}
		w.Header().Set("WWW-Authenticate", `Bearer realm="whatsapp-mcp"`)
		http.Error(w, "missing or wrong bearer token", http.StatusUnauthorized)
	})
}

func hostAllowed(host string, hosts []string) bool {
	host = strings.ToLower(host)
	for _, h := range hosts {
		if host == h {
			return true
		}
	}
	return false
}

// Handler returns the HTTP handler for s: MCP over streamable HTTP, behind guard. The MCP session is
// stateless, so a client keeps working when the server restarts (a LaunchAgent restarting it, say).
func Handler(ctx context.Context, s *Server, acc *Access, loopbackHosts []string, mw ...mcp.Middleware) http.Handler {
	srv := s.New()
	srv.AddReceivingMiddleware(append([]mcp.Middleware{cancelWith(ctx)}, mw...)...)
	// The SDK refuses any request reaching a loopback listener with a Host that is not loopback, which
	// is every request a proxy forwards. guard checks the Host against an exact list instead, so the
	// SDK's check is turned off only when there are proxy hosts for guard to admit.
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{Stateless: true, DisableLocalhostProtection: len(acc.ProxyHosts) > 0})
	return guard(h, acc, loopbackHosts)
}

// ServeHTTP serves s on ln until ctx ends, which is a clean stop. mw runs on each MCP request after
// the request is admitted.
func ServeHTTP(ctx context.Context, s *Server, ln net.Listener, acc *Access, mw ...mcp.Middleware) error {
	hs := &http.Server{
		Handler:           Handler(ctx, s, acc, allowedHosts(ln.Addr()), mw...),
		ReadHeaderTimeout: headerTimeout,
	}
	errc := make(chan error, 1)
	go func() { errc <- hs.Serve(ln) }()
	zap.L().Info("serving MCP over HTTP", zap.String("addr", ln.Addr().String()))
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	if err := hs.Shutdown(sctx); err != nil {
		_ = hs.Close()
	}
	if err := <-errc; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
