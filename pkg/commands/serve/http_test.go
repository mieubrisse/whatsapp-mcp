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
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"github.com/swade1987/whatsapp-mcp/pkg/draft"
	"github.com/swade1987/whatsapp-mcp/pkg/store"
	"github.com/swade1987/whatsapp-mcp/pkg/store/storetest"
)

const (
	initializeBody = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18",` +
		`"capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`
	testToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

func TestCheckLoopback(t *testing.T) {
	for _, ok := range []string{"127.0.0.1:47613", "127.0.0.2:1", "[::1]:8080"} {
		require.NoError(t, CheckLoopback("--http", ok), ok)
	}
	for _, bad := range []string{"0.0.0.0:47613", "[::]:1", "localhost:47613", "192.168.1.20:47613", ":47613",
		"127.0.0.1", "example.com:80", ""} {
		require.Error(t, CheckLoopback("--http", bad), bad)
	}
}

func TestTokenCreatedPrivateAndStable(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	tok, err := LoadOrCreateToken(dir)
	require.NoError(t, err)
	require.Len(t, tok, 64)
	info, err := os.Stat(TokenPath(dir))
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	dinfo, err := os.Stat(dir)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o700), dinfo.Mode().Perm())

	again, err := LoadOrCreateToken(dir)
	require.NoError(t, err)
	require.Equal(t, tok, again)
	read, err := ReadToken(dir)
	require.NoError(t, err)
	require.Equal(t, tok, read)
}

func TestReadTokenMissing(t *testing.T) {
	_, err := ReadToken(t.TempDir())
	require.ErrorIs(t, err, fs.ErrNotExist)
}

func TestTokenRefusedWhenReadableByOthers(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(TokenPath(dir), []byte(testToken+"\n"), 0o600))
	require.NoError(t, os.Chmod(TokenPath(dir), 0o644))
	_, err := LoadOrCreateToken(dir)
	require.ErrorContains(t, err, "other users")
}

func TestTokenRefusedWhenOwnedByAnotherUser(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(TokenPath(dir), []byte(testToken+"\n"), 0o600))
	own := getuid
	t.Cleanup(func() { getuid = own })
	getuid = func() int { return own() + 1 }
	_, err := LoadOrCreateToken(dir)
	require.ErrorContains(t, err, "not owned by you")
}

// TestTokenCreatedOnceUnderRace starts many first runs at once: all must get the same token, and no
// temporary file may be left behind.
func TestTokenCreatedOnceUnderRace(t *testing.T) {
	dir := t.TempDir()
	const n = 20
	toks := make([]string, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			toks[i], errs[i] = LoadOrCreateToken(dir)
		}(i)
	}
	wg.Wait()
	for i := range n {
		require.NoError(t, errs[i])
		require.Equal(t, toks[0], toks[i])
	}
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1, "only the token file remains")
}

// TestTokenIgnoresStrayTempFile is the state a process killed mid-write leaves: a temporary file and
// no token. The next run must create a token as usual.
func TestTokenIgnoresStrayTempFile(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "."+TokenFile+".123.tmp"), nil, 0o600))
	tok, err := LoadOrCreateToken(dir)
	require.NoError(t, err)
	require.Len(t, tok, 64)
}

func TestTokenRefusedWhenSymlinkOrGarbage(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "elsewhere")
	require.NoError(t, os.WriteFile(target, []byte(testToken), 0o600))
	require.NoError(t, os.Symlink(target, TokenPath(dir)))
	_, err := LoadOrCreateToken(dir)
	require.ErrorContains(t, err, "not a regular file")

	dir = t.TempDir()
	require.NoError(t, os.WriteFile(TokenPath(dir), []byte("not a token"), 0o600))
	_, err = LoadOrCreateToken(dir)
	require.ErrorContains(t, err, "does not hold")
}

// newHTTPServer serves the fixture store over HTTP with testToken, on a real loopback listener.
func newHTTPServer(t *testing.T) string {
	t.Helper()
	st, err := store.Open(storetest.Build(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	ts := httptest.NewUnstartedServer(nil)
	ts.Config.Handler = Handler(context.Background(), &Server{Store: st, Drafter: &fakeDrafter{}},
		&Access{Token: testToken}, allowedHosts(ts.Listener.Addr()))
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
	require.Len(t, res.Tools, 5)
	got := call(t, cs, toolList, map[string]any{})
	require.False(t, got.IsError, text(got))
	require.Contains(t, text(got), nameAlice)
}

func TestHTTPLazyStoreReportsMissingAccessThenRecovers(t *testing.T) {
	dir := storetest.Build(t)
	s := &Server{}
	lazy := newLazyStore(dir, s, draft.DefaultEnv())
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
	ts.Config.Handler = Handler(context.Background(), s, &Access{Token: testToken}, allowedHosts(ts.Listener.Addr()),
		lazy.Middleware())
	ts.Start()
	t.Cleanup(ts.Close)
	cs := connectHTTP(t, ts.URL+"/mcp")

	res, err := cs.ListTools(context.Background(), nil)
	require.NoError(t, err, "listing tools needs no access to WhatsApp's data")
	require.Len(t, res.Tools, 5)
	got := call(t, cs, toolList, map[string]any{})
	require.True(t, got.IsError)
	require.Contains(t, text(got), "Full Disk Access")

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
		done <- ServeHTTP(ctx, &Server{Store: st, Drafter: &fakeDrafter{}}, ln, nil, &Access{Token: testToken})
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
