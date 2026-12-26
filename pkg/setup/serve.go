package setup

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/swade1987/whatsapp-mcp/launchd"
	"github.com/swade1987/whatsapp-mcp/pkg/localhttp"
)

const (
	// ServeAgentLabel is the launchd label of the job that runs `serve --http` in the login session.
	ServeAgentLabel = "com.mieubrisse.whatsapp-mcp.serve"
	// legacyServeAgentLabel is the label earlier builds of this fork used. Installing unloads a job
	// still loaded under it and removes its plist, so two servers never compete for the port.
	legacyServeAgentLabel = "com.swade1987.whatsapp-mcp.serve"
)

var (
	serveAgent = &agent{
		label: ServeAgentLabel, log: "serve.log", template: launchd.ServePlist, what: "HTTP server job",
	}
	legacyServeAgent = &agent{label: legacyServeAgentLabel}
)

// ServeAgent says how to install the HTTP server job.
type ServeAgent struct {
	StateDir string // the binary is copied to <StateDir>/bin/whatsapp-mcp, unless InPlace
	Home     string
	BinSrc   string // the whatsapp-mcp binary to copy, or with InPlace to run where it is
	// InPlace runs BinSrc where it is rather than copying it, for a binary kept at a stable path of
	// the user's choosing. BinSrc must then pass CheckInPlacePath.
	InPlace bool
	Addr    string // the loopback host:port to serve on
	// BackupEvery is how often the server also runs the backup; 0 means never.
	BackupEvery time.Duration
	// ProxyAddr and AllowHosts are passed to the server as --proxy-http and --allow-host, already
	// checked by serve.CheckProxy; both empty means no proxy listener.
	ProxyAddr  string
	AllowHosts []string
	Launchctl  func(args ...string) error
}

// ServeAgentResult is what InstallServeAgent did.
type ServeAgentResult struct {
	Bin       string // the installed binary, which is what Full Disk Access and Accessibility are granted to
	Plist     string
	BinCopied bool // the installed binary changed, so grants given to the old one no longer apply
	InPlace   bool // the job runs Bin where it was, with no copy
	// RemovedCopy is the path of a copy an earlier install left in the state directory, removed by an
	// in-place install so only one binary looks granted; "" if there was none.
	RemovedCopy string
}

// unstableDirs are where a binary that will not stay put lives: temporary directories, including
// the one `go run` builds into, and Homebrew's Cellar, whose versioned paths change on upgrade.
var unstableDirs = []string{"/tmp", "/private/tmp", "/var/folders", "/private/var/folders"}

// checkInPlace is CheckInPlacePath against this machine's temporary directory; tests, whose files
// all live in a temporary directory, replace it.
var checkInPlace = func(bin string) error { return CheckInPlacePath(bin, os.TempDir()) }

// CheckInPlacePath refuses a path the LaunchAgent cannot run from for good: one that is not absolute
// and clean, or one in a temporary directory (tempDir is os.TempDir()) or Homebrew's Cellar.
func CheckInPlacePath(bin, tempDir string) error {
	if !filepath.IsAbs(bin) || filepath.Clean(bin) != bin {
		return fmt.Errorf("--in-place needs an absolute, clean path to the binary, not %q", bin)
	}
	dirs := append([]string{filepath.Clean(tempDir)}, unstableDirs...)
	for _, d := range dirs {
		if rel, err := filepath.Rel(d, bin); err == nil && rel != ".." && !strings.HasPrefix(rel, "../") {
			return fmt.Errorf("--in-place refuses %s: it is in the temporary directory %s, which is cleared; "+
				"build the binary at a stable path and run install from there", bin, d)
		}
	}
	if strings.Contains(bin, "/Cellar/") {
		return fmt.Errorf("--in-place refuses %s: Homebrew replaces Cellar paths on upgrade; "+
			"install without --in-place, which copies the binary instead", bin)
	}
	return nil
}

// ServeBinPath is where InstallServeAgent puts the binary the job runs. It is outside any package
// manager's reach, so upgrading Homebrew's whatsapp-mcp never replaces the file holding the grants.
func ServeBinPath(stateDir string) string { return filepath.Join(stateDir, "bin", "whatsapp-mcp") }

// ServePlistPath is where the job definition goes.
func ServePlistPath(home string) string { return serveAgent.plistPath(home) }

