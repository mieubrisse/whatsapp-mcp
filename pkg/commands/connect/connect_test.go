package connect

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v2"

	"github.com/swade1987/whatsapp-mcp/pkg/commands/serve"
	"github.com/swade1987/whatsapp-mcp/pkg/localhttp"
	"github.com/swade1987/whatsapp-mcp/pkg/store"
	"github.com/swade1987/whatsapp-mcp/pkg/store/storetest"
)

const (
	nineTools = 9
	waitFor   = 5 * time.Second
	// otherToken is a well-formed token that is not the one the server was started with.
	otherToken = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
)

// freeAddr returns a loopback address that nothing is listening on.
func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close())
	return addr
}

// startServer serves the fixture store over HTTP on addr ("" picks a free port) with the token in
// stateDir, creating the token if needed, and returns the address it listens on.
func startServer(t *testing.T, addr, stateDir string) string {
	t.Helper()
	return startServerWith(t, addr, stateDir, func(h http.Handler) http.Handler { return h })
}

// startServerWith is startServer with wrap around the server's handler.
func startServerWith(t *testing.T, addr, stateDir string, wrap func(http.Handler) http.Handler) string {
	t.Helper()
	st, err := store.Open(storetest.Build(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	tok, err := localhttp.LoadOrCreateToken(stateDir)
	require.NoError(t, err)
	if addr == "" {
		addr = freeAddr(t)
	}
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", addr)
	require.NoError(t, err)
	ts := httptest.NewUnstartedServer(nil)
	_ = ts.Listener.Close()
	ts.Listener = ln
	ts.Config.Handler = wrap(serve.Handler(context.Background(), &serve.Server{Store: st}, tok, []string{addr}))
	ts.Start()
	t.Cleanup(ts.Close)
	return addr
}

// startBridge runs the bridge to addr with the token in stateDir and returns the transport an MCP
// client uses in place of the bridge's stdin and stdout.
func startBridge(t *testing.T, addr, stateDir string) mcp.Transport {
	t.Helper()
	bridgeSide, clientSide := mcp.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, bridgeSide, addr, stateDir) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(waitFor):
			t.Error("the bridge did not stop")
		}
	})
	return clientSide
}

func initialize(id int64) *jsonrpc.Request {
	return &jsonrpc.Request{ID: mustID(id), Method: "initialize",
		Params: []byte(`{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}`)}
}

func mustID(v int64) jsonrpc.ID {
	id, err := jsonrpc.MakeID(float64(v))
	if err != nil {
		panic(err)
	}
	return id
}

// readResponse reads the next message from conn, which must be a response, within waitFor.
func readResponse(t *testing.T, conn mcp.Connection) *jsonrpc.Response {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), waitFor)
	defer cancel()
	msg, err := conn.Read(ctx)
	require.NoError(t, err, "no reply within %v", waitFor)
	resp, ok := msg.(*jsonrpc.Response)
	require.True(t, ok, "got %T, want a response", msg)
	return resp
}

func errorText(t *testing.T, resp *jsonrpc.Response) string {
	t.Helper()
	require.Error(t, resp.Error, "want an error response")
	var we *jsonrpc.Error
	require.True(t, errors.As(resp.Error, &we), "error is %T", resp.Error)
	return we.Message
}

func TestConnectRoundTrip(t *testing.T) {
	state := t.TempDir()
	addr := startServer(t, "", state)
	ctx, cancel := context.WithTimeout(context.Background(), waitFor)
	defer cancel()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, startBridge(t, addr, state), nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })

	res, err := cs.ListTools(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, res.Tools, nineTools)

	got, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "list_chats", Arguments: map[string]any{}})
	require.NoError(t, err)
	require.False(t, got.IsError)
}

// TestConnectOlderProtocol: a client on a protocol version before 2026-07-28 does not repeat the version in
// each request, so the bridge sends the version initialize agreed on every later request, as the server
// expects of a streamable HTTP client.
func TestConnectOlderProtocol(t *testing.T) {
	state := t.TempDir()
	var mu sync.Mutex
	var seen []string // the Mcp-Protocol-Version header of each request, in order
	addr := startServerWith(t, "", state, func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			seen = append(seen, r.Header.Get("Mcp-Protocol-Version"))
			mu.Unlock()
			h.ServeHTTP(w, r)
		})
	})
	conn, err := startBridge(t, addr, state).Connect(context.Background())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	ctx := context.Background()

	require.NoError(t, conn.Write(ctx, initialize(1)))
	resp := readResponse(t, conn)
	require.NoError(t, resp.Error)
	require.Contains(t, string(resp.Result), `"protocolVersion":"2025-06-18"`)

	require.NoError(t, conn.Write(ctx, &jsonrpc.Request{ID: mustID(2), Method: "tools/list", Params: []byte(`{}`)}))
	resp = readResponse(t, conn)
	require.NoError(t, resp.Error)
	require.Contains(t, string(resp.Result), `"list_chats"`)

	require.NoError(t, conn.Write(ctx, &jsonrpc.Request{ID: mustID(3), Method: "tools/call",
		Params: []byte(`{"name":"list_chats","arguments":{}}`)}))
	resp = readResponse(t, conn)
	require.NoError(t, resp.Error)
	require.NotContains(t, string(resp.Result), `"isError":true`)

	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, []string{"", "2025-06-18", "2025-06-18"}, seen,
		"every request after initialize carries the agreed version (initialize itself carries none)")
}

