// Package httpagent implements `whatsapp-mcp http`, which installs `serve --http` as a LaunchAgent and
// prints the header MCP clients send to it.
package httpagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/urfave/cli/v2"

	"github.com/swade1987/whatsapp-mcp/pkg/commands/headers"
	"github.com/swade1987/whatsapp-mcp/pkg/commands/serve"
	"github.com/swade1987/whatsapp-mcp/pkg/common"
	"github.com/swade1987/whatsapp-mcp/pkg/macos"
	pkgsetup "github.com/swade1987/whatsapp-mcp/pkg/setup"
	"github.com/swade1987/whatsapp-mcp/pkg/transcribe"
)

const (
	// clientName is the name the printed registration gives the server in Claude Code.
	clientName = "whatsapp"

	installErr   = "whatsapp-mcp http install: "
	uninstallErr = "whatsapp-mcp http uninstall: "
	clientErr    = "whatsapp-mcp http client: "

	// maxTokenInput is the most `http client add` reads from stdin; a longer token is refused, not cut.
	maxTokenInput = 4096
)

func stateDirFlag() cli.Flag {
	return &cli.StringFlag{Name: "state-dir", Usage: "where the token lives", Value: transcribe.DefaultConfig().StateDir}
}

func install(c *cli.Context) error {
	// The state directory is always the default: the job and the printed headers helper use it.
	addr, proxyAddr, state := c.String("addr"), c.String("proxy-addr"), transcribe.DefaultConfig().StateDir
	if err := serve.CheckLoopback("--addr", addr); err != nil {
		return cli.Exit(installErr+err.Error(), 1)
	}
	allowHosts, err := serve.CheckProxy("--addr", addr, "--proxy-addr", proxyAddr, c.StringSlice("allow-host"))
	if err != nil {
		return cli.Exit(installErr+err.Error(), 1)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return cli.Exit(installErr+err.Error(), 1)
	}
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		return cli.Exit("whatsapp-mcp http install: find this binary: "+err.Error(), 1)
	}
	if _, err := serve.LoadOrCreateToken(state); err != nil {
		return cli.Exit(installErr+err.Error(), 1)
	}
	res, err := pkgsetup.InstallServeAgent(&pkgsetup.ServeAgent{
		StateDir: state, Home: home, BinSrc: exe, Addr: addr, InPlace: c.Bool("in-place"),
		BackupEvery: c.Duration("backup-every"), ProxyAddr: proxyAddr, AllowHosts: allowHosts,
		Launchctl: func(args ...string) error { return launchctl(c.Context, args...) },
	})
	if err != nil {
		return cli.Exit(installErr+err.Error(), 1)
	}
	printInstalled(c.App.Writer, &res, addr, state, macos.CurrentDraftingPermission(c.Context))
	if proxyAddr != "" {
		_, _ = fmt.Fprintf(c.App.Writer, "\nAlso serving a reverse proxy on http://%s/mcp, for requests with Host %s, each with "+
			"a client token of its own: give one with `whatsapp-mcp http client add <name>`.\n", proxyAddr, strings.Join(allowHosts, " or "))
	}
	return nil
}

// printInstalled says what install did and what is left to do. permission is what this macOS calls the
// permission sending needs.
func printInstalled(w io.Writer, res *pkgsetup.ServeAgentResult, addr, state, permission string) {
	_, _ = fmt.Fprintf(w, "Installed and loaded the LaunchAgent %s, serving on http://%s/mcp.\n", pkgsetup.ServeAgentLabel, addr)
	_, _ = fmt.Fprintf(w, "  binary: %s\n  job:    %s\n  token:  %s (mode 0600)\n  log:    %s\n\n",
		res.Bin, res.Plist, serve.TokenPath(state), filepath.Join(state, "serve.log"))
	if res.RemovedCopy != "" {
		_, _ = fmt.Fprintf(w, "Removed %s, the copy an earlier install made, so only the binary above looks granted. "+
			"Take it out of the Full Disk Access and %s lists if it is there.\n\n", res.RemovedCopy, permission)
	}
	switch {
	case res.InPlace:
		_, _ = fmt.Fprintf(w, "The job runs this binary where it is, so grant it, not your terminal or MCP client app, in "+
			"System Settings > Privacy & Security:\n  Full Disk Access: %s\n  %s: %s\n"+
			"A grant belongs to that exact build: after rebuilding it at this path, grant it again.\n\n", res.Bin, permission, res.Bin)
	case res.BinCopied:
		_, _ = fmt.Fprintf(w, "The binary was copied in, so grant it, not your terminal or MCP client app, in System Settings > "+
			"Privacy & Security:\n  Full Disk Access: %s\n  %s: %s\n"+
			"A grant belongs to that exact build: after installing a new build, grant it again.\n\n", res.Bin, permission, res.Bin)
	default:
		_, _ = fmt.Fprintln(w, "The installed binary was already this build, so its grants still apply.")
		_, _ = fmt.Fprintln(w)
	}
	cfg, _ := json.Marshal(map[string]string{
		"type": "http", "url": "http://" + addr + "/mcp",
		"headersHelper": helperCommand(res.Bin),
	})
	_, _ = fmt.Fprintf(w, "Register it with Claude Code:\n  claude mcp add-json --scope user %s %s\n", clientName, shellQuote(string(cfg)))
}

