package serve

import (
	"context"
	"time"

	"go.uber.org/zap"

	pkgbackup "github.com/swade1987/whatsapp-mcp/pkg/backup"
	backupcmd "github.com/swade1987/whatsapp-mcp/pkg/commands/backup"
)

// backupLoop runs a backup now and then every interval until ctx ends, so one long-lived process,
// holding Full Disk Access, both serves and backs up. Each run reads the photos setting afresh, as
// the backup command does. A failed run is logged and the loop goes on; the backup records failures
// in its own backup_runs table.
func backupLoop(ctx context.Context, every time.Duration, cfg *backupcmd.Config) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		runBackup(ctx, cfg)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func runBackup(ctx context.Context, base *backupcmd.Config) {
	cfg := *base
	dir, err := pkgbackup.PhotosDir(cfg.StateDir)
	if err != nil {
		zap.L().Warn("backup: photos setting unreadable, copying no photos this run", zap.Error(err))
		dir = ""
	}
	cfg.PhotosDir = dir
	rep, err := backupcmd.Backup(ctx, &cfg)
	if err != nil {
		zap.L().Warn("backup failed", zap.Error(err))
		return
	}
	zap.L().Info("backup complete",
		zap.Int64("run_id", rep.RunID),
		zap.Int("messages_added", rep.MessagesAdded),
		zap.Int("messages_updated", rep.MessagesUpdated),
		zap.Int("messages_gone", rep.MessagesGone),
		zap.Int("transcripts_added", rep.TranscriptsAdded),
		zap.Int("photos_copied", rep.PhotosCopied),
	)
}