// TestConnectServerNotRunning: with nothing listening, each request is answered with an error that says
// how to start the server, notifications are dropped, and the bridge keeps running, so a request made
// once the server is up succeeds.
func TestConnectServerNotRunning(t *testing.T) {
	state := t.TempDir()
	_, err := localhttp.LoadOrCreateToken(state)
	require.NoError(t, err)
	addr := freeAddr(t)
	conn, err := startBridge(t, addr, state).Connect(context.Background())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	ctx := context.Background()
	require.NoError(t, conn.Write(ctx, &jsonrpc.Request{Method: "notifications/initialized"}))
	require.NoError(t, conn.Write(ctx, initialize(1)))
	resp := readResponse(t, conn)
	require.Equal(t, mustID(1), resp.ID, "the dropped notification gets no reply")
	msg := errorText(t, resp)
	require.Contains(t, msg, fmt.Sprintf("launchctl kickstart -k gui/%d/com.swade1987.whatsapp-mcp.server", os.Getuid()))
	require.Contains(t, msg, troubleshootingPage+"#the-server-is-not-running")

	startServer(t, addr, state)
	require.NoError(t, conn.Write(ctx, initialize(2)))
	resp = readResponse(t, conn)
	require.Equal(t, mustID(2), resp.ID)
	require.NoError(t, resp.Error)
}

func TestConnectWrongToken(t *testing.T) {
	addr := startServer(t, "", t.TempDir())
	state := t.TempDir()
	require.NoError(t, os.WriteFile(localhttp.TokenPath(state), []byte(otherToken+"\n"), 0o600))
	conn, err := startBridge(t, addr, state).Connect(context.Background())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	require.NoError(t, conn.Write(context.Background(), initialize(1)))
	msg := errorText(t, readResponse(t, conn))
	require.Contains(t, msg, "whatsapp-mcp setup")
	require.Contains(t, msg, troubleshootingPage+"#the-server-refused-the-token")
	require.NotContains(t, msg, otherToken, "never echo the token")
}

func TestConnectNoToken(t *testing.T) {
	addr := startServer(t, "", t.TempDir())
	conn, err := startBridge(t, addr, t.TempDir()).Connect(context.Background())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	require.NoError(t, conn.Write(context.Background(), initialize(1)))
	msg := errorText(t, readResponse(t, conn))
	require.Contains(t, msg, "Run `whatsapp-mcp setup` to create the token")
	require.Contains(t, msg, troubleshootingPage+"#no-token")
}

// TestConnectRefusedTokenFile: a token file the bridge refuses points to the entry about refused
// token files, and to the file's own fix rather than to creating a token.
func TestConnectRefusedTokenFile(t *testing.T) {
	addr := startServer(t, "", t.TempDir())
	state := t.TempDir()
	require.NoError(t, os.WriteFile(localhttp.TokenPath(state), []byte(otherToken+"\n"), 0o600))
	require.NoError(t, os.Chmod(localhttp.TokenPath(state), 0o644)) // readable by others, which the bridge refuses
	conn, err := startBridge(t, addr, state).Connect(context.Background())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	require.NoError(t, conn.Write(context.Background(), initialize(1)))
	msg := errorText(t, readResponse(t, conn))
	require.Contains(t, msg, "can be read by other users")
	require.NotContains(t, msg, "to create the token")
	require.Contains(t, msg, troubleshootingPage+"#the-token-file-is-refused")
}

// troubleshootingPage is the page the bridge's errors link to, each at the heading for its error.
const troubleshootingPage = "https://github.com/swade1987/whatsapp-mcp/blob/main/docs/troubleshooting.md"

