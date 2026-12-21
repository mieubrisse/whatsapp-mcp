package serve

import (
	"context"
	"crypto/subtle"
	"errors"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.uber.org/zap"

	"github.com/swade1987/whatsapp-mcp/pkg/localhttp"
)

const (
	// DefaultHTTPAddr is the address the LaunchAgent serves on unless told otherwise.
	DefaultHTTPAddr = localhttp.DefaultAddr

	// MCPPath is the path the MCP endpoint is served at.
	MCPPath = localhttp.MCPPath

	// TokenFile is the name, in the state directory, of the file holding the bearer token HTTP clients send.
	TokenFile = localhttp.TokenFile

	shutdownTimeout = 5 * time.Second
	headerTimeout   = 10 * time.Second
)

// The token and loopback rules live in pkg/localhttp, so that clients of the server (headers, connect)
// can use them without importing this package, which opens WhatsApp's data.

// TokenPath is where the bearer token for `serve --http` lives in stateDir.
func TokenPath(stateDir string) string { return localhttp.TokenPath(stateDir) }

// CheckLoopback is [localhttp.CheckLoopback].
func CheckLoopback(flag, addr string) error { return localhttp.CheckLoopback(flag, addr) }

// LoadOrCreateToken is [localhttp.LoadOrCreateToken].
func LoadOrCreateToken(stateDir string) (string, error) { return localhttp.LoadOrCreateToken(stateDir) }

// ReadToken is [localhttp.ReadToken].
func ReadToken(stateDir string) (string, error) { return localhttp.ReadToken(stateDir) }

// allowedHosts lists the Host header values a request to a server listening on addr may carry: the
// address itself and localhost with the same port. Anything else is a DNS rebinding attempt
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
	}
}

// guard admits a request only if it carries no sign of coming from a web browser, names one of hosts,
// and presents the bearer token. A web page can make the browser send requests to 127.0.0.1, but
// browsers always add an Origin or Sec-Fetch-Site header to them, and cannot learn the token. Responses
// never echo the token or say how close a guess was.
func guard(next http.Handler, hosts []string, token string) http.Handler {
	want := []byte("Bearer " + token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" {
			http.Error(w, "requests from web browsers are refused", http.StatusForbidden)
			return
		}
		if !hostAllowed(r.Host, hosts) {
			http.Error(w, "host not allowed", http.StatusForbidden)
			return
		}
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) == 1 {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("WWW-Authenticate", `Bearer realm="whatsapp-mcp"`)
		http.Error(w, "missing or wrong bearer token", http.StatusUnauthorized)
	})
}

func hostAllowed(host string, hosts []string) bool {
	host = strings.ToLower(host)
	return slices.Contains(hosts, host)
}

// Handler returns MCP over streamable HTTP for s, admitting only requests on one of hosts that carry
// token. The MCP session is stateless, so a client keeps working when the server restarts (a
// LaunchAgent restarting it, say). mw runs on each MCP request after the request is admitted.
func Handler(ctx context.Context, s *Server, token string, hosts []string, mw ...mcp.Middleware) http.Handler {
	srv := s.New()
	srv.AddReceivingMiddleware(append([]mcp.Middleware{cancelWith(ctx)}, mw...)...)
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{Stateless: true})
	mux := http.NewServeMux()
	mux.Handle(MCPPath, h)
	return guard(mux, hosts, token)
}

// ServeHTTP serves s on ln until ctx ends, which is a clean stop.
func ServeHTTP(ctx context.Context, s *Server, ln net.Listener, token string, mw ...mcp.Middleware) error {
	hs := &http.Server{Handler: Handler(ctx, s, token, allowedHosts(ln.Addr()), mw...), ReadHeaderTimeout: headerTimeout}
	errc := make(chan error, 1)
	go func() { errc <- hs.Serve(ln) }()
	zap.L().Info("serving MCP over HTTP", zap.String("addr", ln.Addr().String()))
	var err error
	select {
	case err = <-errc: // stopped by itself
	case <-ctx.Done():
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
		defer cancel()
		if hs.Shutdown(sctx) != nil {
			_ = hs.Close()
		}
		err = <-errc
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
