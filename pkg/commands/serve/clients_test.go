package serve

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/swade1987/whatsapp-mcp/pkg/store"
	"github.com/swade1987/whatsapp-mcp/pkg/store/storetest"
)

const (
	proxyHost   = "mac.example.ts.net:47614"
	clientToken = "ClientTokenFor0ther1MachineXXXXXXXXXXXXXXXXXXXX"
	// proxyListen is the loopback address the tests give --proxy-http.
	proxyListen = "127.0.0.1:47614"
	// clientName is the one client the tests add.
	clientName = "box"
)

func TestCheckAllowHost(t *testing.T) {
	for in, want := range map[string]string{
		proxyHost:                "mac.example.ts.net:47614",
		" Mac.Example.TS.net:1 ": "mac.example.ts.net:1", //nolint:gocritic // surrounding space is under test
	} {
		got, err := CheckAllowHost(in)
		require.NoError(t, err, in)
		require.Equal(t, want, got)
	}
	for _, bad := range []string{"", "mac.example.ts.net", ":47614", "mac.example:", "mac.example:0", "mac.example:99999",
		"mac.example:+1", "mac.example:01", "mac:47614", "mac.example.:47614", "localhost.:1", "localhost:47614",
		"a.localhost:1", proxyListen, "127.1:1", "2130706433:1", "0x7f000001:1", "100.64.0.1:47614", "[::1]:1",
		"[mac.example]:1", "http://mac.example:1", "mac.example:1/mcp", "user@mac.example:1", "mac example:1", "mac.example:1?x=1",
		"-a.example:1"} {
		_, err := CheckAllowHost(bad)
		require.Error(t, err, bad)
	}
}

func TestCheckProxy(t *testing.T) {
	hosts, err := CheckProxy("--http", "127.0.0.1:47613", "--proxy-http", "", nil)
	require.NoError(t, err)
	require.Nil(t, hosts)
	hosts, err = CheckProxy("--http", "127.0.0.1:47613", "--proxy-http", proxyListen, []string{"Mac.Example.ts.net:47614"})
	require.NoError(t, err)
	require.Equal(t, []string{"mac.example.ts.net:47614"}, hosts)
	for name, tc := range map[string]struct {
		proxy string
		hosts []string
		msg   string
	}{
		"no hosts":      {proxyListen, nil, "go together"},
		"no port":       {"", []string{proxyHost}, "go together"},
		"same port":     {"127.0.0.1:47613", []string{proxyHost}, "must differ"},
		"same, spelled": {"[::ffff:127.0.0.1]:047613", []string{proxyHost}, "must differ"},
		"not loopback":  {"100.64.0.1:47614", []string{proxyHost}, "loopback"},
		"bad host":      {proxyListen, []string{"localhost:47614"}, "loopback name"},
	} {
		_, err := CheckProxy("--http", "127.0.0.1:47613", "--proxy-http", tc.proxy, tc.hosts)
		require.ErrorContains(t, err, tc.msg, name)
	}
}

