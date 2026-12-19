package setup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func newServeAgent(t *testing.T, f *backupFixture) *ServeAgent {
	t.Helper()
	return &ServeAgent{StateDir: f.state, Home: f.home, BinSrc: f.src, Addr: "127.0.0.1:47613", Launchctl: f.launchctl}
}

func TestInstallServeAgentCopiesBinaryAndLoadsJob(t *testing.T) {
	f := newBackupFixture(t)
	a := newServeAgent(t, f)
	a.BackupEvery = time.Hour
	res, err := InstallServeAgent(a)
	require.NoError(t, err)
	require.True(t, res.BinCopied)
	require.Equal(t, filepath.Join(f.state, "bin", "whatsapp-mcp"), res.Bin)
	got, err := os.ReadFile(res.Bin)
	require.NoError(t, err)
	require.Equal(t, "new launcher", string(got))
	info, err := os.Stat(res.Bin)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o700), info.Mode().Perm())

	plist, err := os.ReadFile(res.Plist)
	require.NoError(t, err)
	for _, want := range []string{
		"<string>" + ServeAgentLabel + "</string>",
		"<string>" + res.Bin + "</string>",
		"<string>--http</string>", "<string>127.0.0.1:47613</string>",
		"<string>--backup-every</string>", "<string>1h0m0s</string>",
		"<key>LimitLoadToSessionType</key>\n\t<string>Aqua</string>",
		"<key>RunAtLoad</key>\n\t<true/>", "<key>KeepAlive</key>\n\t<true/>",
		filepath.Join(f.state, "serve.log"),
	} {
		require.Contains(t, string(plist), want)
	}
	target := fmt.Sprintf("gui/%d", os.Getuid())
	require.Equal(t, [][]string{
		{bootout, target + "/" + legacyServeAgentLabel},
		{bootout, target + "/" + ServeAgentLabel},
		{"bootstrap", target, res.Plist},
	}, f.calls)
}

func TestInstallServeAgentRemovesLegacyLabel(t *testing.T) {
	f := newBackupFixture(t)
	legacy := filepath.Join(f.home, "Library", "LaunchAgents", legacyServeAgentLabel+".plist")
	require.NoError(t, os.MkdirAll(filepath.Dir(legacy), 0o755))
	require.NoError(t, os.WriteFile(legacy, []byte("<plist/>"), 0o600))
	_, err := InstallServeAgent(newServeAgent(t, f))
	require.NoError(t, err)
	_, err = os.Stat(legacy)
	require.True(t, os.IsNotExist(err), "the old job file is removed")
	require.Contains(t, f.calls, []string{bootout, fmt.Sprintf("gui/%d/%s", os.Getuid(), legacyServeAgentLabel)})
}

func TestInstallServeAgentKeepsIdenticalBinary(t *testing.T) {
	f := newBackupFixture(t)
	a := newServeAgent(t, f)
	_, err := InstallServeAgent(a)
	require.NoError(t, err)
	res, err := InstallServeAgent(a)
	require.NoError(t, err)
	require.False(t, res.BinCopied, "the same build keeps its grants, so it is not reported as new")

	require.NoError(t, os.WriteFile(f.src, []byte("newer build"), 0o600))
	res, err = InstallServeAgent(a)
	require.NoError(t, err)
	require.True(t, res.BinCopied)
}

func TestInstallServeAgentEscapesPaths(t *testing.T) {
	f := newBackupFixture(t)
	f.state = filepath.Join(f.home, "a & <b>")
	res, err := InstallServeAgent(newServeAgent(t, f))
	require.NoError(t, err)
	plist, err := os.ReadFile(res.Plist)
	require.NoError(t, err)
	require.Contains(t, string(plist), "a &amp; &lt;b&gt;")
}

func TestInstallServeAgentRefusesSymlinkedJob(t *testing.T) {
	f := newBackupFixture(t)
	p := ServePlistPath(f.home)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.Symlink(filepath.Join(f.home, "elsewhere"), p))
	_, err := InstallServeAgent(newServeAgent(t, f))
	require.ErrorContains(t, err, "symlink")
	require.Empty(t, f.calls)
}

func TestInstallServeAgentReportsLoadFailure(t *testing.T) {
	f := newBackupFixture(t)
	f.errs["bootstrap"] = []error{errors.New("boom"), errors.New("boom")}
	_, err := InstallServeAgent(newServeAgent(t, f))
	require.ErrorContains(t, err, "failed twice")
}

func TestUninstallServeAgent(t *testing.T) {
	f := newBackupFixture(t)
	res, err := InstallServeAgent(newServeAgent(t, f))
	require.NoError(t, err)
	f.calls = nil
	require.NoError(t, UninstallServeAgent(f.home, f.launchctl))
	_, err = os.Stat(res.Plist)
	require.True(t, os.IsNotExist(err))
	_, err = os.Stat(res.Bin)
	require.NoError(t, err, "the binary holding the grants is kept")
	require.Len(t, f.calls, 2)
	require.True(t, strings.HasSuffix(f.calls[0][1], ServeAgentLabel))
	require.True(t, strings.HasSuffix(f.calls[1][1], legacyServeAgentLabel))
	require.NoError(t, UninstallServeAgent(f.home, f.launchctl), "uninstalling twice is fine")
}
