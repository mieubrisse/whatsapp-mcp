package serve

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"go.uber.org/zap"
)

// Client tokens let a client that reaches the server through a reverse proxy on the same Mac, such as
// `tailscale serve` for another machine on the user's tailnet, use a token of its own. The server keeps
// only each token's SHA-256, one file per client in the state directory, so the Mac holds no copy of
// another machine's token. Client tokens are admitted only on the proxy listener (--proxy-http), and the
// server's own token only on the main one (--http), so neither works on the other's port whatever Host a
// request names.
const (
	// ClientsDirName is the directory, in the state directory, holding one <name>.sha256 file per client.
	ClientsDirName = "http-clients"

	clientHashSuffix = ".sha256"
	// minClientTokenLen is the shortest client token accepted: 32 random letters and digits carry about
	// 190 bits, far past guessing.
	minClientTokenLen = 32
)

var clientNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// ClientsDir is where the client token hashes live in stateDir.
func ClientsDir(stateDir string) string { return filepath.Join(stateDir, ClientsDirName) }

// dnsNamePattern matches a lower-case DNS name of two or more labels whose last label starts with a
// letter, so that no spelling of an IP address (127.1, 2130706433, 0x7f000001) passes, nor a trailing dot.
var dnsNamePattern = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)

// CheckAllowHost returns h, lower-cased, if it can be an --allow-host value: a DNS name and port, exactly
// as a proxy forwards it in the Host header. IP addresses and loopback names are refused.
func CheckAllowHost(h string) (string, error) {
	h = strings.ToLower(strings.TrimSpace(h))
	bad := fmt.Errorf("--allow-host %q is not name:port, such as mac.example.ts.net:47614", h)
	name, port, err := net.SplitHostPort(h)
	if err != nil || strings.HasPrefix(h, "[") {
		return "", bad
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
		return "", bad
	}
	if ip := net.ParseIP(name); ip != nil {
		return "", fmt.Errorf("--allow-host %q is an IP address; give the name the proxy is reached at", h)
	}
	if name == "localhost" || strings.HasSuffix(name, ".localhost") {
		return "", fmt.Errorf("--allow-host %q is a loopback name; give the name the proxy is reached at", h)
	}
	if !dnsNamePattern.MatchString(name) {
		return "", bad
	}
	return h, nil
}

// CheckProxy checks the proxy listener's address (proxyAddr, from option proxyFlag) against the main one
// (addr, from addrFlag) and returns the --allow-host values, checked. The proxy address and the allowed
// hosts go together: neither given means no proxy listener.
func CheckProxy(addrFlag, addr, proxyFlag, proxyAddr string, allowHosts []string) ([]string, error) {
	if proxyAddr == "" && len(allowHosts) == 0 {
		return nil, nil
	}
	if proxyAddr == "" || len(allowHosts) == 0 {
		return nil, fmt.Errorf("%s and --allow-host go together: the port the proxy forwards to, and the Host it forwards", proxyFlag)
	}
	if err := CheckLoopback(proxyFlag, proxyAddr); err != nil {
		return nil, err
	}
	if sameAddr(proxyAddr, addr) {
		return nil, fmt.Errorf("%s %q must differ from %s, so each port takes only its own tokens", proxyFlag, proxyAddr, addrFlag)
	}
	var hosts []string
	for _, h := range allowHosts {
		h, err := CheckAllowHost(h)
		if err != nil {
			return nil, err
		}
		hosts = append(hosts, h)
	}
	return hosts, nil
}

// AddClient records the SHA-256 of token as client name's token, replacing an earlier one of that name,
// so it is also how a client's token is changed.
func AddClient(stateDir, name, token string) error {
	if !clientNamePattern.MatchString(name) {
		return fmt.Errorf("client name %q must be lower-case letters, digits and hyphens, at most 32 of them", name)
	}
	token = strings.TrimSpace(token)
	if len(token) < minClientTokenLen {
		return fmt.Errorf("the token is %d characters; give at least %d random ones", len(token), minClientTokenLen)
	}
	for _, r := range token {
		if r <= ' ' || r > '~' {
			return errors.New("the token must be printable ASCII with no spaces, since it travels in an HTTP header")
		}
	}
	if own, err := ReadToken(stateDir); err == nil && subtle.ConstantTimeCompare([]byte(own), []byte(token)) == 1 {
		return errors.New("that is the server's own token; give the client a token of its own")
	}
	dir := ClientsDir(stateDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	if err := checkPrivateDir(dir); err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(token))
	return writePrivate(filepath.Join(dir, name+clientHashSuffix), hex.EncodeToString(sum[:])+"\n")
}

