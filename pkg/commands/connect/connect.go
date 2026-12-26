// Package connect implements `whatsapp-mcp connect`, a stdio MCP server that forwards every message to
// the local HTTP server (`whatsapp-mcp serve --http`, run by a LaunchAgent). Apps that can only start a
// stdio server, such as Claude Desktop and Cursor, run it in place of `whatsapp-mcp serve`.
//
// The bridge needs no macOS permission: it never opens WhatsApp's data or touches its window, so it
// must not import pkg/store or pkg/draft (connect_test.go checks). The server holds the permissions.
package connect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"sync"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/urfave/cli/v2"
	"go.uber.org/zap"

	"github.com/swade1987/whatsapp-mcp/pkg/common"
	"github.com/swade1987/whatsapp-mcp/pkg/localhttp"
)

const (
	troubleshootingURL = "https://github.com/swade1987/whatsapp-mcp/blob/main/docs/troubleshooting.md"
	protocolVersionHdr = "Mcp-Protocol-Version"
)

// notifyTimeout bounds how long forwarding one notification may take. Notifications are forwarded in
// order on the loop that reads from the client, so one the server never answers would otherwise
// hold up every later message.
var notifyTimeout = 5 * time.Second

// errUnauthorized is what the HTTP transport returns when the server refuses the token.
var errUnauthorized = errors.New("the server refused the token")

// tokenError is a failure to read the token from the state directory.
type tokenError struct{ err error }

func (e *tokenError) Error() string { return "read the HTTP token: " + e.err.Error() }
func (e *tokenError) Unwrap() error { return e.err }

// bridge forwards messages from one local client to the HTTP server at addr.
//
// Each message from the client goes over its own short-lived client connection to the server, so a
// failure (the server not running, a refused token, the server restarting mid-call) affects only that
// message: the bridge answers the request with an error saying how to fix it and carries on, and the
// next request works once the server is back. The server is stateless, so nothing is lost by not
// keeping a session.
type bridge struct {
	local    mcp.Connection
	addr     string
	stateDir string
	client   *http.Client

	mu              sync.Mutex
	protocolVersion string // negotiated by initialize; sent on later requests that do not carry their own
}

// Run forwards messages between the client on local and the server at addr, authenticating with the
// token in stateDir, until the client closes local or ctx ends.
func Run(ctx context.Context, local mcp.Transport, addr, stateDir string) error {
	conn, err := local.Connect(ctx)
	if err != nil {
		return fmt.Errorf("connect to the client: %w", err)
	}
	defer func() { _ = conn.Close() }()
	b := &bridge{local: conn, addr: addr, stateDir: stateDir}
	b.client = &http.Client{
		Transport: &authTransport{b: b, next: http.DefaultTransport},
		// The server never redirects; anything that does is not it, and must not be followed with the token.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	ctx, cancel := context.WithCancel(ctx)
	var calls sync.WaitGroup
	defer calls.Wait()
	defer cancel()
	for {
		msg, err := conn.Read(ctx)
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrClosedPipe) || ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("read from the client: %w", err)
		}
		if req, ok := msg.(*jsonrpc.Request); ok && req.IsCall() {
			calls.Add(1)
			go func() {
				defer calls.Done()
				b.call(ctx, req)
			}()
			continue
		}
		b.notify(ctx, msg) // notifications and responses get no reply, so send them in order
	}
}

func (b *bridge) remote(ctx context.Context) (mcp.Connection, error) {
	t := &mcp.StreamableClientTransport{
		Endpoint:             "http://" + b.addr + localhttp.MCPPath,
		HTTPClient:           b.client,
		DisableStandaloneSSE: true, // the server is stateless and never sends unprompted
		MaxRetries:           -1,   // report a dropped stream now rather than retry against a stateless server
	}
	return t.Connect(ctx)
}

// call forwards req and relays everything the server sends back until req's response.
func (b *bridge) call(ctx context.Context, req *jsonrpc.Request) {
	remote, err := b.remote(ctx)
	if err != nil {
		b.fail(ctx, req, err)
		return
	}
	defer func() { _ = remote.Close() }()
	if err := remote.Write(ctx, req); err != nil {
		b.fail(ctx, req, err)
		return
	}
	for {
		msg, err := remote.Read(ctx)
		if err != nil {
			if ctx.Err() == nil {
				b.fail(ctx, req, err)
			}
			return
		}
		if resp, ok := msg.(*jsonrpc.Response); ok && resp.ID == req.ID {
			if req.Method == "initialize" {
				b.noteInitialize(resp)
			}
			b.write(ctx, resp)
			return
		}
		b.write(ctx, msg) // progress and log notifications for this call
	}
}

// notify forwards a message that expects no reply, giving up after notifyTimeout. If it cannot be
// delivered it is dropped and logged.
func (b *bridge) notify(ctx context.Context, msg jsonrpc.Message) {
	ctx, cancel := context.WithTimeout(ctx, notifyTimeout)
	defer cancel()
	remote, err := b.remote(ctx)
	if err == nil {
		err = remote.Write(ctx, msg)
		_ = remote.Close()
	}
	switch {
	case err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded):
		zap.L().Warn("dropped a message the whatsapp-mcp server did not take within " + notifyTimeout.String())
	case err != nil && ctx.Err() == nil:
		zap.L().Warn("dropped a message the whatsapp-mcp server could not take", zap.String("why", b.explain(err)))
	}
}

