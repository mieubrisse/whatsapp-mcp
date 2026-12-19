package backup

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/swade1987/whatsapp-mcp/pkg/backup"
	"github.com/swade1987/whatsapp-mcp/pkg/common"
	"github.com/swade1987/whatsapp-mcp/pkg/store/storetest"
)

func TestBackupAgainstFixture(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	rep, err := Backup(context.Background(), &Config{ContainerDir: storetest.Build(t), StateDir: state})
	require.NoError(t, err)
	assert.Equal(t, storetest.MessageCount, rep.MessagesInSource)

	info, err := os.Stat(filepath.Join(state, "backup.sqlite"))
	require.NoError(t, err)
	assert.Equal(t, fs.FileMode(0o600), info.Mode().Perm())

	snapPath := filepath.Join(state, "backup-snapshot.sqlite")
	require.FileExists(t, snapPath, "a run that worked leaves a snapshot for off-site backup tools")
	snap, err := sql.Open("sqlite", "file:"+snapPath+"?mode=ro")
	require.NoError(t, err)
	defer func() { _ = snap.Close() }()
	var status string
	require.NoError(t, snap.QueryRowContext(context.Background(),
		`SELECT status FROM backup_runs ORDER BY run_id DESC LIMIT 1`).Scan(&status))
	assert.Equal(t, "ok", status, "the snapshot is taken after the run is recorded as finished")
}

func TestBackupSurvivesTranscriberFailure(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	// A directory where the transcript cache file belongs makes transcribe.New fail.
	require.NoError(t, os.MkdirAll(filepath.Join(state, "transcripts.sqlite"), 0o700))
	file := filepath.Join(t.TempDir(), "elsewhere", "backup.sqlite")

	rep, err := Backup(context.Background(), &Config{
		ContainerDir: storetest.Build(t), StateDir: state, BackupFile: file, MaxTranscriptions: 5,
	})
	require.NoError(t, err)
	assert.Equal(t, storetest.MessageCount, rep.MessagesInSource)
}

func TestBackupPermissionErrorIsLoud(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	container := storetest.Build(t)
	require.NoError(t, os.Chmod(container, 0o000))
	t.Cleanup(func() { _ = os.Chmod(container, 0o700) })
	state := filepath.Join(t.TempDir(), "state")

	_, err := Backup(context.Background(), &Config{ContainerDir: container, StateDir: state})
	require.Error(t, err)
	assert.True(t, errors.Is(err, fs.ErrPermission), err.Error())
	assert.Contains(t, err.Error(), "Full Disk Access")
	assert.Contains(t, err.Error(), LauncherPath(state))
	assert.NoFileExists(t, filepath.Join(state, "backup-snapshot.sqlite"), "a failed run writes no snapshot")

	b, err := backup.Open(filepath.Join(state, "backup.sqlite"))
	require.NoError(t, err)
	defer func() { _ = b.Close() }()
	var n int
	var msg string
	require.NoError(t, b.DB().QueryRowContext(context.Background(),
		`SELECT COUNT(*), COALESCE(MAX(error), '') FROM backup_runs WHERE status = 'failed'`).Scan(&n, &msg))
	assert.Equal(t, 1, n)
	assert.Contains(t, msg, "Full Disk Access")
}

func TestBackupPermissionErrorNamesGrantHolder(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	container := storetest.Build(t)
	require.NoError(t, os.Chmod(container, 0o000))
	t.Cleanup(func() { _ = os.Chmod(container, 0o700) })
	state := filepath.Join(t.TempDir(), "state")

	holder := "/somewhere/bin/whatsapp-mcp"
	_, err := Backup(context.Background(), &Config{ContainerDir: container, StateDir: state, GrantHolder: holder})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Grant it to "+holder+" in System Settings")
	assert.NotContains(t, err.Error(), LauncherPath(state))
}

