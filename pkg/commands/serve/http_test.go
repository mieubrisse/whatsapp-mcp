package serve

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v2"

	"github.com/swade1987/whatsapp-mcp/pkg/draft"
	"github.com/swade1987/whatsapp-mcp/pkg/store"
	"github.com/swade1987/whatsapp-mcp/pkg/store/storetest"
)

const nineTools = 9

const (
	initializeBody = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18",` +
		`"capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`
	testToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

// newHTTPServer serves the fixture store over HTTP with testToken, on a real loopback listener.
func newHTTPServer(t *testing.T) string {
	t.Helper()
	st, err := store.Open(storetest.Build(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	ts := httptest.NewUnstartedServer(nil)
	ts.Config.Handler = Handler(context.Background(), &Server{Store: st, Drafts: &fakeDrafts{}},
		testToken, allowedHosts(ts.Listener.Addr()))
	ts.Start()
	t.Cleanup(ts.Close)
	return ts.URL + "/mcp"
}

// post sends an initialize request, changed by set, and returns the status and headers of the response.
func post(t *testing.T, url string, set func(*http.Request)) (int, http.Header) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, url, strings.NewReader(initializeBody))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+testToken)
	if set != nil {
		set(req)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode, resp.Header
}

func TestHTTPAdmitsTokenHolder(t *testing.T) {
	url := newHTTPServer(t)
	code, _ := post(t, url, nil)
	require.Equal(t, http.StatusOK, code)
	code, _ = post(t, url, func(r *http.Request) {
		_, port, _ := net.SplitHostPort(r.URL.Host)
		r.Host = "localhost:" + port
	})
	require.Equal(t, http.StatusOK, code)
}

func TestHTTPRejectsMissingOrWrongToken(t *testing.T) {
	url := newHTTPServer(t)
	for name, set := range map[string]func(*http.Request){
		"missing":       func(r *http.Request) { r.Header.Del("Authorization") },
		"wrong":         func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+strings.Repeat("0", 64)) },
		"no scheme":     func(r *http.Request) { r.Header.Set("Authorization", testToken) },
		"token+suffix":  func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+testToken+"x") },
		"basic":         func(r *http.Request) { r.SetBasicAuth("user", testToken) },
		"lowercase key": func(r *http.Request) { r.Header.Set("Authorization", "bearer "+testToken) },
	} {
		code, header := post(t, url, set)
		require.Equal(t, http.StatusUnauthorized, code, name)
		require.NotEmpty(t, header.Get("WWW-Authenticate"), name)
	}
}

func TestHTTPRejectsBrowserRequests(t *testing.T) {
	url := newHTTPServer(t)
	for name, set := range map[string]func(*http.Request){
		"origin":         func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") },
		"local origin":   func(r *http.Request) { r.Header.Set("Origin", "http://"+r.URL.Host) },
		"null origin":    func(r *http.Request) { r.Header.Set("Origin", "null") },
		"sec-fetch-site": func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-origin") },
	} {
		code, _ := post(t, url, set)
		require.Equal(t, http.StatusForbidden, code, name)
	}
}

func TestHTTPRejectsForeignHost(t *testing.T) {
	url := newHTTPServer(t)
	for _, host := range []string{"evil.example", "evil.example:80", "localhost:1", "127.0.0.1"} {
		code, _ := post(t, url, func(r *http.Request) { r.Host = host })
		require.Equal(t, http.StatusForbidden, code, host)
	}
}

type bearer struct{ next http.RoundTripper }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+testToken)
	return b.next.RoundTrip(r)
}

