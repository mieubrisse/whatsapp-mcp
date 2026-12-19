// Package setup implements `whatsapp-mcp setup`, which takes a new install to a working one: it
// downloads the transcription model, registers the server with your MCP clients, installs the hourly
// backup job, and ends by listing the macOS permissions still to grant.
package setup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	pkgbackup "github.com/swade1987/whatsapp-mcp/pkg/backup"
	pkgsetup "github.com/swade1987/whatsapp-mcp/pkg/setup"
)

// Env is everything setup touches on the machine, so tests can stand in for it.
type Env struct {
	Out      io.Writer
	Home     string
	Bin      string // the path MCP clients run: the one the user runs, never a resolved Homebrew Cellar path
	Launcher string // the backup launcher to copy into the state directory; "" if none was found
	Euid     int
	AppDirs  []string // where to look for Claude.app and Cursor.app
	LookPath func(string) (string, error)
	Run      pkgsetup.Runner
	// Launchctl runs launchctl with args.
	Launchctl func(args ...string) error
	ModelURL  string
	GetModel  pkgsetup.Getter
	// CanReadWhatsApp and Trusted report whether this process has Full Disk Access and Accessibility.
	// Claude Code runs the server from the terminal, so they stand for the terminal app's grants.
	CanReadWhatsApp, Trusted func() bool
}

// Options are the command's flags.
type Options struct {
	Clients                            []string // empty means every client found on this Mac
	SkipModel, SkipClients, SkipBackup bool
	// BackupTranscription turns voice note transcription off or on for backups run without
	// --max-transcriptions, which includes the hourly job, or leaves it as it is.
	BackupTranscription Transcription
	// BackupPhotos turns photo copying on or off for every backup run, which includes the hourly job,
	// or leaves it as it is. PhotosDir is the folder to copy into when it is PhotosOn, and must be absolute.
	BackupPhotos Photos
	PhotosDir    string
	// StateDir is where the model, launcher and backup.log go. The command always passes the default,
	// which is where serve and the backup job look; tests pass a temporary directory.
	StateDir string
}

// Transcription is what setup does to the file that turns transcription off for backups.
type Transcription int

const (
	// TranscriptionUnchanged leaves the file as it is and says how to change it.
	TranscriptionUnchanged Transcription = iota
	// TranscriptionOff creates the file (--no-backup-transcription).
	TranscriptionOff
	// TranscriptionOn removes the file (--backup-transcription).
	TranscriptionOn
)

// Photos is what setup does to the file that turns photo copying on for backups.
type Photos int

const (
	// PhotosUnchanged leaves the file as it is and says how to change it.
	PhotosUnchanged Photos = iota
	// PhotosOn writes the file (--backup-photos).
	PhotosOn
	// PhotosOff removes the file (--no-backup-photos).
	PhotosOff
)

// Client names, as --client takes them.
const (
	ClaudeCode    = "claude-code"
	ClaudeDesktop = "claude-desktop"
	Cursor        = "cursor"
)

var allClients = []string{ClaudeCode, ClaudeDesktop, Cursor}

// clientInfo describes an MCP client: its display name, the app macOS grants permissions to, and how
// to restart it so it picks up a new server.
type clientInfo struct {
	name, app, restart string
}

var clients = map[string]clientInfo{
	ClaudeCode: {"Claude Code", "your terminal app",
		"Start a new Claude Code session: sessions already running do not see the change."},
	ClaudeDesktop: {"Claude Desktop", "Claude",
		"Quit Claude completely (Claude > Quit Claude, not just closing the window) and open it again."},
	Cursor: {"Cursor", "Cursor",
		"Quit Cursor completely (Cursor > Quit Cursor, not just closing the window) and open it again."},
}

// report collects what the user still has to do, and the steps that failed.
type report struct {
	out      io.Writer
	failed   int
	restarts []string
	grants   []string
}

func (r *report) heading(s string) { _, _ = fmt.Fprintf(r.out, "\n%s\n", s) }
func (r *report) linef(format string, a ...any) {
	_, _ = fmt.Fprintf(r.out, "  "+format+"\n", a...)
}

func (r *report) fail(what string, err error) {
	r.failed++
	r.linef("%s: failed: %v", what, err)
}