func TestBackupCommandRegistered(t *testing.T) {
	for _, c := range common.GetCommands() {
		if c.Name != "backup" {
			continue
		}
		names := map[string]bool{}
		for _, f := range c.Flags {
			names[f.Names()[0]] = true
		}
		for _, want := range []string{"container-dir", "state-dir", "backup-file", "max-transcriptions"} {
			assert.True(t, names[want], want)
		}
		return
	}
	t.Fatal("backup command not registered")
}

// Only one backup may run at a time. While one holds the lock file beside the backup, a second
// must stop at once with a plain message, and must not touch the backup: in particular it must not
// mark the first run's row interrupted.
func TestSecondBackupStopsWhileOneIsRunning(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "whatsapp-mcp")
	out, err := exec.CommandContext(context.Background(), "go", "build", "-o", bin, "../../..").CombinedOutput()
	require.NoError(t, err, string(out))

	state := t.TempDir()
	file := filepath.Join(state, "backup.sqlite")
	b, err := backup.Open(file)
	require.NoError(t, err)
	_, err = b.DB().ExecContext(context.Background(),
		`INSERT INTO backup_runs (started_at, status, version) VALUES ('2026-01-01T00:00:00Z', 'running', 'live')`)
	require.NoError(t, err)
	require.NoError(t, b.Close())

	// Stand in for the running backup: hold the lock from this process.
	lock, err := os.OpenFile(file+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	require.NoError(t, err)
	t.Cleanup(func() { _ = lock.Close() })
	require.NoError(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))

	// A backup that waited for the lock instead of stopping would otherwise hang the test.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "backup",
		"--container-dir", storetest.Build(t), "--state-dir", state, "--max-transcriptions", "0")
	cmd.Env = append(os.Environ(), "HOME="+t.TempDir())
	var stderr strings.Builder
	cmd.Stderr = &stderr
	err = cmd.Run()
	var exit *exec.ExitError
	require.ErrorAs(t, err, &exit, stderr.String())
	assert.Equal(t, 1, exit.ExitCode())
	assert.Contains(t, stderr.String(), "another backup is running")
	assert.NotContains(t, stderr.String(), "stacktrace", "a busy lock is not a crash")

	b, err = backup.Open(file)
	require.NoError(t, err)
	defer func() { _ = b.Close() }()
	var runs int
	var status string
	require.NoError(t, b.DB().QueryRowContext(context.Background(),
		`SELECT count(*), max(status) FROM backup_runs`).Scan(&runs, &status))
	assert.Equal(t, 1, runs, "the second backup must not record a run")
	assert.Equal(t, "running", status, "the live run must not be marked interrupted")
}

// runTranscribing runs the backup binary over the test fixture, which has one voice note, with a
// stand-in model and a stub ffmpeg that records each run, and with no-backup-transcription in the
// state directory if optOut. It returns whether ffmpeg ran.
func runTranscribing(t *testing.T, bin string, optOut bool, args ...string) bool {
	t.Helper()
	state := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(state, "models"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(state, "models", "ggml-large-v3-turbo.bin"), nil, 0o600))
	if optOut {
		require.NoError(t, os.WriteFile(filepath.Join(state, "no-backup-transcription"), nil, 0o600))
	}
	stubs := t.TempDir()
	ran := filepath.Join(t.TempDir(), "ffmpeg-ran")
	//nolint:gosec // the stubs must be executable
	require.NoError(t, os.WriteFile(filepath.Join(stubs, "ffmpeg"), []byte("#!/bin/sh\ntouch \"$STUB_RAN\"\nexit 1\n"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(stubs, "whisper-cli"), []byte("#!/bin/sh\nexit 1\n"), 0o700)) //nolint:gosec // as above

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	args = append([]string{"backup", "--container-dir", storetest.Build(t), "--state-dir", state}, args...)
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = append(os.Environ(), "HOME="+t.TempDir(), "STUB_RAN="+ran,
		"PATH="+stubs+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	off := strings.Contains(string(out), `"msg":"backup: transcription off"`) &&
		strings.Contains(string(out), filepath.Join(state, "no-backup-transcription")+" exists")
	_, err = os.Stat(ran)
	ffmpegRan := err == nil
	require.Equal(t, !ffmpegRan, off, "the log says transcription is off exactly when it was:\n%s", out)
	return ffmpegRan
}

// The hourly job runs backup with no flags, so a file in the state directory is how you turn its
// transcription off: then ffmpeg and whisper-cli never run under the launcher's Full Disk Access.
func TestNoBackupTranscriptionFile(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "whatsapp-mcp")
	out, err := exec.CommandContext(context.Background(), "go", "build", "-o", bin, "../../..").CombinedOutput()
	require.NoError(t, err, string(out))

	assert.True(t, runTranscribing(t, bin, false), "without the file, the backup transcribes")
	assert.False(t, runTranscribing(t, bin, true), "with the file, the backup must not start ffmpeg")
	assert.True(t, runTranscribing(t, bin, true, "--max-transcriptions", "5"), "an explicit flag wins over the file")
}