func TestAddClientValidates(t *testing.T) {
	dir := t.TempDir()
	own, err := LoadOrCreateToken(dir)
	require.NoError(t, err)
	for name, tc := range map[string]struct{ client, token, msg string }{
		"short token":     {clientName, "tooshort", "at least"},
		"space in token":  {clientName, strings.Repeat("a", 20) + " " + strings.Repeat("b", 20), "printable"},
		"server's token":  {clientName, own, "server's own"},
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
	require.NoError(t, AddClient(dir, clientName, clientToken+"\n"))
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
	require.Equal(t, []string{clientName}, names)
	require.NoError(t, RemoveClient(dir, clientName))
	require.ErrorIs(t, RemoveClient(dir, clientName), fs.ErrNotExist)
}

// proxied is a server run as `serve --http --proxy-http --allow-host proxyHost` runs, with one client,
// clientName, holding clientToken, and a reverse proxy in front of the proxy listener that forwards the Host
// its client sent, as `tailscale serve` does.
type proxied struct {
	main, proxy, tailnet string // URLs of the main listener, the proxy listener and the reverse proxy
	state                string
}

func newProxiedServer(t *testing.T) *proxied {
	t.Helper()
	st, err := store.Open(storetest.Build(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	state := t.TempDir()
	require.NoError(t, AddClient(state, clientName, clientToken))
	s := &Server{Store: st, Outbox: &fakeOutbox{}}
	acc := &ProxyAccess{Hosts: []string{proxyHost}, ClientsDir: ClientsDir(state)}

	main := httptest.NewUnstartedServer(nil)
	main.Config.Handler = Handler(context.Background(), s, testToken, allowedHosts(main.Listener.Addr()))
	main.Start()
	t.Cleanup(main.Close)
	proxy := httptest.NewServer(ProxyHandler(context.Background(), s, acc))
	t.Cleanup(proxy.Close)
	target, err := url.Parse(proxy.URL)
	require.NoError(t, err)
	tailnet := httptest.NewServer(&httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(target)
		r.Out.Host = r.In.Host // what tailscale serve does: the Host its client sent reaches the backend
		r.SetXForwarded()
	}})
	t.Cleanup(tailnet.Close)
	return &proxied{main: main.URL + "/mcp", proxy: proxy.URL + "/mcp", tailnet: tailnet.URL + "/mcp", state: state}
}

func withHost(host, tok string) func(*http.Request) {
	return func(r *http.Request) {
		r.Host = host
		r.Header.Set("Authorization", "Bearer "+tok)
	}
}

func viaProxy(tok string) func(*http.Request) { return withHost(proxyHost, tok) }

func hostOf(t *testing.T, rawURL string) string {
	t.Helper()
	u, err := url.Parse(rawURL)
	require.NoError(t, err)
	return u.Host
}

func TestHTTPAdmitsClientTokenOnlyOnProxyListener(t *testing.T) {
	p := newProxiedServer(t)
	code, _ := post(t, p.tailnet, viaProxy(clientToken))
	require.Equal(t, http.StatusOK, code, "the SDK's own Host check must not refuse the proxy host")
	code, _ = post(t, p.tailnet, withHost(strings.ToUpper(proxyHost), clientToken))
	require.Equal(t, http.StatusOK, code, "Host is matched without regard to case")
	code, _ = post(t, p.main, nil)
	require.Equal(t, http.StatusOK, code, "the server's own token works on the main listener")

	code, _ = post(t, p.tailnet, viaProxy(testToken))
	require.Equal(t, http.StatusUnauthorized, code, "the server's own token is refused on the proxy listener")
	for _, h := range []string{hostOf(t, p.main), hostOf(t, p.proxy), "localhost:" + strings.Split(hostOf(t, p.main), ":")[1]} {
		code, _ = post(t, p.tailnet, withHost(h, testToken))
		require.Equal(t, http.StatusForbidden, code, "a proxied request naming loopback Host %s gets nothing", h)
	}
	code, _ = post(t, p.main, withHost(proxyHost, clientToken))
	require.Equal(t, http.StatusForbidden, code, "the main listener never takes the proxy host")
	code, _ = post(t, p.main, func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+clientToken) })
	require.Equal(t, http.StatusUnauthorized, code, "a client token is refused on the main listener")
	for _, h := range []string{"X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "Forwarded", "Tailscale-User-Login"} {
		code, _ = post(t, p.main, func(r *http.Request) { r.Header.Set(h, "x") })
		require.Equal(t, http.StatusForbidden, code, "the main listener refuses a request with %s", h)
	}

	code, _ = post(t, p.tailnet, viaProxy(strings.Repeat("x", len(clientToken))))
	require.Equal(t, http.StatusUnauthorized, code)
	code, _ = post(t, p.tailnet, withHost("other.example.ts.net:47614", clientToken))
	require.Equal(t, http.StatusForbidden, code)
	code, _ = post(t, p.tailnet, func(r *http.Request) {
		viaProxy(clientToken)(r)
		r.Header.Set("Origin", "https://"+proxyHost)
	})
	require.Equal(t, http.StatusForbidden, code, "browsers are refused on the proxy listener too")
}

func TestHTTPClientChangesTakeEffectWithoutRestart(t *testing.T) {
	p := newProxiedServer(t)
	require.NoError(t, RemoveClient(p.state, clientName))
	code, _ := post(t, p.tailnet, viaProxy(clientToken))
	require.Equal(t, http.StatusUnauthorized, code)
	require.NoError(t, AddClient(p.state, clientName, clientToken))
	code, _ = post(t, p.tailnet, viaProxy(clientToken))
	require.Equal(t, http.StatusOK, code)
}