// Run runs setup: the model, client and backup steps in that order, then the steps left to the user.
// A failed step does not stop the later ones, but Run then returns an error; canceling ctx (Ctrl-C)
// stops at once. Running it again changes nothing that is already set up.
func Run(ctx context.Context, env *Env, opts *Options) error {
	if env.Euid == 0 {
		return errors.New("setup must not run as root or with sudo: it sets up your own user account " +
			"(your MCP client configs and a job in your login session), so run it again as yourself, without sudo")
	}
	if err := validateClients(opts.Clients); err != nil {
		return err
	}
	r := &report{out: env.Out}

	r.heading("Transcription model")
	if err := modelStep(ctx, env, opts, r); err != nil {
		return r.stop(err)
	}
	r.heading("MCP clients")
	if opts.SkipClients {
		r.linef("Skipped (--skip-clients).")
	} else {
		if err := clientsStep(ctx, env, opts.Clients, r); err != nil {
			return r.stop(err)
		}
	}
	if ctx.Err() != nil {
		return r.stop(ctx.Err())
	}
	r.heading("Hourly backup")
	backupStep(env, opts, r)
	transcriptionStep(opts, r)
	photosStep(opts, r)
	if ctx.Err() != nil {
		return r.stop(ctx.Err())
	}

	nextSteps(r)
	if r.failed > 0 {
		noun := "steps"
		if r.failed == 1 {
			noun = "step"
		}
		return fmt.Errorf("%d %s failed; see above, fix the cause and run setup again", r.failed, noun)
	}
	return nil
}

func validateClients(names []string) error {
	for _, n := range names {
		if _, ok := clients[n]; !ok {
			return fmt.Errorf("unknown client %q: choose from %s", n, strings.Join(allClients, ", "))
		}
	}
	return nil
}

// modelStep downloads the model if it is missing. It returns an error only when ctx was canceled.
func modelStep(ctx context.Context, env *Env, opts *Options, r *report) error {
	if opts.SkipModel {
		r.linef("Skipped (--skip-model). Voice notes are not transcribed until the model is downloaded.")
		return nil
	}
	get := func(ctx context.Context, url string, w io.Writer) error {
		r.linef("Downloading the Whisper model (about 1.6 GB). Press Ctrl-C to stop; running setup again starts it over.")
		return env.GetModel(ctx, url, w)
	}
	path, downloaded, err := pkgsetup.EnsureModel(ctx, opts.StateDir, env.ModelURL, get)
	switch {
	case ctx.Err() != nil:
		r.linef("Nothing was left half-downloaded.")
		return ctx.Err()
	case err != nil:
		r.fail("Model", err)
	case downloaded:
		r.linef("Downloaded and checked: %s", path)
	default:
		r.linef("Already present, not downloaded again: %s", path)
	}
	return nil
}

// stop ends a run interrupted by Ctrl-C. It still lists the steps for what did change, because a
// rerun reports those changes as unchanged and would never mention them again. Setup checks for Ctrl-C
// between steps rather than canceling one part-way: a client's remove-then-add, or the backup job's
// install or rollback, would leave things half-done if cut short.
func (r *report) stop(err error) error {
	if steps := r.steps(); len(steps) > 0 {
		r.heading("What to do next")
		for i, s := range steps {
			r.linef("%d. %s", i+1, s)
		}
	}
	r.linef("Stopped.")
	return err
}

func (r *report) steps() []string { return append(dedupe(r.grants), dedupe(r.restarts)...) }

