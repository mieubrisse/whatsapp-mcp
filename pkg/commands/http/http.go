// Package http implements `whatsapp-mcp http`, which installs `serve --http` as a LaunchAgent and
// prints the header MCP clients send to it.
package http

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/urfave/cli/v2"

	"github.com/swade1987/whatsapp-mcp/pkg/commands/serve"
	"github.com/swade1987/whatsapp-mcp/pkg/common"
	pkgsetup "github.com/swade1987/whatsapp-mcp/pkg/setup"
	"github.com/swade1987/whatsapp-mcp/pkg/transcribe"
)

// clientName is the name the printed registration gives the server in Claude Code.
const clientName = "whatsapp"

func stateDirFlag() cli.Flag {
	return &cli.StringFlag{Name: "state-dir", Usage: "where the token, the installed binary and serve.log live",
		Value: transcribe.DefaultConfig().StateDir}
}

func install(c *cli.Context) error {
	addr, state := c.String("addr"), c.String("state-dir")
	if err := serve.CheckLoopback(addr); err != nil {
		return cli.Exit("whatsapp-mcp http install: "+err.Error(), 1)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return cli.Exit("whatsapp-mcp http install: "+err.Error(), 1)
	}
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		return cli.Exit("whatsapp-mcp http install: find this binary: "+err.Error(), 1)
	}
	if _, err := serve.LoadOrCreateToken(state); err != nil {
		return cli.Exit("whatsapp-mcp http install: "+err.Error(), 1)
	}
	res, err := pkgsetup.InstallServeAgent(&pkgsetup.ServeAgent{
		StateDir: state, Home: home, BinSrc: exe, Addr: addr,
		BackupEvery: c.Duration("backup-every"),
		Launchctl:   launchctl,
	})
	if err != nil {
		return cli.Exit("whatsapp-mcp http install: "+err.Error(), 1)
	}
	printInstalled(c.App.Writer, &res, addr, state)
	return nil
}

func printInstalled(w io.Writer, res *pkgsetup.ServeAgentResult, addr, state string) {
	_, _ = fmt.Fprintf(w, "Installed and loaded the LaunchAgent %s, serving on http://%s/mcp.\n", pkgsetup.ServeAgentLabel, addr)
	_, _ = fmt.Fprintf(w, "  binary: %s\n  job:    %s\n  token:  %s (mode 0600)\n  log:    %s\n\n",
		res.Bin, res.Plist, serve.TokenPath(state), filepath.Join(state, "serve.log"))
	if res.BinCopied {
		_, _ = fmt.Fprintf(w, "The binary was copied in, so grant it, not your terminal or MCP client app, in System Settings > "+
			"Privacy & Security:\n  Full Disk Access: %s\n  Accessibility:    %s\n"+
			"A grant belongs to that exact build: after installing a new build, grant it again.\n\n", res.Bin, res.Bin)
	} else {
		_, _ = fmt.Fprintln(w, "The installed binary was already this build, so its grants still apply.")
		_, _ = fmt.Fprintln(w)
	}
	cfg, _ := json.Marshal(map[string]string{
		"type": "http", "url": "http://" + addr + "/mcp",
		"headersHelper": helperCommand(res.Bin),
	})
	_, _ = fmt.Fprintf(w, "Register it with Claude Code:\n  claude mcp add-json --scope user %s %s\n", clientName, shellQuote(string(cfg)))
}

// helperCommand is the shell command Claude Code runs to get the headers. It double-quotes bin, whose
// path has a space in it, so the JSON holding it needs no single quotes and can itself be single-quoted.
func helperCommand(bin string) string {
	if strings.ContainsAny(bin, "\"$`\\") {
		return shellQuote(bin) + " http headers"
	}
	return `"` + bin + `" http headers`
}

// shellQuote quotes s for a POSIX shell.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func uninstall(c *cli.Context) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return cli.Exit("whatsapp-mcp http uninstall: "+err.Error(), 1)
	}
	if err := pkgsetup.UninstallServeAgent(home, launchctl); err != nil {
		return cli.Exit("whatsapp-mcp http uninstall: "+err.Error(), 1)
	}
	_, _ = fmt.Fprintf(c.App.Writer, "Unloaded %s and removed its job file. The installed binary and the token are kept.\n",
		pkgsetup.ServeAgentLabel)
	return nil
}

// headers prints the request headers an MCP client sends, as the JSON object Claude Code's
// headersHelper expects. It reads the token and never creates one.
func headers(c *cli.Context) error {
	tok, err := serve.ReadToken(c.String("state-dir"))
	if errors.Is(err, fs.ErrNotExist) {
		return cli.Exit("whatsapp-mcp http headers: no token yet; run `whatsapp-mcp http install` first", 1)
	}
	if err != nil {
		return cli.Exit("whatsapp-mcp http headers: "+err.Error(), 1)
	}
	return json.NewEncoder(c.App.Writer).Encode(map[string]string{"Authorization": "Bearer " + tok})
}

// launchctl runs /bin/launchctl with args, putting its output in the error when it fails.
func launchctl(args ...string) error {
	out, err := exec.Command("/bin/launchctl", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("launchctl %s: %s: %w", strings.Join(args, " "), strings.TrimSpace(string(out)), err)
	}
	return nil
}

func init() {
	common.RegisterCommand(&cli.Command{
		Name:  "http",
		Usage: "run the MCP server as a LaunchAgent that clients reach over local HTTP",
		Description: "The LaunchAgent runs `whatsapp-mcp serve --http` from its own copy of the binary, so that copy, " +
			"not your terminal or MCP client app, is what holds Full Disk Access and Accessibility.",
		Before: common.Before,
		Subcommands: []*cli.Command{
			{
				Name:  "install",
				Usage: "copy this binary to <state-dir>/bin, then install and load the LaunchAgent",
				Flags: append(common.Flags(), stateDirFlag(),
					&cli.StringFlag{Name: "addr", Usage: "loopback host:port to serve on", Value: serve.DefaultHTTPAddr},
					&cli.DurationFlag{Name: "backup-every", Usage: "also run the backup in the server this often (for example 1h); " +
						"0, the default, leaves backups to the hourly job"},
				),
				Action: install,
			},
			{
				Name:   "uninstall",
				Usage:  "unload the LaunchAgent and remove its job file",
				Flags:  common.Flags(),
				Action: uninstall,
			},
			{
				Name:   "headers",
				Usage:  "print the Authorization header as JSON, for an MCP client's headers helper",
				Flags:  append(common.Flags(), stateDirFlag()),
				Action: headers,
			},
		},
	})
}