// fail answers req with an error that says what went wrong and how to fix it, and logs the same.
func (b *bridge) fail(ctx context.Context, req *jsonrpc.Request, err error) {
	why := b.explain(err)
	zap.L().Warn("could not forward a request to the whatsapp-mcp server",
		zap.String("method", req.Method), zap.String("why", why))
	b.write(ctx, &jsonrpc.Response{ID: req.ID, Error: &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: why}})
}

// explain turns a forwarding error into a message for the user, ending with a link to the
// troubleshooting entry for it.
func (b *bridge) explain(err error) string {
	var te *tokenError
	switch {
	case errors.As(err, &te) && errors.Is(err, fs.ErrNotExist):
		return fmt.Sprintf("whatsapp-mcp could not %v. Run `whatsapp-mcp setup` to create the token, then try again. See %s#no-token",
			te, troubleshootingURL)
	case errors.As(err, &te):
		return fmt.Sprintf("whatsapp-mcp could not %v. Then try again. See %s#the-token-file-is-refused", te, troubleshootingURL)
	case errors.Is(err, errUnauthorized):
		return fmt.Sprintf("the whatsapp-mcp server at %s refused this app's token. Run `whatsapp-mcp setup` "+
			"to make the token and the server match, then try again. See %s#the-server-refused-the-token", b.addr, troubleshootingURL)
	case errors.Is(err, syscall.ECONNREFUSED):
		return fmt.Sprintf("the whatsapp-mcp server is not running at %s. Start it with "+
			"`launchctl kickstart -k gui/%d/%s`, or run `whatsapp-mcp setup` if it was never installed, "+
			"then try again. See %s#the-server-is-not-running", b.addr, os.Getuid(), localhttp.ServerLabel, troubleshootingURL)
	default:
		return fmt.Sprintf("whatsapp-mcp could not reach its server at %s: %v. See %s#the-local-server", b.addr, err, troubleshootingURL)
	}
}

func (b *bridge) write(ctx context.Context, msg jsonrpc.Message) {
	if err := b.local.Write(ctx, msg); err != nil && ctx.Err() == nil {
		zap.L().Warn("could not write to the client", zap.Error(err))
	}
}

// noteInitialize remembers the protocol version the server agreed to. A fresh client connection does
// not know it, and the server reads it from a header on every request.
func (b *bridge) noteInitialize(resp *jsonrpc.Response) {
	if resp.Error != nil {
		return
	}
	var res struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if err := json.Unmarshal(resp.Result, &res); err != nil || res.ProtocolVersion == "" {
		return
	}
	b.mu.Lock()
	b.protocolVersion = res.ProtocolVersion
	b.mu.Unlock()
}

// authTransport adds the bearer token, read afresh for each request so that running `whatsapp-mcp setup`
// takes effect without restarting the app, and the negotiated protocol version. The token goes only to
// the server's own address. A 401 becomes errUnauthorized, so the bridge can say what to do about it.
type authTransport struct {
	b    *bridge
	next http.RoundTripper
}

func (t *authTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host != t.b.addr {
		return t.next.RoundTrip(r)
	}
	tok, err := localhttp.ReadToken(t.b.stateDir)
	if err != nil {
		return nil, &tokenError{err}
	}
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+tok)
	if r.Header.Get(protocolVersionHdr) == "" {
		t.b.mu.Lock()
		if v := t.b.protocolVersion; v != "" {
			r.Header.Set(protocolVersionHdr, v)
		}
		t.b.mu.Unlock()
	}
	resp, err := t.next.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		_ = resp.Body.Close()
		return nil, errUnauthorized
	}
	return resp, nil
}

func action(c *cli.Context) error {
	addr := c.String("addr")
	if err := localhttp.CheckLoopback("--addr", addr); err != nil {
		return err
	}
	ctx, stop := common.SignalContext(c.Context)
	defer stop()
	return Run(ctx, &mcp.StdioTransport{}, addr, c.String("state-dir"))
}

func init() {
	common.RegisterCommand(&cli.Command{
		Name:  "connect",
		Usage: "bridge a stdio MCP client (Claude Desktop, Cursor) to the local whatsapp-mcp HTTP server",
		Description: "Forwards MCP messages between stdin/stdout and the server that `whatsapp-mcp setup` installs. " +
			"It needs no macOS permission and never opens WhatsApp's data; the server does that.",
		Before: common.Before,
		Flags: append(common.Flags(),
			&cli.StringFlag{Name: "addr", Usage: "the server's loopback host:port", Value: localhttp.DefaultAddr},
			&cli.StringFlag{Name: "state-dir", Usage: "where the HTTP token lives", Value: localhttp.DefaultStateDir()},
		),
		Action: action,
	})
}
