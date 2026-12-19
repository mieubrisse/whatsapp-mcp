// Package backup implements `whatsapp-mcp backup`, which copies WhatsApp's messages into a private backup database.
package backup

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"

	"github.com/urfave/cli/v2"
	"go.uber.org/zap"

	pkgbackup "github.com/swade1987/whatsapp-mcp/pkg/backup"
	"github.com/swade1987/whatsapp-mcp/pkg/common"
	"github.com/swade1987/whatsapp-mcp/pkg/store"
	"github.com/swade1987/whatsapp-mcp/pkg/transcribe"
)

// Config says what to back up and where to put it.
type Config struct {
	ContainerDir, StateDir, BackupFile string // BackupFile "" means <StateDir>/backup.sqlite
	MaxTranscriptions                  int    // 0 disables transcription
	PhotosDir                          string // "" copies no photos
	Version                            string
	// GrantHolder is the program that needs Full Disk Access for this backup, named when it is
	// missing; "" means the hourly job's launcher in StateDir.
	GrantHolder string
}

// LauncherPath is where `make backup-agent` installs the launcher; named in the permission error.
func LauncherPath(stateDir string) string { return filepath.Join(stateDir, "whatsapp-mcp-backup") }

// Backup runs one backup. A failure to read WhatsApp's data is recorded in the backup as a failed run.
// If another backup of the same file is running, it returns an error wrapping pkgbackup.ErrRunning
// and changes nothing.
func Backup(ctx context.Context, cfg *Config) (pkgbackup.Report, error) {
	file := cfg.BackupFile
	if file == "" {
		file = filepath.Join(cfg.StateDir, "backup.sqlite")
	}
	unlock, err := pkgbackup.Lock(file)
	if err != nil {
		return pkgbackup.Report{}, err
	}
	defer unlock()
	b, err := pkgbackup.Open(file)
	if err != nil {
		return pkgbackup.Report{}, err
	}
	defer closeLogged(b.Close, "backup")

	st, err := store.Open(cfg.ContainerDir)
	if err != nil {
		err = openFailure(err, cfg)
		if rerr := b.RecordFailure(cfg.Version, err); rerr != nil {
			return pkgbackup.Report{}, errors.Join(err, rerr)
		}
		return pkgbackup.Report{}, err
	}
	defer closeLogged(st.Close, "store")

	tr, closeTr, err := newTranscriber(cfg)
	if err != nil {
		// A transcriber fault must not stop messages being backed up.
		zap.L().Warn("transcription disabled for this run", zap.Error(err))
		tr, closeTr = nil, func() error { return nil }
	}
	defer closeLogged(closeTr, "transcriber")
	b.CopyPhotosTo(cfg.PhotosDir)
	rep, err := b.Run(ctx, st, tr, cfg.Version)
	if err != nil {
		return rep, err
	}
	// The run is recorded, and the backup lock is still held. A failed snapshot, including one
	// stopped by Ctrl-C or SIGTERM, leaves the previous one in place and does not fail the run,
	// whose copy is saved.
	if err := b.Snapshot(ctx); err != nil {
		zap.L().Warn("backup: snapshot failed", zap.String("snapshot", pkgbackup.SnapshotPath(file)), zap.Error(err))
	}
	return rep, nil
}

func openFailure(err error, cfg *Config) error {
	if errors.Is(err, fs.ErrPermission) {
		holder := LauncherPath(cfg.StateDir) + " (the hourly job)"
		if cfg.GrantHolder != "" {
			holder = cfg.GrantHolder
		}
		return fmt.Errorf("cannot read WhatsApp's data: macOS Full Disk Access is missing. Grant it to %s "+
			"in System Settings > Privacy & Security > Full Disk Access, or run the backup from an app that has it: %w",
			holder, err)
	}
	return fmt.Errorf("open WhatsApp's data: %w", err)
}

