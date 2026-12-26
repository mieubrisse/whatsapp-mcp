package setup

import (
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

const serverLabel = "com.swade1987.whatsapp-mcp.server"

func installServer(f *backupFixture) (launcher string, copied bool, err error) {
	return InstallServerAgent(f.launchctl, f.src, f.state, f.home)
}

func serverPlistPath(f *backupFixture) string {
	return filepath.Join(f.home, "Library", "LaunchAgents", serverLabel+".plist")
}

func TestInstallServerAgentKeepsExistingLauncher(t *testing.T) {
	f := newBackupFixture(t)
	launcher := filepath.Join(f.state, "whatsapp-mcp-server")
	require.NoError(t, os.MkdirAll(f.state, 0o700))
	require.NoError(t, os.WriteFile(launcher, []byte("granted launcher"), 0o600))

	path, copied, err := installServer(f)
	require.NoError(t, err)
	require.False(t, copied)
	require.Equal(t, launcher, path)
	require.Equal(t, "granted launcher", readFile(t, launcher))
}

func TestInstallServerAgentCopiesLauncherWhenAbsent(t *testing.T) {
	f := newBackupFixture(t)

	path, copied, err := installServer(f)
	require.NoError(t, err)
	require.True(t, copied)
	require.Equal(t, filepath.Join(f.state, "whatsapp-mcp-server"), path)
	require.Equal(t, "new launcher", readFile(t, path))
	requireMode(t, path, 0o700)
	require.NoFileExists(t, filepath.Join(f.state, "whatsapp-mcp-backup"), "the server agent leaves the backup launcher alone")
}

// After `brew upgrade` the launcher is unchanged but whatsapp-mcp behind it is new, and the server
// launchd started before the upgrade is still running the old one. Rerunning setup must restart it.
func TestInstallServerAgentRestartsRunningJob(t *testing.T) {
	f := newBackupFixture(t)
	require.NoError(t, os.MkdirAll(f.state, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(f.state, "whatsapp-mcp-server"), []byte("granted launcher"), 0o600))

	_, _, err := installServer(f)
	require.NoError(t, err)
	domain := fmt.Sprintf("gui/%d", os.Getuid())
	require.Equal(t, [][]string{
		{bootout, domain + "/" + serverLabel},
		{"bootstrap", domain, serverPlistPath(f)},
		{"kickstart", "-k", domain + "/" + serverLabel},
	}, f.calls)
}

func TestInstallServerAgentKickstartFailureSaysHowToRestart(t *testing.T) {
	f := newBackupFixture(t)
	f.errs["kickstart"] = []error{errors.New("no such process")}

	path, copied, err := installServer(f)
	require.ErrorContains(t, err, fmt.Sprintf("launchctl kickstart -k gui/%d/%s", os.Getuid(), serverLabel))
	require.ErrorIs(t, err, ErrNotRestarted, "setup tells a restart failure from a failed install")
	require.True(t, copied, "the job is loaded, so the launcher is kept")
	require.FileExists(t, path)
	require.FileExists(t, serverPlistPath(f))
}

func TestInstallServerAgentRetriesBootstrapOnce(t *testing.T) {
	f := newBackupFixture(t)
	f.errs["bootstrap"] = []error{errors.New("Bootstrap failed: 5: Input/output error")}

	_, _, err := installServer(f)
	require.NoError(t, err)
	require.Len(t, f.calls, 4, "bootout, bootstrap twice, kickstart")
}

func TestInstallServerAgentRemovesNewLauncherWhenBootstrapFails(t *testing.T) {
	f := newBackupFixture(t)
	f.errs["bootstrap"] = []error{errors.New("one"), errors.New("two")}

	_, copied, err := installServer(f)
	require.Error(t, err)
	require.False(t, copied)
	require.NoFileExists(t, filepath.Join(f.state, "whatsapp-mcp-server"))
	require.NoFileExists(t, serverPlistPath(f))
	for _, c := range f.calls {
		require.NotEqual(t, "kickstart", c[0], "nothing to restart when loading failed")
	}
}

func TestInstallServerAgentRendersPlist(t *testing.T) {
	f := newBackupFixture(t)
	f.home = filepath.Join(t.TempDir(), "R&D <home>") // characters that must be escaped in XML
	f.state = filepath.Join(f.home, "state")

	_, _, err := installServer(f)
	require.NoError(t, err)
	data, err := os.ReadFile(serverPlistPath(f))
	require.NoError(t, err)
	require.NotContains(t, string(data), "@")

	var p plist
	require.NoError(t, xml.Unmarshal(data, &p), string(data))
	require.Equal(t, []string{filepath.Join(f.state, "whatsapp-mcp-server")}, p.Program, "the launcher takes no arguments")
	require.Contains(t, p.Strings, serverLabel)
	require.Contains(t, p.Strings, f.home)
	require.Contains(t, p.Strings, filepath.Join(f.state, "server.log"))
	require.Contains(t, p.Strings, "Aqua")
	require.Contains(t, p.Strings, "Interactive")
	require.Contains(t, p.Keys, "KeepAlive")
	require.Contains(t, p.Keys, "RunAtLoad")
	require.NotContains(t, p.Keys, "StartInterval")
	require.Contains(t, string(data), "<key>KeepAlive</key>\n\t<true/>")
	requireMode(t, serverPlistPath(f), 0o644)
}

func TestInstallServerAgentRefusesSymlinkedPlist(t *testing.T) {
	f := newBackupFixture(t)
	require.NoError(t, os.MkdirAll(filepath.Dir(serverPlistPath(f)), 0o755))
	target := filepath.Join(t.TempDir(), "managed.plist")
	require.NoError(t, os.WriteFile(target, []byte("managed elsewhere"), 0o600))
	require.NoError(t, os.Symlink(target, serverPlistPath(f)))

	_, _, err := installServer(f)
	require.ErrorContains(t, err, "symlink")
	require.ErrorContains(t, err, "server job")
	require.Equal(t, "managed elsewhere", readFile(t, target))
	require.Empty(t, f.calls)
}

func TestUninstallServerAgent(t *testing.T) {
	f := newBackupFixture(t)
	require.False(t, ServerAgentInstalled(f.home))
	_, _, err := installServer(f)
	require.NoError(t, err)
	require.True(t, ServerAgentInstalled(f.home))
	f.calls = nil

	require.NoError(t, UninstallServerAgent(f.launchctl, f.home))
	require.False(t, ServerAgentInstalled(f.home))
	require.Equal(t, [][]string{{bootout, fmt.Sprintf("gui/%d/%s", os.Getuid(), serverLabel)}}, f.calls)
	require.NoFileExists(t, serverPlistPath(f))
	require.FileExists(t, filepath.Join(f.state, "whatsapp-mcp-server"), "the launcher keeps its grants for a later install")
}

func TestUninstallServerAgentWhenNotInstalled(t *testing.T) {
	f := newBackupFixture(t)
	f.errs["bootout"] = []error{errors.New("not loaded")}

	require.NoError(t, UninstallServerAgent(f.launchctl, f.home))
}
