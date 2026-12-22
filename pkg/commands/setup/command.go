package setup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/urfave/cli/v2"

	"github.com/swade1987/whatsapp-mcp/pkg/common"
	"github.com/swade1987/whatsapp-mcp/pkg/draft/ax"
	pkgsetup "github.com/swade1987/whatsapp-mcp/pkg/setup"
	"github.com/swade1987/whatsapp-mcp/pkg/store"
	"github.com/swade1987/whatsapp-mcp/pkg/transcribe"
)

// launchctlPath is the launchctl setup runs. Tests that run the whole command replace it, so they
// never load or unload a job in the real login session.
var launchctlPath = "/bin/launchctl"

// Execute is the CLI action. The first Ctrl-C cancels the context, which stops a download and removes
// its partial file, or stops setup once the command in progress finishes. Errors are printed plainly rather than
// as a log line.
func Execute(c *cli.Context) error {
	ctx, stop := common.SignalContext(c.Context) // canceled by the first Ctrl-C; later ones are ignored
	defer stop()
	defer announceStop(ctx, c.App.ErrWriter)()
	home, err := os.UserHomeDir()
	if err != nil {
		return cli.Exit("whatsapp-mcp setup: "+err.Error(), 1)
	}
	bin, err := binPath(os.Args[0], exec.LookPath)
	if err != nil {
		return cli.Exit("whatsapp-mcp setup: "+err.Error(), 1)
	}
	transcription, err := transcriptionChoice(c.Bool("backup-transcription"), c.Bool("no-backup-transcription"))
	if err != nil {
		return cli.Exit("whatsapp-mcp setup: "+err.Error(), 1)
	}
	photos, photosDir, err := photosChoice(c.Bool("backup-photos"), c.Bool("no-backup-photos"), c.String("photos-dir"), home,
		[]string{store.DefaultContainerDir(), transcribe.DefaultConfig().StateDir})
	if err != nil {
		return cli.Exit("whatsapp-mcp setup: "+err.Error(), 1)
	}
	env := &Env{
		Out:             c.App.Writer,
		Home:            home,
		Bin:             bin,
		ClaudeConfigDir: os.Getenv("CLAUDE_CONFIG_DIR"),
		Launcher:        launcherSource(bin),
		Euid:            os.Geteuid(),
		AppDirs:         []string{"/Applications", filepath.Join(home, "Applications")},
		LookPath:        exec.LookPath,
		Run:             execRunner(),
		Launchctl:       commandFunc(launchctlPath),
		ModelURL:        pkgsetup.ModelURL,
		GetModel:        pkgsetup.GetModel,
		CanReadWhatsApp: hasFullDiskAccess(store.DefaultContainerDir()),
		Trusted:         ax.Trusted,
	}
	return exitError(Run(ctx, env, &Options{
		Clients:             c.StringSlice("client"),
		SkipModel:           c.Bool("skip-model"),
		SkipClients:         c.Bool("skip-clients"),
		SkipBackup:          c.Bool("skip-backup"),
		Stdio:               c.Bool("stdio"),
		BackupTranscription: transcription,
		BackupPhotos:        photos,
		PhotosDir:           photosDir,
		StateDir:            transcribe.DefaultConfig().StateDir,
	}))
}

// transcriptionChoice turns the --backup-transcription and --no-backup-transcription flags into
// what setup does to backup transcription.
func transcriptionChoice(on, off bool) (Transcription, error) {
	switch {
	case on && off:
		return 0, errors.New("give --backup-transcription or --no-backup-transcription, not both")
	case off:
		return TranscriptionOff, nil
	case on:
		return TranscriptionOn, nil
	}
	return TranscriptionUnchanged, nil
}