// clientsStep registers each client in turn. It returns an error only when ctx was canceled.
func clientsStep(ctx context.Context, env *Env, chosen []string, r *report) error {
	r.linef("Each client is set to run: %s serve", env.Bin)
	explicit := len(chosen) > 0
	for _, id := range allClients {
		c := clients[id]
		if explicit && !slices.Contains(chosen, id) {
			continue
		}
		if !explicit {
			if reason := missing(env, id); reason != "" {
				r.linef("%s: skipped, %s.", c.name, reason)
				continue
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		outcome, backup, err := register(env, id)
		if err != nil {
			r.fail(c.name, err)
			continue
		}
		msg := fmt.Sprintf("%s: %s", c.name, outcome)
		if backup != "" {
			msg += ". Your previous config is saved at " + backup
		}
		r.linef("%s", msg)
		if outcome != pkgsetup.Unchanged {
			r.restarts = append(r.restarts, c.restart)
			if id != ClaudeCode {
				r.grants = append(r.grants, grant(c.app, c.app, fullDiskAccess, accessibility))
			}
		}
		if id == ClaudeCode {
			if g := terminalGrant(env); g != "" {
				r.grants = append(r.grants, g)
			}
		}
	}
	return nil
}

const (
	fullDiskAccess = "Full Disk Access"
	accessibility  = "Accessibility"
)

// terminalGrant is the step granting this terminal what Claude Code needs and it lacks, or "".
func terminalGrant(env *Env) string {
	var perms []string
	if !env.CanReadWhatsApp() {
		perms = append(perms, fullDiskAccess)
	}
	if !env.Trusted() {
		perms = append(perms, accessibility)
	}
	if len(perms) == 0 {
		return ""
	}
	return terminalGrantText(perms...)
}

// terminalGrantText is the step giving the terminal app perms.
func terminalGrantText(perms ...string) string {
	return grant("your terminal app", "the terminal app", perms...) + " This terminal does not have it yet; do the same for " +
		"each terminal app you run claude in, then quit and reopen the terminal."
}

// missing says why a client looks absent from this Mac, or "" if it is there.
func missing(env *Env, id string) string {
	switch id {
	case ClaudeCode:
		if _, err := claudeLookPath(env)("claude"); err != nil {
			return "the claude command is not on your PATH. Install Claude Code, then run setup again"
		}
	case ClaudeDesktop:
		if !appInstalled(env, "Claude.app") {
			return notFound(ClaudeDesktop)
		}
	case Cursor:
		if !appInstalled(env, "Cursor.app") {
			return notFound(Cursor)
		}
	}
	return ""
}

func notFound(id string) string {
	return "not found on this Mac. Run setup with --client " + id + " to set it up anyway"
}

func appInstalled(env *Env, app string) bool {
	for _, dir := range env.AppDirs {
		if info, err := os.Stat(filepath.Join(dir, app)); err == nil && info.IsDir() {
			return true
		}
	}
	return false
}

func register(env *Env, id string) (pkgsetup.Outcome, string, error) {
	switch id {
	case ClaudeCode:
		o, err := pkgsetup.RegisterClaudeCode(env.Run, claudeLookPath(env), env.Home, env.Bin)
		return o, "", err
	case ClaudeDesktop:
		return pkgsetup.RegisterJSONClient(
			filepath.Join(env.Home, "Library", "Application Support", "Claude", "claude_desktop_config.json"), env.Bin)
	default:
		return pkgsetup.RegisterJSONClient(filepath.Join(env.Home, ".cursor", "mcp.json"), env.Bin)
	}
}

// claudeLookPath finds claude on PATH, or else where Claude Code's own installers put it, which is
// not always on the PATH of a new shell.
func claudeLookPath(env *Env) func(string) (string, error) {
	return func(name string) (string, error) {
		path, err := env.LookPath(name)
		if err == nil || name != "claude" {
			return path, err
		}
		for _, p := range []string{
			filepath.Join(env.Home, ".claude", "local", "claude"),
			filepath.Join(env.Home, ".local", "bin", "claude"),
		} {
			if info, statErr := os.Stat(p); statErr == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
				return p, nil
			}
		}
		return "", err
	}
}

func backupStep(env *Env, opts *Options, r *report) {
	switch {
	case opts.SkipBackup:
		r.linef("Skipped (--skip-backup).")
		return
	case env.Launcher == "":
		r.linef("Skipped: the backup launcher whatsapp-mcp-backup was not found next to %s. "+
			"Install whatsapp-mcp with Homebrew, or with make install from a clone, to get it.", env.Bin)
		return
	}
	launcher, installed, err := pkgsetup.InstallBackupAgent(opts.StateDir, env.Launcher, env.Home, env.Launchctl)
	if err != nil {
		r.fail("Backup job", err)
		return
	}
	if installed {
		r.linef("Installed the backup launcher at %s and started the hourly job.", launcher)
		r.grants = append(r.grants, launcherGrant(launcher))
		return
	}
	r.linef("Kept the existing backup launcher at %s, so the Full Disk Access grant it holds still applies, and reloaded the hourly job.",
		launcher)
	if msg := launcherFailure(filepath.Join(opts.StateDir, "backup.log")); msg != "" {
		r.linef("But its last run failed: %s", msg)
		r.grants = append(r.grants, "Replace the backup launcher, which cannot find whatsapp-mcp (for example after moving "+
			"from make install to Homebrew): delete "+launcher+", run setup again, and give the new launcher Full Disk Access.")
	}
}

// transcriptionStep creates or removes pkgbackup.NoTranscriptionFile as opts asks, or says how to.
// The file applies to every backup run without --max-transcriptions, so this runs even with
// --skip-backup.
func transcriptionStep(opts *Options, r *report) {
	path := pkgbackup.NoTranscriptionPath(opts.StateDir)
	off := pkgbackup.TranscriptionOff(opts.StateDir)
	switch opts.BackupTranscription {
	case TranscriptionOff:
		if off {
			r.linef("Voice note transcription for backups is already off: %s exists.", path)
			return
		}
		if err := os.MkdirAll(opts.StateDir, 0o700); err != nil {
			r.fail("Backup transcription", err)
			return
		}
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			r.fail("Backup transcription", err)
			return
		}
		r.linef("Turned voice note transcription off for backups: created %s. "+
			"Run setup with --backup-transcription to turn it back on.", path)
	case TranscriptionOn:
		if !off {
			r.linef("Voice note transcription for backups is already on: %s does not exist.", path)
			return
		}
		if err := os.Remove(path); err != nil {
			r.fail("Backup transcription", err)
			return
		}
		r.linef("Turned voice note transcription back on for backups: removed %s.", path)
	default:
		if off {
			r.linef("Backups do not transcribe voice notes, because %s exists. "+
				"Run setup with --backup-transcription to turn transcription back on.", path)
			return
		}
		r.linef("Backups transcribe voice notes. Run setup with --no-backup-transcription to stop that.")
	}
}

