package setup

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/swade1987/whatsapp-mcp/launchd"
)

const (
	// ServeAgentLabel is the launchd label of the job that runs `serve --http` in the login session.
	ServeAgentLabel = "com.mieubrisse.whatsapp-mcp.serve"
	// legacyServeAgentLabel is the label earlier builds of this fork used. Installing unloads a job
	// still loaded under it and removes its plist, so two servers never compete for the port.
	legacyServeAgentLabel = "com.swade1987.whatsapp-mcp.serve"
)

// ServeAgent says how to install the HTTP server job.
type ServeAgent struct {
	StateDir string // the binary is copied to <StateDir>/bin/whatsapp-mcp
	Home     string
	BinSrc   string // the whatsapp-mcp binary to copy
	Addr     string // the loopback host:port to serve on
	// BackupEvery is how often the server also runs the backup; 0 means never.
	BackupEvery time.Duration
	Launchctl   func(args ...string) error
}

// ServeAgentResult is what InstallServeAgent did.
type ServeAgentResult struct {
	Bin       string // the installed binary, which is what Full Disk Access and Accessibility are granted to
	Plist     string
	BinCopied bool // the installed binary changed, so grants given to the old one no longer apply
}

// ServeBinPath is where InstallServeAgent puts the binary the job runs. It is outside any package
// manager's reach, so upgrading Homebrew's whatsapp-mcp never replaces the file holding the grants.
func ServeBinPath(stateDir string) string { return filepath.Join(stateDir, "bin", "whatsapp-mcp") }

// ServePlistPath is where the job definition goes.
func ServePlistPath(home string) string {
	return filepath.Join(home, "Library", "LaunchAgents", ServeAgentLabel+".plist")
}

// InstallServeAgent copies a.BinSrc to ServeBinPath unless the same bytes are already there, writes
// the job definition and (re)loads it into the login session. A symlinked job file is refused.
func InstallServeAgent(a *ServeAgent) (ServeAgentResult, error) {
	res := ServeAgentResult{Bin: ServeBinPath(a.StateDir), Plist: ServePlistPath(a.Home)}
	if info, err := os.Lstat(res.Plist); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return res, fmt.Errorf("%s is a symlink, so it was left alone; remove it and run this again", res.Plist)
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
	plist, err := renderPlist(launchd.ServePlist,
		"@BIN@", res.Bin, "@ADDR@", a.Addr, "@BACKUP_EVERY@", a.BackupEvery.String(),
		"@HOME@", a.Home, "@LOG@", filepath.Join(a.StateDir, "serve.log"))
	if err != nil {
		return res, err
	}
	if err := os.MkdirAll(filepath.Dir(res.Plist), 0o755); err != nil {
		return res, fmt.Errorf("create %s: %w", filepath.Dir(res.Plist), err)
	}
	if err := replaceFile(res.Plist, bytes.NewReader(plist), 0o644); err != nil {
		return res, fmt.Errorf("write %s: %w", res.Plist, err)
	}
	if err := removeLegacyServeAgent(a.Home, a.Launchctl); err != nil {
		return res, err
	}
	if err := load(a.Launchctl, ServeAgentLabel, res.Plist); err != nil {
		return res, err
	}
	return res, nil
}

// removeLegacyServeAgent unloads the job under its old label, if loaded, and removes its plist.
func removeLegacyServeAgent(home string, launchctl func(args ...string) error) error {
	_ = launchctl("bootout", agentTarget(legacyServeAgentLabel)) // fails when the job is not loaded, which is fine
	p := filepath.Join(home, "Library", "LaunchAgents", legacyServeAgentLabel+".plist")
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove the old job file %s: %w", p, err)
	}
	return nil
}

// UninstallServeAgent unloads the job and removes its definition. The installed binary and the
// token are kept, so reinstalling keeps the grants and clients keep working.
func UninstallServeAgent(home string, launchctl func(args ...string) error) error {
	_ = launchctl("bootout", agentTarget(ServeAgentLabel)) // fails when the job is not loaded, which is fine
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