// RemoveClient deletes client name's token hash. It reports fs.ErrNotExist when there is none.
func RemoveClient(stateDir, name string) error {
	if !clientNamePattern.MatchString(name) {
		return fmt.Errorf("client name %q is not one AddClient would have written", name)
	}
	return os.Remove(filepath.Join(ClientsDir(stateDir), name+clientHashSuffix))
}

// ListClients returns the names of the clients with a token hash, sorted.
func ListClients(stateDir string) ([]string, error) {
	entries, err := os.ReadDir(ClientsDir(stateDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if name, ok := strings.CutSuffix(e.Name(), clientHashSuffix); ok && clientNamePattern.MatchString(name) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names, nil
}

// matchClient returns the name of the client whose token auth carries as "Bearer <token>". It reads
// dir on every call, so adding or removing a client takes effect without a restart. A hash file that is
// not private to this user, or does not hold a hash, is skipped and logged, never trusted.
func matchClient(dir, auth string) (string, bool) {
	tok, ok := strings.CutPrefix(auth, "Bearer ")
	if !ok || tok == "" {
		return "", false
	}
	sum := sha256.Sum256([]byte(tok))
	if err := checkPrivateDir(dir); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			zap.L().Warn("refused the HTTP client tokens", zap.Error(err))
		}
		return "", false
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		zap.L().Warn("cannot read the HTTP client tokens", zap.String("dir", dir), zap.Error(err))
		return "", false
	}
	match := ""
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), clientHashSuffix)
		if !ok || !clientNamePattern.MatchString(name) {
			continue
		}
		want, err := readClientHash(filepath.Join(dir, e.Name()))
		if err != nil {
			zap.L().Warn("skipped an HTTP client token", zap.String("client", name), zap.Error(err))
			continue
		}
		if subtle.ConstantTimeCompare(sum[:], want) == 1 {
			match = name
		}
	}
	return match, match != ""
}

// sameAddr reports whether two loopback host:port values, already checked, name the same socket, however
// they are spelled (047613, ::ffff:127.0.0.1).
func sameAddr(a, b string) bool {
	ah, ap, _ := net.SplitHostPort(a)
	bh, bp, _ := net.SplitHostPort(b)
	an, aerr := strconv.Atoi(ap)
	bn, berr := strconv.Atoi(bp)
	return aerr == nil && berr == nil && an == bn && net.ParseIP(ah).Equal(net.ParseIP(bh))
}

// checkPrivateDir refuses dir unless it is a real directory (not a symlink), owned by this user, that
// no other user can read or write, so nobody else can add a client. A missing dir wraps fs.ErrNotExist.
func checkPrivateDir(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}
	if st, ok := info.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != os.Getuid() {
		return fmt.Errorf("%s is not owned by you", dir)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%s can be used by other users (mode %v); run chmod 700 on it", dir, info.Mode().Perm())
	}
	return nil
}

// readClientHash reads a client's token hash, refusing a file that is a symlink, not regular, owned by
// another user or readable by other users, as readToken does for the server's own token.
func readClientHash(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	if st, ok := info.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != os.Getuid() {
		return nil, fmt.Errorf("%s is not owned by you", path)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("%s can be read by other users (mode %v)", path, info.Mode().Perm())
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	sum, err := hex.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(sum) != sha256.Size {
		return nil, fmt.Errorf("%s does not hold a SHA-256", path)
	}
	return sum, nil
}

// writePrivate writes content to path (mode 0600) through a temporary file renamed over it, so path is
// never half-written.
func writePrivate(path, content string) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp") // mode 0600
	if err != nil {
		return fmt.Errorf("create a temporary file beside %s: %w", path, err)
	}
	tmp := f.Name()
	defer func() { _ = os.Remove(tmp) }()
	if _, err := f.WriteString(content); err != nil {
		_ = f.Close()
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("create %s: %w", path, err)
	}
	return nil
}
