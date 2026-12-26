package serve

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.uber.org/zap"
)

// ProxyAccess says which requests the proxy listener (--proxy-http) admits. Which token a request may
// use is decided by the listener it arrived on, never by anything in the request: the main listener
// (--http) takes only the server's own token, and the proxy listener only client tokens. A proxy such as
// `tailscale serve` forwards the Host its client sent, so a Host-based rule would let a remote client
// name a loopback Host and use the server's own token.
type ProxyAccess struct {
	// Hosts are the Host values --allow-host names, the only ones the proxy listener admits.
	Hosts []string
	// ClientsDir holds the SHA-256 of each client token (see clients.go).
	ClientsDir string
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

// refuseForwarded refuses a request a proxy forwarded, so a proxy pointed at the main listener by
// mistake does not let other machines use the server's own token, which any local program can read.
func refuseForwarded(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if forwarded(r) {
			http.Error(w, "proxied requests are refused on this port; point the proxy at --proxy-http", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// ProxyHandler returns the handler for the proxy listener: requests on a Host in acc.Hosts with a
// client token. The server's own token is never admitted here.
func ProxyHandler(ctx context.Context, s *Server, acc *ProxyAccess, mw ...mcp.Middleware) http.Handler {
	// The SDK refuses any request reaching a loopback listener with a Host that is not loopback, which is
	// every request a proxy forwards. guard checks the Host against an exact list instead.
	opts := &mcp.StreamableHTTPOptions{DisableLocalhostProtection: true}
	return guard(mcpMux(ctx, s, opts, mw), acc.Hosts, func(auth string) bool {
		name, ok := matchClient(acc.ClientsDir, auth)
		if ok {
			zap.L().Info("admitted HTTP client", zap.String("client", name))
		}
		return ok
	})
}

// ServeWithProxy serves s on ln as ServeHTTP does and on proxyLn as ProxyHandler does, until ctx ends,
// which is a clean stop, or either listener fails, which stops the other too.
func ServeWithProxy(
	ctx context.Context, s *Server, ln, proxyLn net.Listener, token string, acc *ProxyAccess, mw ...mcp.Middleware,
) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	proxyErr := make(chan error, 1)
	go func() {
		defer cancel()
		zap.L().Info("serving MCP to proxied clients", zap.String("addr", proxyLn.Addr().String()),
			zap.Strings("hosts", acc.Hosts))
		proxyErr <- serveUntilDone(ctx, proxyLn, ProxyHandler(ctx, s, acc, mw...))
	}()
	err := ServeHTTP(ctx, s, ln, token, mw...)
	cancel()
	return errors.Join(err, <-proxyErr)
}
