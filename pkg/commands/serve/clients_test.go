package serve

import (
	"context"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/swade1987/whatsapp-mcp/pkg/store"
	"github.com/swade1987/whatsapp-mcp/pkg/store/storetest"
)

const (
	proxyHost   = "mac.example.ts.net:47613"
	clientToken = "ClientTokenFor0ther1MachineXXXXXXXXXXXXXXXXXXXX"
)

func TestCheckAllowHost(t *testing.T) {
	for in, want := range map[string]string{
		"mac.example.ts.net:47613": "mac.example.ts.net:47613",
		"Mac.Example.TS.net":       "mac.example.ts.net",
	} {
		got, err := CheckAllowHost(in)
		require.NoError(t, err, in)
		require.Equal(t, want, got)
	}
	for _, bad := range []string{"", "http://mac.example:1", "mac.example/mcp", "user@mac.example", "mac example",
		"localhost:47613", "a.localhost", "127.0.0.1:47613", "100.64.0.1:47613", "[::1]:1", "mac.example?x=1"} {
		_, err := CheckAllowHost(bad)
		require.Error(t, err, bad)
	}
}

func TestAddClientValidates(t *testing.T) {
	dir := t.TempDir()
	own, err := LoadOrCreateToken(dir)
	require.NoError(t, err)
	for name, tc := range map[string]struct{ client, token, msg string }{
		"short token":     {"box", "tooshort", "at least"},
		"space in token":  {"box", strings.Repeat("a", 20) + " " + strings.Repeat("b", 20), "printable"},
		"server's token":  {"box", own, "server's own"},
		"bad client name": {"Box/../x", clientToken, "client name"},
	} {
		require.ErrorContains(t, AddClient(dir, tc.client, tc.token), tc.msg, name)
	}
	names, err := ListClients(dir)
	require.NoError(t, err)
	require.Empty(t, names)
}

func TestAddClientKeepsOnlyAPrivateHash(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, AddClient(dir, "box", clientToken+"\n"))
	path := filepath.Join(ClientsDir(dir), "box.sha256")
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NotContains(t, string(b), clientToken)
	require.Len(t, strings.TrimSpace(string(b)), 64)
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	dinfo, err := os.Stat(ClientsDir(dir))
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o700), dinfo.Mode().Perm())

	names, err := ListClients(dir)
	require.NoError(t, err)
	require.Equal(t, []string{"box"}, names)
	require.NoError(t, RemoveClient(dir, "box"))
	require.ErrorIs(t, RemoveClient(dir, "box"), fs.ErrNotExist)
}

// newProxiedServer serves the fixture store as `serve --http --allow-host proxyHost` does, with one
// client, "box", holding clientToken. It returns the URL and the state directory.
func newProxiedServer(t *testing.T) (string, string) {
	t.Helper()
	st, err := store.Open(storetest.Build(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	state := t.TempDir()
	require.NoError(t, AddClient(state, "box", clientToken))
	ts := httptest.NewUnstartedServer(nil)
	acc := &Access{Token: testToken, ProxyHosts: []string{proxyHost}, ClientsDir: ClientsDir(state)}
	ts.Config.Handler = Handler(context.Background(), &Server{Store: st, Drafter: &fakeDrafter{}}, acc,
		allowedHosts(ts.Listener.Addr()))
	ts.Start()
	t.Cleanup(ts.Close)
	return ts.URL + "/mcp", state
}

func viaProxy(tok string) func(*http.Request) {
	return func(r *http.Request) {
		r.Host = proxyHost
		r.Header.Set("Authorization", "Bearer "+tok)
	}
}

func TestHTTPAdmitsClientTokenOnlyThroughProxyHost(t *testing.T) {
	url, _ := newProxiedServer(t)
	code, _ := post(t, url, viaProxy(clientToken))
	require.Equal(t, http.StatusOK, code, "the SDK's own Host check must not refuse the proxy host")
	code, _ = post(t, url, func(r *http.Request) {
		r.Host = strings.ToUpper(proxyHost)
		r.Header.Set("Authorization", "Bearer "+clientToken)
	})
	require.Equal(t, http.StatusOK, code, "Host is matched without regard to case")

	code, _ = post(t, url, nil)
	require.Equal(t, http.StatusOK, code, "the server's own token still works on loopback")

	code, _ = post(t, url, viaProxy(testToken))
	require.Equal(t, http.StatusUnauthorized, code, "the server's own token is refused on the proxy host")
	code, _ = post(t, url, func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+clientToken) })
	require.Equal(t, http.StatusUnauthorized, code, "a client token is refused on loopback")
	code, _ = post(t, url, viaProxy(strings.Repeat("x", len(clientToken))))
	require.Equal(t, http.StatusUnauthorized, code)
	code, _ = post(t, url, func(r *http.Request) { r.Host = "other.example.ts.net:47613" })
	require.Equal(t, http.StatusForbidden, code)
	code, _ = post(t, url, func(r *http.Request) {
		viaProxy(clientToken)(r)
		r.Header.Set("Origin", "https://"+proxyHost)
	})
	require.Equal(t, http.StatusForbidden, code, "browsers are refused on the proxy host too")
}

func TestHTTPClientChangesTakeEffectWithoutRestart(t *testing.T) {
	url, state := newProxiedServer(t)
	require.NoError(t, RemoveClient(state, "box"))
	code, _ := post(t, url, viaProxy(clientToken))
	require.Equal(t, http.StatusUnauthorized, code)
	require.NoError(t, AddClient(state, "box", clientToken))
	code, _ = post(t, url, viaProxy(clientToken))
	require.Equal(t, http.StatusOK, code)
}

func TestHTTPSkipsClientHashReadableByOthers(t *testing.T) {
	url, state := newProxiedServer(t)
	require.NoError(t, os.Chmod(filepath.Join(ClientsDir(state), "box.sha256"), 0o644))
	code, _ := post(t, url, viaProxy(clientToken))
	require.Equal(t, http.StatusUnauthorized, code)
}

func TestHTTPRefusesProxyHostWhenNoneAllowed(t *testing.T) {
	url := newHTTPServer(t)
	code, _ := post(t, url, viaProxy(clientToken))
	require.Equal(t, http.StatusForbidden, code)
}
