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
	if port == "" {
		return fmt.Errorf("%s %q has no port", flag, addr)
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
// carry: the address itself and localhost with the same port. Anything else is a DNS rebinding attempt
// or a misdirected request.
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

// Access says which requests the HTTP server admits. Which token a request may use is decided by the
// listener it arrived on, never by anything in the request: the main listener (--http) takes only Token,
// and the proxy listener (--proxy-http) takes only client tokens. A proxy such as `tailscale serve`
// forwards the Host its client sent, so a Host-based rule would let a remote client name a loopback Host
// and use Token.
type Access struct {
	// Token is the server's own bearer token, admitted only on the main listener.
	Token string
	// ProxyHosts are the Host values --allow-host names, the only ones the proxy listener admits.
	ProxyHosts []string
	// ClientsDir holds the SHA-256 of each client token (see clients.go).
	ClientsDir string
}

// guard admits a request only if it carries no sign of coming from a web browser, names one of hosts,
// and presents a token admit accepts. A web page can make the browser send requests to 127.0.0.1, but
// browsers always add an Origin or Sec-Fetch-Site header to them, and cannot learn a token. Responses
// never echo a token or say how close a guess was.
func guard(next http.Handler, hosts []string, admit func(auth string) bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" {
			http.Error(w, "requests from web browsers are refused", http.StatusForbidden)
			return
		}
		if !hostAllowed(r.Host, hosts) {
			http.Error(w, "host not allowed", http.StatusForbidden)
			return
		}
		if admit(r.Header.Get("Authorization")) {
			next.ServeHTTP(w, r)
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

// mcpHandler is MCP over streamable HTTP for s. The MCP session is stateless, so a client keeps working
// when the server restarts (a LaunchAgent restarting it, say).
func mcpHandler(ctx context.Context, s *Server, opts *mcp.StreamableHTTPOptions, mw []mcp.Middleware) http.Handler {
	srv := s.New()
	srv.AddReceivingMiddleware(append([]mcp.Middleware{cancelWith(ctx)}, mw...)...)
	opts.Stateless = true
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, opts)
}

// forwardedHeaders are headers a reverse proxy adds; `tailscale serve` sets X-Forwarded-Host,
// X-Forwarded-Proto and X-Forwarded-For on every request, and Tailscale-User-* for a user's node.
var forwardedHeaders = []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto"}

// forwarded reports whether r carries a header that a reverse proxy adds and a local client does not.
func forwarded(r *http.Request) bool {
	for _, h := range forwardedHeaders {
		if _, ok := r.Header[h]; ok {
			return true
		}
	}
	for h := range r.Header {
		if strings.HasPrefix(h, "Tailscale-") {
			return true
		}
	}
	return false
}

// Handler returns the handler for the main listener: requests on a loopback Host (loopbackHosts) with
// the server's own token. A request a proxy forwarded is refused, so a proxy pointed at this listener by
// mistake does not hand other machines the server's token, which any local program can read.
func Handler(ctx context.Context, s *Server, acc *Access, loopbackHosts []string, mw ...mcp.Middleware) http.Handler {
	want := []byte("Bearer " + acc.Token)
	h := guard(mcpHandler(ctx, s, &mcp.StreamableHTTPOptions{}, mw), loopbackHosts, func(auth string) bool {
		return subtle.ConstantTimeCompare([]byte(auth), want) == 1
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if forwarded(r) {
			http.Error(w, "proxied requests are refused on this port; point the proxy at --proxy-http", http.StatusForbidden)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// ProxyHandler returns the handler for the proxy listener: requests on a Host in acc.ProxyHosts with a
// client token. The server's own token is never admitted here.
func ProxyHandler(ctx context.Context, s *Server, acc *Access, mw ...mcp.Middleware) http.Handler {
	// The SDK refuses any request reaching a loopback listener with a Host that is not loopback, which is
	// every request a proxy forwards. guard checks the Host against an exact list instead.
	opts := &mcp.StreamableHTTPOptions{DisableLocalhostProtection: true}
	return guard(mcpHandler(ctx, s, opts, mw), acc.ProxyHosts, func(auth string) bool {
		name, ok := matchClient(acc.ClientsDir, auth)
		if ok {
			zap.L().Info("admitted HTTP client", zap.String("client", name))
		}
		return ok
	})
}

// ServeHTTP serves s on ln, and on proxyLn too unless it is nil, until ctx ends, which is a clean stop.
// mw runs on each MCP request after the request is admitted.
func ServeHTTP(ctx context.Context, s *Server, ln, proxyLn net.Listener, acc *Access, mw ...mcp.Middleware) error {
	type listener struct {
		ln net.Listener
		hs *http.Server
	}
	ls := []listener{{ln, &http.Server{Handler: Handler(ctx, s, acc, allowedHosts(ln.Addr()), mw...),
		ReadHeaderTimeout: headerTimeout}}}
	if proxyLn != nil {
		ls = append(ls, listener{proxyLn, &http.Server{Handler: ProxyHandler(ctx, s, acc, mw...),
			ReadHeaderTimeout: headerTimeout}})
	}
	errc := make(chan error, len(ls))
	for _, l := range ls {
		go func() { errc <- l.hs.Serve(l.ln) }()
	}
	zap.L().Info("serving MCP over HTTP", zap.String("addr", ln.Addr().String()))
	if proxyLn != nil {
		zap.L().Info("serving MCP to proxied clients", zap.String("addr", proxyLn.Addr().String()),
			zap.Strings("hosts", acc.ProxyHosts))
	}
	var first error // the first error other than a clean stop
	keep := func(err error) {
		if first == nil && !errors.Is(err, http.ErrServerClosed) {
			first = err
		}
	}
	pending := len(ls)
	select {
	case err := <-errc: // one server stopped by itself, so stop the others too
		keep(err)
		pending--
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	for _, l := range ls {
		if err := l.hs.Shutdown(sctx); err != nil {
			_ = l.hs.Close()
		}
	}
	for ; pending > 0; pending-- {
		keep(<-errc)
	}
	return first
}