// newTranscriber returns a nil interface (not a typed nil) when transcription is off.
func newTranscriber(cfg *Config) (pkgbackup.Transcriber, func() error, error) {
	if cfg.MaxTranscriptions <= 0 {
		return nil, func() error { return nil }, nil
	}
	tcfg := transcribe.DefaultConfig()
	tcfg.StateDir = cfg.StateDir
	tcfg.Model = filepath.Join(cfg.StateDir, "models", "ggml-large-v3-turbo.bin")
	tcfg.MaxPerCall = cfg.MaxTranscriptions
	tr, err := transcribe.New(tcfg)
	if err != nil {
		return nil, nil, fmt.Errorf("start transcriber: %w", err)
	}
	return tr, tr.Close, nil
}

func closeLogged(closeFn func() error, what string) {
	if err := closeFn(); err != nil {
		zap.L().Warn("close failed", zap.String("what", what), zap.Error(err))
	}
}

// maxTranscriptions is the --max-transcriptions flag if it was given, else 0 if
// pkgbackup.NoTranscriptionFile exists in stateDir, else the flag's default.
func maxTranscriptions(c *cli.Context, stateDir string) int {
	if !c.IsSet("max-transcriptions") {
		if pkgbackup.TranscriptionOff(stateDir) {
			zap.L().Info("backup: transcription off", zap.String("because", pkgbackup.NoTranscriptionPath(stateDir)+" exists"))
			return 0
		}
	}
	return c.Int("max-transcriptions")
}

// Execute is the CLI action. The first Ctrl-C or SIGTERM cancels the run; a second one ends the
// process at once, in case stopping hangs.
func Execute(c *cli.Context) error {
	ctx, stop := common.SignalContextExitOnSecond(c.Context)
	defer stop()
	stateDir := c.String("state-dir")
	photosDir, err := pkgbackup.PhotosDir(stateDir)
	if err != nil {
		// A bad setting must not stop messages being backed up.
		zap.L().Warn("backup: photos setting unreadable, copying no photos this run", zap.Error(err))
		photosDir = ""
	}
	rep, err := Backup(ctx, &Config{
		ContainerDir:      c.String("container-dir"),
		StateDir:          stateDir,
		BackupFile:        c.String("backup-file"),
		MaxTranscriptions: maxTranscriptions(c, stateDir),
		PhotosDir:         photosDir,
		Version:           common.AppVersion.Summary,
	})
	if errors.Is(err, pkgbackup.ErrRunning) {
		// Not a failure of this backup, so a plain message rather than a fatal log line.
		return cli.Exit("whatsapp-mcp backup: "+err.Error(), 1)
	}
	if err != nil {
		return err
	}
	zap.L().Info("backup complete",
		zap.Int64("run_id", rep.RunID),
		zap.Int("chats_in_source", rep.ChatsInSource),
		zap.Int("messages_in_source", rep.MessagesInSource),
		zap.Int("messages_added", rep.MessagesAdded),
		zap.Int("messages_updated", rep.MessagesUpdated),
		zap.Int("messages_gone", rep.MessagesGone),
		zap.Int("transcripts_added", rep.TranscriptsAdded),
		zap.Int("photos_copied", rep.PhotosCopied),
	)
	return nil
}

func init() {
	common.RegisterCommand(&cli.Command{
		Name:        "backup",
		Usage:       "copy WhatsApp's messages into a private backup database",
		Description: "Idempotent and additive: nothing is ever deleted from the backup. Intended to run hourly.",
		Before:      common.Before,
		Flags: append(common.Flags(),
			&cli.StringFlag{Name: "container-dir", Usage: "WhatsApp's group container directory", Value: store.DefaultContainerDir()},
			&cli.StringFlag{Name: "state-dir", Usage: "where the backup, transcripts and models live",
				Value: transcribe.DefaultConfig().StateDir},
			&cli.StringFlag{Name: "backup-file", Usage: "backup database path (default <state-dir>/backup.sqlite)"},
			&cli.IntFlag{Name: "max-transcriptions", Usage: "most voice notes to transcribe per run; 0 disables. " +
				"Without this flag, a file named " + pkgbackup.NoTranscriptionFile + " in the state dir also disables", Value: 20},
		),
		Action: Execute,
	})
}