func TestHTTPSkipsClientHashReadableByOthers(t *testing.T) {
	p := newProxiedServer(t)
	require.NoError(t, os.Chmod(filepath.Join(ClientsDir(p.state), "box.sha256"), 0o644))
	code, _ := post(t, p.tailnet, viaProxy(clientToken))
	require.Equal(t, http.StatusUnauthorized, code)
}

func TestHTTPRefusesClientsDirOthersCanUse(t *testing.T) {
	p := newProxiedServer(t)
	require.NoError(t, os.Chmod(ClientsDir(p.state), 0o777))
	code, _ := post(t, p.tailnet, viaProxy(clientToken))
	require.Equal(t, http.StatusUnauthorized, code)
	require.ErrorContains(t, AddClient(p.state, "other", clientToken), "chmod 700")

	require.NoError(t, os.Chmod(ClientsDir(p.state), 0o700))
	moved := filepath.Join(t.TempDir(), "clients")
	require.NoError(t, os.Rename(ClientsDir(p.state), moved))
	require.NoError(t, os.Symlink(moved, ClientsDir(p.state)))
	code, _ = post(t, p.tailnet, viaProxy(clientToken))
	require.Equal(t, http.StatusUnauthorized, code, "a symlinked clients directory is refused")
}

func TestHTTPRefusesProxyHostWhenNoneAllowed(t *testing.T) {
	srv := newHTTPServer(t)
	code, _ := post(t, srv, viaProxy(clientToken))
	require.Equal(t, http.StatusForbidden, code)
}

func TestServeWithProxyServesBothListeners(t *testing.T) {
	st, err := store.Open(storetest.Build(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	state := t.TempDir()
	require.NoError(t, AddClient(state, clientName, clientToken))
	listen := func() net.Listener {
		ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
		require.NoError(t, err)
		return ln
	}
	ln, proxyLn := listen(), listen()
	acc := &ProxyAccess{Hosts: []string{proxyHost}, ClientsDir: ClientsDir(state)}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- ServeWithProxy(ctx, &Server{Store: st, Outbox: &fakeOutbox{}}, ln, proxyLn, testToken, acc)
	}()

	code, _ := post(t, "http://"+ln.Addr().String()+"/mcp", nil)
	require.Equal(t, http.StatusOK, code)
	code, _ = post(t, "http://"+proxyLn.Addr().String()+"/mcp", viaProxy(clientToken))
	require.Equal(t, http.StatusOK, code)
	code, _ = post(t, "http://"+proxyLn.Addr().String()+"/mcp", withHost(ln.Addr().String(), testToken))
	require.Equal(t, http.StatusForbidden, code)
	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal(errors.New("ServeWithProxy did not stop"))
	}
}

// TestServeWithProxyStopsWhenOneListenerFails: the job must exit, so launchd restarts it, rather than
// go on serving one listener alone.
func TestServeWithProxyStopsWhenOneListenerFails(t *testing.T) {
	for name, pick := range map[string]func(ln, proxyLn net.Listener) net.Listener{
		"main":  func(ln, _ net.Listener) net.Listener { return ln },
		"proxy": func(_, proxyLn net.Listener) net.Listener { return proxyLn },
	} {
		t.Run(name, func(t *testing.T) {
			listen := func() net.Listener {
				ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
				require.NoError(t, err)
				return ln
			}
			ln, proxyLn := listen(), listen()
			done := make(chan error, 1)
			go func() {
				done <- ServeWithProxy(context.Background(), &Server{Outbox: &fakeOutbox{}}, ln, proxyLn, testToken,
					&ProxyAccess{Hosts: []string{proxyHost}, ClientsDir: t.TempDir()})
			}()
			_ = pick(ln, proxyLn).Close()
			select {
			case err := <-done:
				require.Error(t, err)
			case <-time.After(10 * time.Second):
				t.Fatal("ServeWithProxy went on with one listener")
			}
		})
	}
}

func TestHTTPMainListenerRefusesAProxyPointedAtIt(t *testing.T) {
	srv := newHTTPServer(t)
	target, err := neturl(srv)
	require.NoError(t, err)
	misrouted := httptest.NewServer(&httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(target)
		r.Out.Host = r.In.Host
		r.SetXForwarded()
	}})
	t.Cleanup(misrouted.Close)
	code, _ := post(t, misrouted.URL+"/mcp", withHost(target.Host, testToken))
	require.Equal(t, http.StatusForbidden, code)
}

func neturl(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	u.Path = ""
	return u, nil
}
