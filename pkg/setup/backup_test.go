package setup

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// backupFixture is a fake home and state dir plus a launcher binary to install.
type backupFixture struct {
	home, state, src string
	calls            [][]string
	errs             map[string][]error         // per launchctl subcommand, one per call; missing means success
	wrap             func(args ...string) error // if set, install calls this instead of launchctl
}

func newBackupFixture(t *testing.T) *backupFixture {
	t.Helper()
	dir := t.TempDir()
	f := &backupFixture{
		home: filepath.Join(dir, "home"), state: filepath.Join(dir, "home", "state"), src: filepath.Join(dir, "launcher-src"),
		errs: map[string][]error{},
	}
	require.NoError(t, os.WriteFile(f.src, []byte("new launcher"), 0o600))
	return f
}

func (f *backupFixture) launchctl(args ...string) error {
	f.calls = append(f.calls, args)
	queue := f.errs[args[0]]
	if len(queue) == 0 {
		return nil
	}
	f.errs[args[0]] = queue[1:]
	return queue[0]
}

const bootout = "bootout"

func init() { bootstrapRetryDelay = 0 }

func (f *backupFixture) install() (launcher string, installed bool, err error) {
	if f.wrap != nil {
		return InstallBackupAgent(f.state, f.src, f.home, f.wrap)
	}
	return InstallBackupAgent(f.state, f.src, f.home, f.launchctl)
}

func (f *backupFixture) plistPath() string {
	return filepath.Join(f.home, "Library", "LaunchAgents", "com.swade1987.whatsapp-mcp.backup.plist")
}

func TestInstallBackupAgentKeepsExistingLauncher(t *testing.T) {
	f := newBackupFixture(t)
	launcher := filepath.Join(f.state, "whatsapp-mcp-backup")
	require.NoError(t, os.MkdirAll(f.state, 0o700))
	require.NoError(t, os.WriteFile(launcher, []byte("granted launcher"), 0o600))

	path, installed, err := f.install()
	require.NoError(t, err)
	require.False(t, installed)
	require.Equal(t, launcher, path)
	got, err := os.ReadFile(launcher)
	require.NoError(t, err)
	require.Equal(t, "granted launcher", string(got))
}

func TestInstallBackupAgentCopiesLauncherWhenAbsent(t *testing.T) {
	f := newBackupFixture(t)

	path, installed, err := f.install()
	require.NoError(t, err)
	require.True(t, installed)
	require.Equal(t, filepath.Join(f.state, "whatsapp-mcp-backup"), path)
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "new launcher", string(got))
	requireMode(t, path, 0o700)
	requireMode(t, f.state, 0o700)
	entries, err := os.ReadDir(f.state)
	require.NoError(t, err)
	require.Len(t, entries, 1, "no temporary files are left beside the launcher")
}

func TestInstallBackupAgentLeavesExistingStateDirMode(t *testing.T) {
	f := newBackupFixture(t)
	require.NoError(t, os.MkdirAll(f.state, 0o750))
	require.NoError(t, os.Chmod(f.state, 0o750))

	_, _, err := f.install()
	require.NoError(t, err)
	requireMode(t, f.state, 0o750)
}

func TestInstallBackupAgentKeepsSymlinkAtLauncherPath(t *testing.T) {
	f := newBackupFixture(t)
	launcher := filepath.Join(f.state, "whatsapp-mcp-backup")
	require.NoError(t, os.MkdirAll(f.state, 0o700))
	require.NoError(t, os.Symlink(filepath.Join(f.state, "elsewhere"), launcher))

	_, installed, err := f.install()
	require.NoError(t, err)
	require.False(t, installed)
	info, err := os.Lstat(launcher)
	require.NoError(t, err)
	require.NotZero(t, info.Mode()&os.ModeSymlink, "whatever is at the launcher path is never replaced")
}