// photosChoice turns the --backup-photos, --no-backup-photos and --photos-dir flags into what setup
// does to photo copying, and the absolute folder to copy into when it turns it on. A leading ~ is
// the home directory, and a relative path is resolved from the current directory; the default folder is
// Pictures/WhatsApp in the home directory. A folder that is, or is inside, one of the protected directories
// (WhatsApp's data and the state directory) is refused, because the backup must never write there. The check
// follows symlinks and ignores letter case, as APFS does by default, so neither can hide such a folder.
func photosChoice(on, off bool, dir, home string, protected []string) (Photos, string, error) {
	switch {
	case on && off:
		return 0, "", errors.New("give --backup-photos or --no-backup-photos, not both")
	case dir != "" && !on:
		return 0, "", errors.New("--photos-dir only works with --backup-photos")
	case off:
		return PhotosOff, "", nil
	case !on:
		return PhotosUnchanged, "", nil
	}
	switch {
	case dir == "":
		dir = filepath.Join(home, "Pictures", "WhatsApp")
	case dir == "~":
		dir = home
	case strings.HasPrefix(dir, "~/"):
		dir = filepath.Join(home, dir[2:])
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return 0, "", err
	}
	abs = filepath.Clean(abs)
	for _, p := range protected {
		if within(abs, p) {
			return 0, "", fmt.Errorf("--photos-dir %s is, or is inside, %s, "+
				"which photos must not be copied into; choose another folder", abs, filepath.Clean(p))
		}
	}
	return PhotosOn, abs, nil
}

// within reports whether path is dir or inside it, comparing whole path elements so /a/bc is not in /a/b. It
// compares where both lead once symlinks are followed, ignoring letter case, so it errs towards yes.
func within(path, dir string) bool {
	path, dir = strings.ToLower(resolve(path)), strings.ToLower(resolve(dir))
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// resolve returns the absolute path p leads to: symlinks are followed in the nearest part of it that exists,
// and the rest, which does not exist yet, is kept as it is.
func resolve(p string) string {
	p = filepath.Clean(p)
	rest := ""
	for {
		if resolved, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Join(resolved, rest)
		}
		parent := filepath.Dir(p)
		if parent == p {
			return filepath.Join(p, rest)
		}
		rest = filepath.Join(filepath.Base(p), rest)
		p = parent
	}
}

// exitError turns Run's error into the command's exit: status 130 and no further message after
// Ctrl-C, since setup has already printed "Stopped.", and status 1 with the error otherwise.
func exitError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled):
		return cli.Exit("", 130)
	default:
		return cli.Exit("whatsapp-mcp setup: "+err.Error(), 1)
	}
}

func init() {
	common.RegisterCommand(&cli.Command{
		Name:  "setup",
		Usage: "download the transcription model, install the local server, register it with your MCP clients and install the hourly backup",
		Description: "Sets up whatsapp-mcp for your user account, then lists the macOS permissions left to grant. " +
			"By default it installs a local server that runs in the background, and macOS permissions go to its launcher alone; " +
			"with --stdio each client runs whatsapp-mcp itself and needs the permissions. " +
			"Run it as yourself, not with sudo. Running it again changes nothing that is already set up, " +
			"except that it restarts the local server.",
		Before: common.Before,
		Flags: append(common.Flags(),
			&cli.StringSliceFlag{Name: "client", Usage: "set up only this client (claude-code, claude-desktop or cursor); " +
				"repeat for more. By default every client found on this Mac is set up"},
			&cli.BoolFlag{Name: "skip-model", Usage: "do not download the Whisper model (about 1.6 GB) used to transcribe voice notes"},
			&cli.BoolFlag{Name: "skip-clients", Usage: "do not register with any MCP client; the local server is restarted " +
				"if it is installed, and otherwise not installed"},
			&cli.BoolFlag{Name: "skip-backup", Usage: "do not install the hourly backup job"},
			&cli.BoolFlag{Name: "stdio", Usage: "have each client run whatsapp-mcp itself, as before the local server, " +
				"instead of connecting to the local server; stops the local server if it is running, unless --skip-clients is given"},
			&cli.BoolFlag{Name: "no-backup-transcription", Usage: "backups, including the hourly job, do not transcribe voice notes; " +
				"the MCP server still does"},
			&cli.BoolFlag{Name: "backup-transcription", Usage: "let backups transcribe voice notes again after --no-backup-transcription"},
			&cli.BoolFlag{Name: "backup-photos", Usage: "backups, including the hourly job, copy each downloaded photo into a folder per chat " +
				"(see --photos-dir)"},
			&cli.BoolFlag{Name: "no-backup-photos", Usage: "stop copying photos in backups; photos already copied are kept"},
			&cli.StringFlag{Name: "photos-dir", Usage: "where --backup-photos copies photos (default ~/Pictures/WhatsApp)"},
		),
		Action: Execute,
	})
}