// printHeaders is headers.Print, except that a missing token points at `http install`: setup, which
// headers.Print names, would install a second server on the same address.
func printHeaders(w io.Writer, stateDir string) error {
	err := headers.Print(w, stateDir)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("no HTTP token in %s: run `whatsapp-mcp http install` first: %w", stateDir, fs.ErrNotExist)
	}
	return err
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
		return cli.Exit(uninstallErr+err.Error(), 1)
	}
	if err := pkgsetup.UninstallServeAgent(home, func(args ...string) error { return launchctl(c.Context, args...) }); err != nil {
		return cli.Exit(uninstallErr+err.Error(), 1)
	}
	_, _ = fmt.Fprintf(c.App.Writer, "Unloaded %s and removed its job file. The installed binary and the token are kept.\n",
		pkgsetup.ServeAgentLabel)
	return nil
}

// clientAdd records the token on stdin as client <name>'s. The token is read from stdin, never an
// argument, so it stays out of shell history and the process list, and only its SHA-256 is kept.
func clientAdd(c *cli.Context) error {
	name := c.Args().First()
	if c.NArg() != 1 {
		return cli.Exit(clientErr+"give one client name, and the token on stdin", 1)
	}
	if f, ok := c.App.Reader.(*os.File); ok {
		if info, err := f.Stat(); err == nil && info.Mode()&os.ModeCharDevice != 0 {
			return cli.Exit(clientErr+"pipe the token in on stdin, for example from your password manager's CLI", 1)
		}
	}
	tok, err := io.ReadAll(io.LimitReader(c.App.Reader, maxTokenInput+1))
	if err != nil {
		return cli.Exit(clientErr+"read the token from stdin: "+err.Error(), 1)
	}
	if len(tok) > maxTokenInput {
		return cli.Exit(fmt.Sprintf("%sthe token on stdin is longer than %d bytes", clientErr, maxTokenInput), 1)
	}
	if err := serve.AddClient(c.String("state-dir"), name, string(tok)); err != nil {
		return cli.Exit(clientErr+err.Error(), 1)
	}
	_, _ = fmt.Fprintf(c.App.Writer, "Client %q can now connect through the proxy listener with its token. "+
		"Only the token's SHA-256 is kept, in %s.\n", name, serve.ClientsDir(c.String("state-dir")))
	return nil
}

func clientRemove(c *cli.Context) error {
	if c.NArg() != 1 {
		return cli.Exit(clientErr+"give one client name", 1)
	}
	err := serve.RemoveClient(c.String("state-dir"), c.Args().First())
	if errors.Is(err, fs.ErrNotExist) {
		return cli.Exit(clientErr+"no client "+strconv.Quote(c.Args().First()), 1)
	}
	if err != nil {
		return cli.Exit(clientErr+err.Error(), 1)
	}
	_, _ = fmt.Fprintf(c.App.Writer, "Removed client %q; its token stops working with the next request.\n", c.Args().First())
	return nil
}

func clientList(c *cli.Context) error {
	names, err := serve.ListClients(c.String("state-dir"))
	if err != nil {
		return cli.Exit(clientErr+err.Error(), 1)
	}
	for _, n := range names {
		_, _ = fmt.Fprintln(c.App.Writer, n)
	}
	return nil
}

// launchctl runs /bin/launchctl with args, putting its output in the error when it fails.
func launchctl(ctx context.Context, args ...string) error {
	out, err := exec.CommandContext(ctx, "/bin/launchctl", args...).CombinedOutput()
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
				Usage: "copy this binary to ~/Library/Application Support/whatsapp-mcp/bin, then install and load the LaunchAgent",
				Flags: append(common.Flags(),
					&cli.StringFlag{Name: "addr", Usage: "loopback host:port to serve on", Value: serve.DefaultHTTPAddr},
					&cli.BoolFlag{Name: "in-place", Usage: "run this binary where it is instead of copying it into the state " +
						"directory; for a binary kept at a stable path, such as a pinned clone's build"},
					&cli.DurationFlag{Name: "backup-every", Usage: "also run the backup in the server this often (for example 1h); " +
						"0, the default, leaves backups to the hourly job"},
					&cli.StringFlag{Name: "proxy-addr", Usage: "also listen on this second loopback host:port for a reverse proxy " +
						"on this Mac, such as `tailscale serve`; it admits only client tokens (see `http client`). Needs --allow-host"},
					&cli.StringSliceFlag{Name: "allow-host", Usage: "with --proxy-addr, a Host (name:port) the proxy forwards its " +
						"clients' requests with. Repeatable"},
				),
				Action: install,
			},
			{
				Name:  "client",
				Usage: "manage the tokens of clients that reach the server through a reverse proxy (install --proxy-addr)",
				Description: "Each client, such as another machine on your tailnet, gets a token of its own. Only its SHA-256 " +
					"is kept, in <state-dir>/" + serve.ClientsDirName + ", and it works only on the proxy listener. " +
					"Changes take effect on the next request, with no restart.",
				Subcommands: []*cli.Command{
					{
						Name: "add", Usage: "record the token on stdin as this client's (replacing any earlier one)",
						ArgsUsage: "<name>", Flags: append(common.Flags(), stateDirFlag()), Action: clientAdd,
					},
					{
						Name: "remove", Usage: "stop accepting this client's token", ArgsUsage: "<name>",
						Flags: append(common.Flags(), stateDirFlag()), Action: clientRemove,
					},
					{
						Name: "list", Usage: "print the names of the clients with a token",
						Flags: append(common.Flags(), stateDirFlag()), Action: clientList,
					},
				},
			},
			{
				Name:   "uninstall",
				Usage:  "unload the LaunchAgent and remove its job file",
				Flags:  common.Flags(),
				Action: uninstall,
			},
			{
				Name:   "headers",
				Usage:  "the same as `whatsapp-mcp headers`, for clients registered with this name",
				Flags:  append(common.Flags(), stateDirFlag()),
				Action: func(c *cli.Context) error { return printHeaders(c.App.Writer, c.String("state-dir")) },
			},
		},
	})
}