func TestInstallBackupAgentUnreadableSourceLeavesNothing(t *testing.T) {
	f := newBackupFixture(t)
	f.src = t.TempDir() // a directory: opening works, reading fails

	_, _, err := f.install()
	require.Error(t, err)
	require.NoFileExists(t, filepath.Join(f.state, "whatsapp-mcp-backup"))
	entries, err := os.ReadDir(f.state)
	require.NoError(t, err)
	require.Empty(t, entries, "no temporary files are left behind")
}

// failingReader returns some bytes and then an error, like a copy that breaks partway.
type failingReader struct{ done bool }

func (r *failingReader) Read(p []byte) (int, error) {
	if r.done {
		return 0, errors.New("read failed partway")
	}
	r.done = true
	return copy(p, "partial"), nil
}

func TestReplaceFileLeavesNothingWhenReadFails(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "launcher")

	require.ErrorContains(t, replaceFile(dst, &failingReader{}, 0o700), "read failed partway")
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, entries, "neither a partial file nor a temporary file is left")
}

func TestInstallBackupAgentMissingSourceInstallsNothing(t *testing.T) {
	f := newBackupFixture(t)
	f.src = filepath.Join(t.TempDir(), "absent")

	_, _, err := f.install()
	require.ErrorContains(t, err, f.src)
	require.NoFileExists(t, filepath.Join(f.state, "whatsapp-mcp-backup"))
	require.NoFileExists(t, f.plistPath())
	require.Empty(t, f.calls)
}

// plist mirrors the parts of the launchd job the tests check.
type plist struct {
	Keys    []string `xml:"dict>key"`
	Strings []string `xml:"dict>string"`
	Program []string `xml:"dict>array>string"`
}

func TestInstallBackupAgentRendersPlist(t *testing.T) {
	f := newBackupFixture(t)
	f.home = filepath.Join(t.TempDir(), "R&D <home>") // characters that must be escaped in XML
	f.state = filepath.Join(f.home, "state")

	_, _, err := f.install()
	require.NoError(t, err)
	data, err := os.ReadFile(f.plistPath())
	require.NoError(t, err)
	require.NotContains(t, string(data), "@")

	var p plist
	require.NoError(t, xml.Unmarshal(data, &p), string(data))
	require.Equal(t, []string{filepath.Join(f.state, "whatsapp-mcp-backup")}, p.Program)
	require.Contains(t, p.Strings, "com.swade1987.whatsapp-mcp.backup")
	require.Contains(t, p.Strings, f.home)
	require.Contains(t, p.Strings, filepath.Join(f.state, "backup.log"))
	requireMode(t, f.plistPath(), 0o644)
}

func TestInstallBackupAgentReloads(t *testing.T) {
	f := newBackupFixture(t)
	f.errs["bootout"] = []error{errors.New("not loaded")} // the first install has nothing to unload

	_, _, err := f.install()
	require.NoError(t, err)
	domain := fmt.Sprintf("gui/%d", os.Getuid())
	require.Equal(t, [][]string{
		{"bootout", domain + "/com.swade1987.whatsapp-mcp.backup"},
		{"bootstrap", domain, f.plistPath()},
	}, f.calls)
}

func TestInstallBackupAgentRetriesBootstrapOnce(t *testing.T) {
	f := newBackupFixture(t)
	f.errs["bootstrap"] = []error{errors.New("Bootstrap failed: 5: Input/output error")}

	_, installed, err := f.install()
	require.NoError(t, err)
	require.True(t, installed)
	require.Len(t, f.calls, 3, "bootout, a failed bootstrap, then a successful retry")
	require.Equal(t, "bootstrap", f.calls[2][0])
}