// TestConnectRedirectDoesNotCarryToken: a redirect from the server's address is not followed, so the
// token never reaches another address.
func TestConnectRedirectDoesNotCarryToken(t *testing.T) {
	var leaked atomic.Int32
	var reached atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		reached.Add(1)
		if r.Header.Get("Authorization") != "" {
			leaked.Add(1)
		}
	}))
	t.Cleanup(other.Close)
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+localhttp.MCPPath, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(redirector.Close)
	state := t.TempDir()
	_, err := localhttp.LoadOrCreateToken(state)
	require.NoError(t, err)
	conn, err := startBridge(t, strings.TrimPrefix(redirector.URL, "http://"), state).Connect(context.Background())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	require.NoError(t, conn.Write(context.Background(), initialize(1)))
	errorText(t, readResponse(t, conn))
	require.Zero(t, leaked.Load(), "the token was sent to another address")
	require.Zero(t, reached.Load(), "the redirect is not followed")
}

// TestAuthTransportSendsTokenOnlyToTheServer: the token goes only to the server's own address.
func TestAuthTransportSendsTokenOnlyToTheServer(t *testing.T) {
	state := t.TempDir()
	_, err := localhttp.LoadOrCreateToken(state)
	require.NoError(t, err)
	var seen []string
	tr := &authTransport{b: &bridge{addr: "127.0.0.1:47613", stateDir: state},
		next: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			seen = append(seen, r.Header.Get("Authorization"))
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
		})}
	for _, u := range []string{"http://127.0.0.1:47613/mcp", "http://127.0.0.1:47614/mcp", "http://example.invalid/mcp"} {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, u, http.NoBody)
		require.NoError(t, err)
		resp, err := tr.RoundTrip(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
	}
	require.Len(t, seen, 3)
	require.True(t, strings.HasPrefix(seen[0], "Bearer "))
	require.Empty(t, seen[1])
	require.Empty(t, seen[2])
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// TestConnectHungNotificationDoesNotStall: a server that takes a notification and never answers holds
// up the bridge only for notifyTimeout, so the next request still gets its answer.
func TestConnectHungNotificationDoesNotStall(t *testing.T) {
	old := notifyTimeout
	notifyTimeout = 200 * time.Millisecond
	t.Cleanup(func() { notifyTimeout = old })
	release := make(chan struct{})
	state := t.TempDir()
	addr := startServerWith(t, "", state, func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			if strings.Contains(string(body), `"notifications/`) {
				select { // accept the notification and never answer
				case <-release:
				case <-r.Context().Done():
				}
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			h.ServeHTTP(w, r)
		})
	})
	t.Cleanup(func() { close(release) })
	conn, err := startBridge(t, addr, state).Connect(context.Background())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	ctx := context.Background()
	require.NoError(t, conn.Write(ctx, &jsonrpc.Request{Method: "notifications/initialized"}))
	require.NoError(t, conn.Write(ctx, initialize(1)))
	resp := readResponse(t, conn)
	require.Equal(t, mustID(1), resp.ID)
	require.NoError(t, resp.Error)
}

// TestConnectStopsWhenClientCloses: closing stdin ends the bridge cleanly.
func TestConnectStopsWhenClientCloses(t *testing.T) {
	bridgeSide, clientSide := mcp.NewInMemoryTransports()
	done := make(chan error, 1)
	go func() { done <- Run(context.Background(), bridgeSide, freeAddr(t), t.TempDir()) }()
	conn, err := clientSide.Connect(context.Background())
	require.NoError(t, err)
	require.NoError(t, conn.Close())
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(waitFor):
		t.Fatal("the bridge did not stop when its client closed")
	}
}

func TestConnectRefusesNonLoopbackAddr(t *testing.T) {
	app := &cli.App{Flags: []cli.Flag{&cli.StringFlag{Name: "addr"}, &cli.StringFlag{Name: "state-dir"}}, Action: action}
	err := app.Run([]string{"connect", "--addr", "0.0.0.0:47613", "--state-dir", t.TempDir()})
	require.ErrorContains(t, err, "loopback")
}

// TestConnectNeedsNoWhatsAppAccess: the bridge must run with no macOS permission, so it must not link
// the code that opens WhatsApp's data or drives its window.
func TestConnectNeedsNoWhatsAppAccess(t *testing.T) {
	out, err := exec.CommandContext(context.Background(), "go", "list", "-deps", ".").Output()
	require.NoError(t, err)
	deps := string(out)
	require.Contains(t, deps, "github.com/swade1987/whatsapp-mcp/pkg/localhttp", "the probe must see this module's packages")
	for _, forbidden := range []string{"github.com/swade1987/whatsapp-mcp/pkg/store", "github.com/swade1987/whatsapp-mcp/pkg/draft"} {
		for _, line := range strings.Split(deps, "\n") {
			require.False(t, line == forbidden || strings.HasPrefix(line, forbidden+"/"), "connect depends on %s", line)
		}
	}
}