// photosStep writes or removes pkgbackup.PhotosFile as opts asks, or says how to. The file applies to
// every backup run, so this runs even with --skip-backup.
func photosStep(opts *Options, r *report) {
	path := pkgbackup.PhotosPath(opts.StateDir)
	stored, readErr := pkgbackup.PhotosDir(opts.StateDir)
	if errors.Is(readErr, syscall.ENOTDIR) {
		readErr = nil // a file where the state directory should be holds no setting; the write below reports it
	}
	switch opts.BackupPhotos {
	case PhotosOn:
		if readErr == nil && stored == opts.PhotosDir {
			r.linef("Photos are already copied to %s by every backup: %s says so.", stored, path)
			return
		}
		if err := os.MkdirAll(opts.StateDir, 0o700); err != nil {
			r.fail("Backup photos", err)
			return
		}
		if err := pkgbackup.SetPhotosDir(opts.StateDir, opts.PhotosDir); err != nil {
			r.fail("Backup photos", err)
			return
		}
		if readErr == nil && stored != "" {
			r.linef("Changed the photos folder from %s to %s. Photos already copied to %s are kept.", stored, opts.PhotosDir, stored)
		}
		r.linef("Photos are copied to %s by every backup. Run setup with --no-backup-photos to stop that.", opts.PhotosDir)
	case PhotosOff:
		if readErr == nil && stored == "" {
			r.linef("Copying photos in backups is already off: %s does not exist.", path)
			return
		}
		if err := pkgbackup.RemovePhotosSetting(opts.StateDir); err != nil {
			r.fail("Backup photos", err)
			return
		}
		if readErr != nil {
			r.linef("Stopped copying photos: removed %s, which was not readable.", path)
			return
		}
		r.linef("Stopped copying photos. Photos already copied to %s are kept.", stored)
	default:
		photosUnchanged(path, stored, readErr, r)
	}
}

// photosUnchanged reports the current photos setting, or that it cannot be read.
func photosUnchanged(path, stored string, readErr error, r *report) {
	switch {
	case readErr != nil:
		r.fail("Backup photos", readErr)
	case stored != "":
		r.linef("Backups copy photos to %s, because %s exists. Run setup with --no-backup-photos to stop that.", stored, path)
	default:
		r.linef("Backups do not copy photos. Run setup with --backup-photos to copy them into a folder per chat.")
	}
}

// launcherFailure returns the launcher's own error if it is the last line of the backup log, which
// means the latest run could not start whatsapp-mcp at all, or "" otherwise.
func launcherFailure(logPath string) string {
	data, err := os.ReadFile(logPath)
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if last := lines[len(lines)-1]; strings.HasPrefix(last, "whatsapp-mcp-backup: target") {
		return strings.TrimPrefix(last, "whatsapp-mcp-backup: ")
	}
	return ""
}

// launcherGrant is the step giving the backup launcher at path Full Disk Access.
func launcherGrant(path string) string {
	return "Give the backup launcher Full Disk Access: in System Settings > Privacy & Security > " +
		"Full Disk Access, click +, press Command-Shift-G, paste " + path + " and choose Open, then make sure its switch is on. " +
		"Until you do, every hourly backup fails."
}

// grant is the step giving who (named as item in the settings list) each permission in perms.
func grant(who, item string, perms ...string) string {
	step := fmt.Sprintf("Give %s %s: in System Settings > Privacy & Security > %s, add %s with + (or switch it on if it "+
		"is already listed)", who, strings.Join(perms, " and "), perms[0], item)
	if len(perms) > 1 {
		step += ", then do the same in Privacy & Security > " + perms[1]
	}
	return step + "."
}

const troubleshooting = "https://github.com/swade1987/whatsapp-mcp/blob/main/docs/troubleshooting.md"

func nextSteps(r *report) {
	steps := r.steps()
	if len(steps) == 0 && r.failed > 0 {
		return
	}
	r.heading("What to do next")
	if len(steps) == 0 {
		r.linef("Nothing new: setup made no changes that need a restart or a new permission.")
	}
	for i, s := range steps {
		r.linef("%d. %s", i+1, s)
	}
	r.linef("Setup cannot see what macOS has granted Claude or Cursor. If one of them cannot read WhatsApp or place "+
		"drafts, check that it has Full Disk Access and Accessibility: %s", troubleshooting)
}

func dedupe(in []string) []string {
	var out []string
	for _, s := range in {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}
