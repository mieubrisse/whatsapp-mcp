package setup

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/swade1987/whatsapp-mcp/launchd"
)

// bootstrapRetryDelay is how long to wait before retrying a failed launchctl bootstrap.
var bootstrapRetryDelay = time.Second

const (
	// BackupAgentLabel is the launchd label of the hourly backup job.
	BackupAgentLabel = "com.swade1987.whatsapp-mcp.backup"
	launcherFile     = "whatsapp-mcp-backup"
)

// InstallBackupAgent installs the hourly backup job and returns the launcher's path. installed
// reports whether the launcher was copied in this call, in which case it needs Full Disk Access.
//
// macOS ties the Full Disk Access grant to the launcher file, so whatever is already at
// <stateDir>/whatsapp-mcp-backup is never replaced; launcherSrc is copied there only if nothing is.
// The copy goes through a temporary file, so an interrupted copy never leaves a broken launcher that
// later runs would keep. stateDir is created with mode 0700 if missing; an existing one is left as is.
//
// The job definition is rendered from launchd.BackupPlist, checked to be well-formed XML and written
// to ~/Library/LaunchAgents (a symlink there is refused, not replaced). The job is then reloaded with
// `launchctl bootout`, whose failure only means it was not loaded, and `launchctl bootstrap`, which is
// retried once. If loading still fails after this call copied the launcher, the launcher and job file
// are removed again, so the next run copies it afresh and still reports installed. If the launcher
// was already there, both are kept and the error says how to load the job.
func InstallBackupAgent(
	stateDir, launcherSrc, home string, launchctl func(args ...string) error,
) (launcher string, installed bool, err error) {
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return "", false, fmt.Errorf("create %s: %w", stateDir, err)
	}
	path := filepath.Join(stateDir, launcherFile)
	plistPath := filepath.Join(home, "Library", "LaunchAgents", BackupAgentLabel+".plist")
	if info, err := os.Lstat(plistPath); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return "", false, fmt.Errorf("%s is a symlink, so setup left it alone; remove it and run setup again to install the backup job",
			plistPath)
	}
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		if err := copyLauncher(launcherSrc, path); err != nil {
			return "", false, err
		}
		installed = true
	} else if err != nil {
		return "", false, fmt.Errorf("check for launcher: %w", err)
	}
	defer func() {
		if err != nil && installed {
			// A launcher that never ran has no grant to lose; removing it keeps the next run's signal.
			// launchd may have loaded the job even though bootstrap reported a failure, so unload it first.
			_ = launchctl("bootout", agentTarget(BackupAgentLabel))
			_ = os.Remove(path)
			_ = os.Remove(plistPath)
			installed = false
		}
	}()

	plist, err := renderBackupPlist(path, home, filepath.Join(stateDir, "backup.log"))
	if err != nil {
		return "", installed, err
	}
	if err := os.MkdirAll(filepath.Dir(plistPath), 0o755); err != nil {
		return "", installed, fmt.Errorf("create %s: %w", filepath.Dir(plistPath), err)
	}
	if err := replaceFile(plistPath, bytes.NewReader(plist), 0o644); err != nil {
		return "", installed, fmt.Errorf("write %s: %w", plistPath, err)
	}
	if err := load(launchctl, BackupAgentLabel, plistPath); err != nil {
		if installed {
			return "", installed, fmt.Errorf("%w; the launcher and job file were removed so nothing is half-installed, run setup again", err)
		}
		return "", installed, fmt.Errorf("%w; the job is installed and will start at your next login, or load it now with "+
			"`launchctl bootstrap %s %s`", err, guiDomain(), shellQuote(plistPath))
	}
	return path, installed, nil
}

// load reloads the job labelled label at plistPath, retrying bootstrap once after bootstrapRetryDelay.
func load(launchctl func(args ...string) error, label, plistPath string) error {
	_ = launchctl("bootout", agentTarget(label)) // fails when the job is not loaded, which is fine
	err := launchctl("bootstrap", guiDomain(), plistPath)
	if err != nil {
		time.Sleep(bootstrapRetryDelay)
		err = launchctl("bootstrap", guiDomain(), plistPath)
	}
	if err != nil {
		return fmt.Errorf("launchctl bootstrap %s failed twice: %w", plistPath, err)
	}
	return nil
}

// guiDomain is the launchd domain of the current user's login session.
func guiDomain() string { return fmt.Sprintf("gui/%d", os.Getuid()) }

// agentTarget is the service target of the job labelled label in guiDomain, as bootout takes it.
func agentTarget(label string) string { return guiDomain() + "/" + label }

// copyLauncher copies src to dst (mode 0700) through a temporary file in dst's directory.
func copyLauncher(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("open launcher %s: %w", src, err)
	}
	defer func() { _ = in.Close() }()
	if err := replaceFile(dst, in, 0o700); err != nil {
		return fmt.Errorf("install launcher %s: %w", dst, err)
	}
	return nil
}

// renderBackupPlist fills in the job template, escaping each value for XML, and checks the result parses.
func renderBackupPlist(launcher, home, logPath string) ([]byte, error) {
	return renderPlist(launchd.BackupPlist, "@LAUNCHER@", launcher, "@HOME@", home, "@LOG@", logPath)
}

// renderPlist replaces each placeholder in template with its value, given as pairs, escaping the
// value for XML, and checks the result parses.
func renderPlist(template string, pairs ...string) ([]byte, error) {
	esc := make([]string, len(pairs))
	for i, s := range pairs {
		if i%2 == 0 {
			esc[i] = s
			continue
		}
		var b strings.Builder
		_ = xml.EscapeText(&b, []byte(s)) // writing to a strings.Builder cannot fail
		esc[i] = b.String()
	}
	out := []byte(strings.NewReplacer(esc...).Replace(template))
	dec := xml.NewDecoder(bytes.NewReader(out))
	for {
		if _, err := dec.Token(); errors.Is(err, io.EOF) {
			return out, nil
		} else if err != nil {
			return nil, fmt.Errorf("rendered launchd job is not valid XML: %w", err)
		}
	}
}

// replaceFile writes r to path with the given mode through a temporary file in the same directory,
// so path is either untouched or complete.
func replaceFile(path string, r io.Reader, mode os.FileMode) (err error) {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err := io.Copy(tmp, r); err != nil {
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