// InstallServeAgent copies a.BinSrc to ServeBinPath unless the same bytes are already there, writes
// the job definition and (re)loads it into the login session. A symlinked job file is refused, and so
// is an address the server job of `whatsapp-mcp setup` already serves on.
func InstallServeAgent(a *ServeAgent) (ServeAgentResult, error) {
	res := ServeAgentResult{Bin: ServeBinPath(a.StateDir), Plist: ServePlistPath(a.Home)}
	if a.Addr == localhttp.DefaultAddr && ServerAgentInstalled(a.Home) {
		return res, fmt.Errorf("`whatsapp-mcp setup` already installed a server on %s, the job %s, and two servers cannot share "+
			"the address. Remove that one first: `launchctl bootout %s`, then delete %s",
			a.Addr, ServerAgentLabel, ServerAgentTarget(), serverAgent.plistPath(a.Home))
	}
	if a.InPlace {
		res.Bin, res.InPlace = a.BinSrc, true
		if err := checkInPlace(res.Bin); err != nil {
			return res, err
		}
	}
	if info, err := os.Lstat(res.Plist); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return res, fmt.Errorf("%s is a symlink, so it was left alone; remove it and run this again", res.Plist)
	}
	if a.InPlace {
		removed, err := removeStaleCopy(ServeBinPath(a.StateDir), res.Bin)
		if err != nil {
			return res, err
		}
		res.RemovedCopy = removed
		err = writeAndLoad(a, &res)
		return res, err
	}
	if err := os.MkdirAll(filepath.Dir(res.Bin), 0o700); err != nil {
		return res, fmt.Errorf("create %s: %w", filepath.Dir(res.Bin), err)
	}
	same, err := sameContents(a.BinSrc, res.Bin)
	if err != nil {
		return res, err
	}
	if !same {
		if err := copyLauncher(a.BinSrc, res.Bin); err != nil {
			return res, err
		}
		res.BinCopied = true
	}
	err = writeAndLoad(a, &res)
	return res, err
}

// removeStaleCopy removes the copy an earlier install put at copyPath, unless it is bin itself,
// along with its directory if that is then empty. It returns copyPath if it removed it.
func removeStaleCopy(copyPath, bin string) (string, error) {
	if copyPath == bin {
		return "", nil
	}
	if err := os.Remove(copyPath); errors.Is(err, fs.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", fmt.Errorf("remove the old copy %s: %w", copyPath, err)
	}
	_ = os.Remove(filepath.Dir(copyPath)) // fails if something else is in it, which is fine
	return copyPath, nil
}

// writeAndLoad writes the job definition for res.Bin and (re)loads it.
func writeAndLoad(a *ServeAgent, res *ServeAgentResult) error {
	job := *serveAgent
	job.template = strings.NewReplacer("@ADDR@", xmlText(a.Addr), "@BACKUP_EVERY@", xmlText(a.BackupEvery.String()),
		"@PROXY_ARGS@\n", proxyArgs(a)).Replace(job.template)
	plist, err := job.render(res.Bin, a.Home, filepath.Join(a.StateDir, job.log))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(res.Plist), 0o755); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(res.Plist), err)
	}
	if err := replaceFile(res.Plist, bytes.NewReader(plist), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", res.Plist, err)
	}
	if err := removeLegacyServeAgent(a.Home, a.Launchctl); err != nil {
		return err
	}
	return load(a.Launchctl, job.target(), res.Plist)
}

// proxyArgs is the proxy options as the lines of the job's argument list, "" when there are none.
func proxyArgs(a *ServeAgent) string {
	var b strings.Builder
	arg := func(name, value string) {
		fmt.Fprintf(&b, "\t\t<string>%s</string>\n\t\t<string>%s</string>\n", name, xmlText(value))
	}
	if a.ProxyAddr != "" {
		arg("--proxy-http", a.ProxyAddr)
	}
	for _, h := range a.AllowHosts {
		arg("--allow-host", h)
	}
	return b.String()
}

// xmlText escapes s for the text of an XML element.
func xmlText(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s)) // writing to a strings.Builder cannot fail
	return b.String()
}

// removeLegacyServeAgent unloads the job under its old label, if loaded, and removes its plist.
func removeLegacyServeAgent(home string, launchctl func(args ...string) error) error {
	_ = launchctl("bootout", legacyServeAgent.target()) // fails when the job is not loaded, which is fine
	p := legacyServeAgent.plistPath(home)
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove the old job file %s: %w", p, err)
	}
	return nil
}

// UninstallServeAgent unloads the job and removes its definition. The installed binary and the
// token are kept, so reinstalling keeps the grants and clients keep working.
func UninstallServeAgent(home string, launchctl func(args ...string) error) error {
	_ = launchctl("bootout", serveAgent.target()) // fails when the job is not loaded, which is fine
	if err := os.Remove(ServePlistPath(home)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return removeLegacyServeAgent(home, launchctl)
}

// sameContents reports whether dst exists and holds exactly src's bytes.
func sameContents(src, dst string) (bool, error) {
	a, err := os.ReadFile(src)
	if err != nil {
		return false, fmt.Errorf("read %s: %w", src, err)
	}
	b, err := os.ReadFile(dst)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read %s: %w", dst, err)
	}
	return bytes.Equal(a, b), nil
}