// A run that fails after opening WhatsApp's data leaves no snapshot, so off-site tools never copy one
// taken mid-failure.
func TestFailedRunWritesNoSnapshot(t *testing.T) {
	container := storetest.Build(t)
	db, err := sql.Open("sqlite", filepath.Join(container, "ChatStorage.sqlite"))
	require.NoError(t, err)
	_, err = db.ExecContext(context.Background(), `DROP TABLE ZWAMESSAGE`)
	require.NoError(t, errors.Join(err, db.Close()))
	state := filepath.Join(t.TempDir(), "state")

	_, err = Backup(context.Background(), &Config{ContainerDir: container, StateDir: state})
	require.Error(t, err, "the run cannot read messages")
	require.FileExists(t, filepath.Join(state, "backup.sqlite"))
	assert.NoFileExists(t, filepath.Join(state, "backup-snapshot.sqlite"))
}

// Ctrl-C or SIGTERM while voice notes are transcribing stops the run after its copy is saved. The
// run still succeeds, but the snapshot is not written: it warns, keeps the previous snapshot and
// leaves no temporary file.
func TestStoppedSnapshotKeepsThePreviousOne(t *testing.T) {
	container := storetest.Build(t)
	state := filepath.Join(t.TempDir(), "state")
	_, err := Backup(context.Background(), &Config{ContainerDir: container, StateDir: state})
	require.NoError(t, err)
	snapPath := filepath.Join(state, "backup-snapshot.sqlite")
	before, err := os.ReadFile(snapPath)
	require.NoError(t, err)

	// A stand-in model and an ffmpeg that says it started, then hangs until it is killed.
	require.NoError(t, os.MkdirAll(filepath.Join(state, "models"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(state, "models", "ggml-large-v3-turbo.bin"), nil, 0o600))
	stubs := t.TempDir()
	started := filepath.Join(t.TempDir(), "started")
	//nolint:gosec // the stubs must be executable
	require.NoError(t, os.WriteFile(filepath.Join(stubs, "ffmpeg"), []byte("#!/bin/sh\ntouch \"$STUB_STARTED\"\nexec sleep 30\n"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(stubs, "whisper-cli"), []byte("#!/bin/sh\nexit 1\n"), 0o700)) //nolint:gosec // as above
	t.Setenv("PATH", stubs+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("STUB_STARTED", started)

	core, logs := observer.New(zap.WarnLevel)
	t.Cleanup(zap.ReplaceGlobals(zap.New(core)))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for {
			if _, err := os.Stat(started); err == nil {
				cancel()
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
	}()

	_, err = Backup(ctx, &Config{ContainerDir: container, StateDir: state, MaxTranscriptions: 5})
	require.NoError(t, err, "the copy was saved, so the run worked")
	require.FileExists(t, started, "the run was stopped while transcribing")
	require.Equal(t, 1, logs.FilterMessage("backup: snapshot failed").Len(), "a stopped snapshot is logged")
	after, err := os.ReadFile(snapPath)
	require.NoError(t, err)
	require.Equal(t, before, after, "the previous snapshot is kept")
	require.NoFileExists(t, filepath.Join(state, ".backup-snapshot.sqlite.tmp"))
}
