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

// bootstrapCmd is the launchctl command that loads a job.
const bootstrapCmd = "bootstrap"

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
		{bootstrapCmd, target, res.Plist},
	}, f.calls)
}

func TestInstallServeAgentPassesProxyOptions(t *testing.T) {
	f := newBackupFixture(t)
	a := newServeAgent(t, f)
	res, err := InstallServeAgent(a)
	require.NoError(t, err)
	plist, err := os.ReadFile(res.Plist)
	require.NoError(t, err)
	require.NotContains(t, string(plist), "--proxy-http")
	require.NotContains(t, string(plist), "--allow-host")
	require.NotContains(t, string(plist), "@")

	a.ProxyAddr = "127.0.0.1:47614"
	a.AllowHosts = []string{"mac.example.ts.net:47614", "b&c.example:1"}
	res, err = InstallServeAgent(a)
	require.NoError(t, err)
	plist, err = os.ReadFile(res.Plist)
	require.NoError(t, err)
	require.Contains(t, string(plist), "<string>0s</string>\n\t\t<string>--proxy-http</string>\n\t\t<string>127.0.0.1:47614</string>\n"+
		"\t\t<string>--allow-host</string>\n\t\t<string>mac.example.ts.net:47614</string>\n"+
		"\t\t<string>--allow-host</string>\n\t\t<string>b&amp;c.example:1</string>\n\t</array>")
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

// TestInstallServeAgentRefusesAnAddressSetupServesOn: setup's server job always uses the default
// address, so a second job there could only fail to start, over and over.
func TestInstallServeAgentRefusesAnAddressSetupServesOn(t *testing.T) {
	f := newBackupFixture(t)
	p := serverAgent.plistPath(f.home)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte("<plist/>"), 0o600))
	a := newServeAgent(t, f)
	_, err := InstallServeAgent(a)
	require.ErrorContains(t, err, ServerAgentLabel)
	require.Empty(t, f.calls, "nothing is loaded or unloaded")
	require.NoFileExists(t, ServePlistPath(f.home))

	a.Addr = "127.0.0.1:47700"
	_, err = InstallServeAgent(a)
	require.NoError(t, err, "another address is free")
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
	f.errs[bootstrapCmd] = []error{errors.New("boom"), errors.New("boom")}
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

// allowInPlace lets in-place installs run from the test's temporary directory.
func allowInPlace(t *testing.T) {
	t.Helper()
	orig := checkInPlace
	t.Cleanup(func() { checkInPlace = orig })
	checkInPlace = func(string) error { return nil }
}

func TestInstallServeAgentInPlaceRunsBinaryWhereItIs(t *testing.T) {
	allowInPlace(t)
	f := newBackupFixture(t)
	a := newServeAgent(t, f)
	a.InPlace = true
	res, err := InstallServeAgent(a)
	require.NoError(t, err)
	require.Equal(t, f.src, res.Bin)
	require.True(t, res.InPlace)
	require.False(t, res.BinCopied)
	require.Empty(t, res.RemovedCopy)
	require.NoFileExists(t, ServeBinPath(f.state), "nothing is copied")
	plist, err := os.ReadFile(res.Plist)
	require.NoError(t, err)
	require.Contains(t, string(plist), "<string>"+f.src+"</string>")
	require.NotContains(t, string(plist), ServeBinPath(f.state))
}

func TestInstallServeAgentInPlaceRemovesStaleCopy(t *testing.T) {
	allowInPlace(t)
	f := newBackupFixture(t)
	_, err := InstallServeAgent(newServeAgent(t, f)) // an earlier, copying install
	require.NoError(t, err)
	require.FileExists(t, ServeBinPath(f.state))

	a := newServeAgent(t, f)
	a.InPlace = true
	res, err := InstallServeAgent(a)
	require.NoError(t, err)
	require.Equal(t, ServeBinPath(f.state), res.RemovedCopy)
	require.NoFileExists(t, ServeBinPath(f.state))
	require.NoDirExists(t, filepath.Dir(ServeBinPath(f.state)), "the emptied bin directory goes too")
	require.FileExists(t, f.src, "the binary the job runs is kept")
}

func TestInstallServeAgentInPlaceKeepsCopyThatIsTheBinary(t *testing.T) {
	allowInPlace(t)
	f := newBackupFixture(t)
	_, err := InstallServeAgent(newServeAgent(t, f))
	require.NoError(t, err)
	a := newServeAgent(t, f)
	a.InPlace, a.BinSrc = true, ServeBinPath(f.state)
	res, err := InstallServeAgent(a)
	require.NoError(t, err)
	require.Empty(t, res.RemovedCopy)
	require.FileExists(t, ServeBinPath(f.state))
}

func TestInstallServeAgentInPlaceRefusesTempBinary(t *testing.T) {
	f := newBackupFixture(t) // its binary is in a temporary directory, and checkInPlace is the real one
	a := newServeAgent(t, f)
	a.InPlace = true
	_, err := InstallServeAgent(a)
	require.ErrorContains(t, err, "temporary directory")
	require.Empty(t, f.calls, "nothing is loaded")
	require.NoFileExists(t, ServePlistPath(f.home))
}

func TestCheckInPlacePath(t *testing.T) {
	const tmp = "/var/folders/xy/abc/T/"
	for _, ok := range []string{"/Users/someone/app/whatsapp-mcp/whatsapp-mcp", "/usr/local/bin/whatsapp-mcp", "/tmpfoo/whatsapp-mcp"} {
		require.NoError(t, CheckInPlacePath(ok, tmp), ok)
	}
	for _, bad := range []string{
		"whatsapp-mcp", "./whatsapp-mcp", "/Users/someone/app/../whatsapp-mcp", "/Users/someone//whatsapp-mcp",
		"/tmp/whatsapp-mcp", "/private/tmp/x/whatsapp-mcp", "/var/folders/xy/abc/T/go-build1/b001/exe/whatsapp-mcp",
		"/private/var/folders/zz/whatsapp-mcp", "/opt/homebrew/Cellar/whatsapp-mcp/1.1.0/bin/whatsapp-mcp",
	} {
		require.Error(t, CheckInPlacePath(bad, tmp), bad)
	}
}