func connectHTTP(t *testing.T, url string) *mcp.ClientSession {
	t.Helper()
	tr := &mcp.StreamableClientTransport{Endpoint: url, DisableStandaloneSSE: true,
		HTTPClient: &http.Client{Transport: bearer{http.DefaultTransport}}}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: testClient}, nil).Connect(context.Background(), tr, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func TestHTTPServesTools(t *testing.T) {
	url := newHTTPServer(t)
	cs := connectHTTP(t, url)
	res, err := cs.ListTools(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, res.Tools, nineTools)
	got := call(t, cs, toolList, map[string]any{})
	require.False(t, got.IsError, text(got))
	require.Contains(t, text(got), nameAlice)
}

func TestHTTPToolBeforeFullDiskAccess(t *testing.T) {
	dir := storetest.Build(t)
	stateDir := t.TempDir()
	s := &Server{}
	lazy := newLazyStore(dir, LauncherPath(stateDir), s, draft.DefaultEnv())
	t.Cleanup(lazy.Close)
	var denied atomic.Bool
	denied.Store(true)
	lazy.open = func(d string) (*store.Store, error) {
		if denied.Load() {
			return nil, fmt.Errorf("whatsapp database: %w", &fs.PathError{Op: "open", Path: d, Err: fs.ErrPermission})
		}
		return store.Open(d)
	}
	require.Error(t, lazy.Ensure())

	ts := httptest.NewUnstartedServer(nil)
	ts.Config.Handler = Handler(context.Background(), s, testToken, allowedHosts(ts.Listener.Addr()),
		lazy.Middleware())
	ts.Start()
	t.Cleanup(ts.Close)
	cs := connectHTTP(t, ts.URL+"/mcp")

	res, err := cs.ListTools(context.Background(), nil)
	require.NoError(t, err, "listing tools needs no access to WhatsApp's data")
	require.Len(t, res.Tools, nineTools)
	got := call(t, cs, toolList, map[string]any{})
	require.True(t, got.IsError)
	require.Contains(t, text(got), "Full Disk Access")
	require.Contains(t, text(got), filepath.Join(stateDir, "whatsapp-mcp-server"))

	denied.Store(false)
	got = call(t, cs, toolList, map[string]any{})
	require.False(t, got.IsError, text(got))
	require.Contains(t, text(got), nameAlice)
}

func TestServeHTTPStopsCleanly(t *testing.T) {
	st, err := store.Open(storetest.Build(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- ServeHTTP(ctx, &Server{Store: st, Drafts: &fakeDrafts{}}, ln, testToken)
	}()
	cs := connectHTTP(t, "http://"+ln.Addr().String()+"/mcp")
	_, err = cs.ListTools(context.Background(), nil)
	require.NoError(t, err)
	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal(errors.New("ServeHTTP did not stop"))
	}
}

func TestDefaultHTTPAddr(t *testing.T) {
	// A later launcher hard-codes this literal and cannot import this package.
	require.Equal(t, "127.0.0.1:47613", DefaultHTTPAddr)
}

// TestHTTPPortInUse: Execute fails, naming the port, when something already listens on it.
func TestHTTPPortInUse(t *testing.T) {
	busy, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = busy.Close() })
	addr := busy.Addr().String()
	_, port, err := net.SplitHostPort(addr)
	require.NoError(t, err)

	app := &cli.App{Flags: []cli.Flag{&cli.StringFlag{Name: "http"}, &cli.StringFlag{Name: "state-dir"},
		&cli.StringFlag{Name: "container-dir"}}, Action: Execute}
	err = app.Run([]string{"serve", "--http", addr, "--state-dir", t.TempDir(), "--container-dir", t.TempDir()})
	require.ErrorContains(t, err, port)
}

func TestHTTPOnlyServesMCPPath(t *testing.T) {
	url := newHTTPServer(t)
	code, _ := post(t, strings.TrimSuffix(url, MCPPath)+"/other", nil)
	require.Equal(t, http.StatusNotFound, code)
}

// TestPermissionHint: the drafting refusal names who holds the drafting permission and what this
// macOS calls it. Over HTTP that is the server launcher, restarted with launchctl; over stdio it is
// the app that runs the client, and before macOS 27.3 the stdio wording is the drafter's default.
func TestPermissionHint(t *testing.T) {
	const sapo = "System & App Protection Override"
	launcher := "/Users/someone/Library/Application Support/whatsapp-mcp/whatsapp-mcp-server"
	got := permissionHint(sapo, launcher)
	require.Equal(t, "this server may not use "+sapo+": grant "+sapo+" to the server launcher "+launcher+
		" (System Settings > Privacy & Security > "+sapo+"), then try again. If it still fails, restart the server with `launchctl kickstart -k "+
		fmt.Sprintf("gui/%d/com.swade1987.whatsapp-mcp.server", os.Getuid())+"`", got)
	require.NotContains(t, got, "Accessibility")

	require.Equal(t, "this server may not use "+sapo+": grant "+sapo+" to the app that runs your MCP client "+
		"(System Settings > Privacy & Security > "+sapo+"), restart it, then try again", permissionHint(sapo, ""))
	require.Equal(t, "this server may not use Accessibility: grant Accessibility to the app that runs your MCP client "+
		"(System Settings > Privacy & Security > Accessibility), restart it, then try again", permissionHint("Accessibility", ""))
}