// TestInstallBackupAgentKeepsAccessSignalAfterFailedBootstrap runs setup twice: the first run copies
// the launcher but cannot load the job, the second succeeds. The second must still report the
// launcher as newly installed, or setup would never tell the user to grant it Full Disk Access.
func TestInstallBackupAgentKeepsAccessSignalAfterFailedBootstrap(t *testing.T) {
	f := newBackupFixture(t)
	fail := errors.New("Bootstrap failed: 5: Input/output error")
	f.errs["bootstrap"] = []error{fail, fail}
	var launcherAtBootout []bool // whether the launcher still existed at each bootout
	launchctl := f.launchctl
	f.wrap = func(args ...string) error {
		if args[0] == bootout {
			_, err := os.Stat(filepath.Join(f.state, "whatsapp-mcp-backup"))
			launcherAtBootout = append(launcherAtBootout, err == nil)
		}
		return launchctl(args...)
	}

	_, installed, err := f.install()
	require.ErrorContains(t, err, "Input/output error")
	require.ErrorContains(t, err, "run setup again")
	require.Equal(t, []bool{true, true}, launcherAtBootout, "the rollback unloads the job before deleting its files")
	f.wrap = nil
	require.False(t, installed)
	require.NoFileExists(t, filepath.Join(f.state, "whatsapp-mcp-backup"), "a launcher that never ran is removed")
	require.NoFileExists(t, f.plistPath())
	domain := fmt.Sprintf("gui/%d", os.Getuid())
	require.Equal(t, []string{"bootout", domain + "/com.swade1987.whatsapp-mcp.backup"}, f.calls[len(f.calls)-1],
		"a job launchd half-loaded is unloaded before its files are removed")

	_, installed, err = f.install()
	require.NoError(t, err)
	require.True(t, installed)
}

func TestInstallBackupAgentBootstrapFailureWithExistingLauncher(t *testing.T) {
	f := newBackupFixture(t)
	launcher := filepath.Join(f.state, "whatsapp-mcp-backup")
	require.NoError(t, os.MkdirAll(f.state, 0o700))
	require.NoError(t, os.WriteFile(launcher, []byte("granted launcher"), 0o600))
	fail := errors.New("Bootstrap failed: 5: Input/output error")
	f.errs["bootstrap"] = []error{fail, fail}

	_, _, err := f.install()
	require.ErrorContains(t, err, "Input/output error")
	require.ErrorContains(t, err, "next login")
	require.ErrorContains(t, err, fmt.Sprintf("launchctl bootstrap gui/%d '%s'", os.Getuid(), f.plistPath()))
	require.Equal(t, "granted launcher", readFile(t, launcher))
	require.FileExists(t, f.plistPath())
}

func TestInstallBackupAgentRefusesSymlinkedPlist(t *testing.T) {
	f := newBackupFixture(t)
	agents := filepath.Dir(f.plistPath())
	require.NoError(t, os.MkdirAll(agents, 0o755))
	target := filepath.Join(t.TempDir(), "managed.plist")
	require.NoError(t, os.WriteFile(target, []byte("managed elsewhere"), 0o600))
	require.NoError(t, os.Symlink(target, f.plistPath()))

	_, _, err := f.install()
	require.ErrorContains(t, err, f.plistPath())
	require.ErrorContains(t, err, "symlink")
	info, err := os.Lstat(f.plistPath())
	require.NoError(t, err)
	require.NotZero(t, info.Mode()&os.ModeSymlink)
	require.Equal(t, "managed elsewhere", readFile(t, target))
	require.Empty(t, f.calls)
}

// probeReader checks, while its bytes are being copied, that the destination does not exist yet:
// if the process died at that moment, no partial launcher would be left for later runs to keep.
type probeReader struct {
	t    *testing.T
	dst  string
	done bool
}

func (r *probeReader) Read(p []byte) (int, error) {
	if r.done {
		return 0, io.EOF
	}
	require.NoFileExists(r.t, r.dst, "the destination must not appear until the copy is complete")
	r.done = true
	return copy(p, "launcher"), nil
}

func TestReplaceFileCreatesDestinationOnlyWhenComplete(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "launcher")

	require.NoError(t, replaceFile(dst, &probeReader{t: t, dst: dst}, 0o700))
	require.Equal(t, "launcher", readFile(t, dst))
}

func TestShellQuoteEscapesApostrophes(t *testing.T) {
	require.Equal(t, `'/Users/o'\''brien/x y'`, ShellQuote("/Users/o'brien/x y"))
}
