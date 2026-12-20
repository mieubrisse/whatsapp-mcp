Configuration and permissions
=============================

This page explains how whatsapp-mcp is connected to your MCP client, which macOS permissions it needs and which app they belong to, the options `whatsapp-mcp serve` takes, and where whatsapp-mcp keeps its files.

Most people never need to edit anything by hand: `whatsapp-mcp setup` does the configuration for you, as described in [the installation guide](installation.md). Read on if you want to know exactly what it changed, if you use a client setup does not know about, or if something does not work.

How a client runs whatsapp-mcp
------------------------------

Your MCP client starts whatsapp-mcp itself, as a child process, and talks to it over stdin and stdout. You never start the server by hand. Every client is configured with the same thing: a server named `whatsapp` that runs this command, with the full path to the program:

```text
<path>/whatsapp-mcp serve
```

The path depends on how you installed:

| Installed with | Path |
|---|---|
| Homebrew on Apple silicon | `/opt/homebrew/bin/whatsapp-mcp` |
| Homebrew on Intel | `/usr/local/bin/whatsapp-mcp` |
| `make install` from a clone | `whatsapp-mcp` in your Go bin directory: `$(go env GOBIN)`, or `$(go env GOPATH)/bin` if `GOBIN` is not set |

`command -v whatsapp-mcp` prints the path in use. With Homebrew, use the `bin` path above, never a path under `Cellar`: the `Cellar` path contains the version number, so it stops existing at the next `brew upgrade`. Setup takes care of this for you.

What setup configures
---------------------

`whatsapp-mcp setup` runs three steps in this order, then lists what is left for you to do, such as permissions to grant and apps to restart:

1. **Transcription model.** Downloads the Whisper model used to transcribe voice notes (about 1.6 GB) into the state directory, and checks its size and SHA-256. A model that is already there is not downloaded again.
2. **MCP clients.** Registers whatsapp-mcp with Claude Code, Claude Desktop and Cursor, each in the way described in [Setting up each client by hand](#setting-up-each-client-by-hand). Without `--client`, it sets up each client it finds on this Mac and skips the others: Claude Code if the `claude` command is on your `PATH` or in one of the places Claude Code's installers put it (`~/.claude/local/claude` or `~/.local/bin/claude`), Claude Desktop if `Claude.app` is in `/Applications` or `~/Applications`, and Cursor if `Cursor.app` is in either of those folders.
3. **Hourly backup.** Installs the launchd job that backs up your chats every hour. [The backup guide](backup.md#setting-up-the-hourly-job) describes this step. It also says whether backups transcribe voice notes, and applies `--no-backup-transcription` or `--backup-transcription` if you gave one. It says whether backups copy photos too, and applies `--backup-photos` or `--no-backup-photos` if you gave one. Those parts run even with `--skip-backup`.

A step that fails does not stop the later ones, but setup then exits with an error, and you can run it again once you have fixed the cause. Running it again changes nothing that is already set up, except that it reloads the hourly backup job. It refuses to run as root or with `sudo`, because everything it sets up belongs to your own user account.

| Option | What it does |
|---|---|
| `--client <name>` | Set up only this client: `claude-code`, `claude-desktop` or `cursor`. Repeat it for more than one. A client you name is set up even if setup cannot find its app on this Mac, though Claude Code still needs the `claude` command. |
| `--skip-model` | Do not download the model. Voice notes are not transcribed until it is there. |
| `--skip-clients` | Do not register with any MCP client. |
| `--skip-backup` | Do not install the hourly backup job. It does not affect `--no-backup-transcription`, `--backup-transcription`, `--backup-photos` or `--no-backup-photos`. |
| `--no-backup-transcription` | Stop backups, the hourly job included, transcribing voice notes, by creating `no-backup-transcription` in the state directory. The MCP server still transcribes them. See [the backup guide](backup.md#voice-note-transcription). |
| `--backup-transcription` | Let backups transcribe voice notes again, by removing that file. Give one of the two, not both; without either, setup leaves the setting as it is and says which way it is set. |
| `--backup-photos` | Make backups, the hourly job included, copy each photo WhatsApp has downloaded into a folder per chat, by writing the folder's path to `backup-photos` in the state directory. Off unless you give it. See [the backup guide](backup.md#photos). |
| `--photos-dir <path>` | The folder `--backup-photos` copies into: an absolute path, one starting with `~/`, or a relative path, which is resolved from the current directory when setup runs. Defaults to `~/Pictures/WhatsApp`. Choose a folder used only for this, not your home folder for example, because the backup makes the folder private to your user and fills it with one folder per chat. Changing it sends photos copied from then on to the new folder; photos already copied stay in the old one and are never copied again. See [the backup guide](backup.md#photos) before moving them yourself. It is an error without `--backup-photos`, and setup refuses a folder that is, or is inside, WhatsApp's data folder or the state directory. |
| `--no-backup-photos` | Stop backups copying photos, by deleting `backup-photos`. Photos already copied are kept. Give one of `--backup-photos` and `--no-backup-photos`, not both; without either, setup leaves the setting as it is and says which way it is set. |
| `--log-level <level>` | `debug`, `info`, `warn` or `error`. |

Setting up each client by hand
------------------------------

These are the exact changes setup makes. In each example, replace `/opt/homebrew/bin/whatsapp-mcp` with your path from [How a client runs whatsapp-mcp](#how-a-client-runs-whatsapp-mcp).

### Claude Code

Register the server in user scope, so it is available in every project:

```console
claude mcp add -s user whatsapp -- /opt/homebrew/bin/whatsapp-mcp serve
```

Check it with `claude mcp get whatsapp`. Claude Code reads the change when a session starts, so start a new session; sessions already running do not see it.

If a `whatsapp` server is also registered in local or project scope, Claude Code uses that one instead, and setup leaves it alone and tells you so. Remove it with `claude mcp remove whatsapp -s local` (or `-s project`) if you want the user-scope entry to apply.

To undo:

```console
claude mcp remove whatsapp -s user
```

### Claude Desktop

Claude Desktop reads its servers from this file:

```text
~/Library/Application Support/Claude/claude_desktop_config.json
```

Add a `whatsapp` entry under `mcpServers`. If the file does not exist yet, this is its whole content:

```json
{
  "mcpServers": {
    "whatsapp": {
      "command": "/opt/homebrew/bin/whatsapp-mcp",
      "args": ["serve"]
    }
  }
}
```

If the file already has other servers or settings, keep them and add only the `whatsapp` entry inside `mcpServers`. Then quit Claude completely (Claude > Quit Claude, not just closing the window) and open it again.

To undo, delete the `whatsapp` entry from `mcpServers` and restart Claude the same way.

### Cursor

Cursor reads its global servers from this file:

```text
~/.cursor/mcp.json
```

It takes the same format as Claude Desktop, so the example above works unchanged. Quit Cursor completely (Cursor > Quit Cursor, not just closing the window) and open it again.

To undo, delete the `whatsapp` entry from `mcpServers` and restart Cursor.

### How setup edits the JSON files

Setup changes only the `whatsapp` entry in Claude Desktop's and Cursor's files, and keeps everything else:

- It sets the entry's `command` to your whatsapp-mcp path, and sets `args` to `["serve"]` if the entry has none. Other keys in the entry, such as `env`, are kept, and so are `args` that start with `serve`.
- Before it first rewrites an existing file, it copies it to the same name with `.bak` added, for example `claude_desktop_config.json.bak`. An existing `.bak` is never overwritten, so it always holds the file as it was before setup first changed it. Restoring it also undoes any change you made to the file since then.
- A rewritten file has its keys sorted and is indented with two spaces.
- It does not change a file it cannot read as JSON, including JSON with comments or trailing commas, or a `whatsapp` entry that has a `url` or `args` that do not start with `serve`. It reports the problem and leaves the file as it was.

### Other MCP clients

Any client that can start a local server over stdio works. Configure it to run your whatsapp-mcp path with the single argument `serve`, then give the app that runs the client the permissions in [macOS permissions](#macos-permissions).

### Setting PATH and other environment variables

Voice notes are transcribed with `ffmpeg` and `whisper-cli`, which the server looks for on the `PATH` it was started with. Claude Code starts the server with your terminal's environment, so if `ffmpeg` works in your terminal, it works there too. An app opened from the Dock or Finder may start it with a shorter `PATH` that leaves out Homebrew's directory. If voice notes come back as `unavailable: ffmpeg not found` or `unavailable: whisper-cli not found` (see [the troubleshooting guide](troubleshooting.md#unavailable-ffmpeg-not-found-or-unavailable-whisper-cli-not-found)), set `PATH` for the server.

For Claude Desktop or Cursor, add an `env` object to the entry. Use the directory that `dirname "$(command -v ffmpeg)"` prints in place of `/opt/homebrew/bin`:

```json
{
  "mcpServers": {
    "whatsapp": {
      "command": "/opt/homebrew/bin/whatsapp-mcp",
      "args": ["serve"],
      "env": {
        "PATH": "/opt/homebrew/bin:/usr/bin:/bin"
      }
    }
  }
}
```

For Claude Code, pass it with `-e` when you add the server:

```console
claude mcp add -s user whatsapp -e PATH=/opt/homebrew/bin:/usr/bin:/bin -- /opt/homebrew/bin/whatsapp-mcp serve
```

Running setup again keeps these variables.

macOS permissions
-----------------

whatsapp-mcp needs two macOS permissions:

- **Full Disk Access**, to read WhatsApp's database. macOS protects the folder WhatsApp keeps it in, `~/Library/Group Containers/group.net.whatsapp.WhatsApp.shared`, and every tool needs it, because the server started over stdio stops at startup if it cannot open the database. A server started with `--http` stays up and fails each tool call instead.
- **Accessibility**, to send messages. The server finds WhatsApp's message box, sets its text and presses its send button through the macOS Accessibility API ([the safety model](safety.md#what-it-can-do-to-whatsapp) lists exactly what it touches). Reading works without it; queued messages wait until it is granted.

### Which app needs them

When your MCP client starts the server over stdio, macOS does not give these permissions to `whatsapp-mcp` itself. When an app starts another program, macOS checks the permissions of the app that started it, so the server runs with whatever the app running your MCP client holds. Adding the `whatsapp-mcp` program itself to these lists does not help.

| You use | Grant Full Disk Access and Accessibility to | Shown in System Settings as |
|---|---|---|
| Claude Code | The terminal app you run `claude` in, such as Terminal, iTerm2 or Ghostty. If you run `claude` in an editor's built-in terminal, such as VS Code's or Cursor's, grant the editor. If you use more than one, grant each of them. | The terminal's or editor's name |
| Claude Desktop | Claude Desktop | Claude |
| Cursor | Cursor | Cursor |
| Another MCP client | The app that runs the client | That app's name |

If you [serve over HTTP from a LaunchAgent](#serving-over-http-from-a-launchagent), this table does not apply: no client app starts the server, so you grant both permissions to the LaunchAgent's own copy of `whatsapp-mcp` instead, and your terminal and client apps need neither.

The hourly backup is the exception. A launchd job does not run inside any of these apps, so it gets Full Disk Access of its own, through a small launcher program in the state directory, `whatsapp-mcp-backup`. It does not need Accessibility, because it never sends. [The backup guide](backup.md#granting-full-disk-access-to-the-launcher) walks through that grant, and [the design decisions page](design.md#the-backup-launcher-and-full-disk-access) explains why the launcher exists.

Setup's list of next steps names the right app for each client it configured. For Claude Code it also checks the terminal you ran it in and lists a grant only if that terminal is missing one. It cannot check Claude Desktop or Cursor from a terminal, so it lists their grants whenever it added or changed their entry.

### Granting Full Disk Access

1. Open System Settings > Privacy & Security > Full Disk Access.
2. If the app is already listed, turn its switch on. Otherwise click **+**, authenticate if asked, choose the app in Applications (terminal apps such as Terminal are in Applications > Utilities), and click **Open**.
3. Make sure the app's switch is on.

### Granting Accessibility

1. Open System Settings > Privacy & Security > Accessibility.
2. Add the same app in the same way, and make sure its switch is on.

After granting either permission, quit the app completely and open it again. An app that is already running does not pick up a new grant.

### Undoing the permissions

In each of the two settings panes, select the app and click **−**, or turn its switch off. Only do this for an app you granted just for whatsapp-mcp: your terminal or another tool may need the same permission for other work. For the backup launcher, remove `whatsapp-mcp-backup` from the Full Disk Access list once you have removed the job ([the installation guide](installation.md#uninstall)).

Options for `whatsapp-mcp serve`
--------------------------------

The client entries above pass no options, and a standard install needs none. These exist for unusual setups:

| Option | Default | What it does |
|---|---|---|
| `--state-dir <dir>` | `~/Library/Application Support/whatsapp-mcp` | Where the server finds the Whisper model (`models/ggml-large-v3-turbo.bin`) and keeps the transcript cache, the send queue and its locks. Setup always puts the model in the default directory, and the hourly backup always uses it, so if you change this, move the model into `<dir>/models/` yourself. The backup stays in the default directory. |
| `--container-dir <dir>` | `~/Library/Group Containers/group.net.whatsapp.WhatsApp.shared` | Where to read WhatsApp's database from. |
| `--http <host:port>` | none (stdio) | Serve over streamable HTTP on this loopback address instead of stdio. Every request must carry the bearer token. See [Serving over HTTP from a LaunchAgent](#serving-over-http-from-a-launchagent). |
| `--backup-every <duration>` | `0` (never) | With `--http`, also run the backup inside the server this often, for example `1h`. |
| `--proxy-http <host:port>` | none | With `--http`, also listen on this second loopback address for a reverse proxy on your Mac to forward to. It admits only client tokens, never the server's own. Needs `--allow-host`. See [Reaching the server from another machine](#reaching-the-server-from-another-machine). |
| `--allow-host <name:port>` | none | With `--proxy-http`, a `Host` the proxy forwards its clients' requests with; that listener admits no other. Repeatable. |
| `--backup-max-transcriptions <n>` | `0` | With `--backup-every`, the most voice notes each of those backups transcribes. The default transcribes none in the background. |
| `--log-level <level>`, `-l <level>` | `info` | How much the server logs: `debug`, `info`, `warn` or `error`. The `LOGLEVEL` environment variable sets the same thing. |

Options go after `serve` in the client's arguments, for example `"args": ["serve", "--log-level", "debug"]`, or `-- /opt/homebrew/bin/whatsapp-mcp serve --log-level debug` with `claude mcp add`. When you run setup again, it keeps arguments that start with `serve`. The one exception is a Claude Code entry with extra arguments that runs a different whatsapp-mcp path, for example after you move from `make install` to Homebrew: setup leaves that entry alone and prints the commands to update it by hand. To set `LOGLEVEL` instead, add it like `PATH` in [Setting PATH and other environment variables](#setting-path-and-other-environment-variables).

The server writes its logs to stderr as JSON lines, never to stdout, which carries the MCP protocol. Your client decides where stderr goes. Claude Desktop writes it to `~/Library/Logs/Claude/mcp-server-whatsapp.log`. In Claude Code, the `/mcp` command shows whether the server is connected. [The troubleshooting guide](troubleshooting.md#where-errors-appear) explains what to look for.

Serving over HTTP from a LaunchAgent
------------------------------------

By default each MCP client starts its own `whatsapp-mcp serve` over stdio, so the client's app must hold Full Disk Access and Accessibility, and every other program that app runs, such as every agent session in a terminal, holds them too. Instead, you can run one server as a LaunchAgent in your login session and have clients connect to it over local HTTP. Then only the server's own binary holds the two permissions.

### Turn it on

```console
whatsapp-mcp http install
```

This copies the `whatsapp-mcp` you ran to `~/Library/Application Support/whatsapp-mcp/bin/whatsapp-mcp`, creates the bearer token, writes `~/Library/LaunchAgents/com.mieubrisse.whatsapp-mcp.serve.plist`, and loads it with `launchctl bootstrap gui/<your uid>`. The job runs `serve --http 127.0.0.1:47613` in your login (Aqua) session, which Accessibility needs, starts at login, and is restarted if it exits. It prints the binary's path and the command to register the server. If an earlier build installed the job under its old label, `com.swade1987.whatsapp-mcp.serve`, install unloads that job and removes its plist. Options:

| Option | Default | What it does |
|---|---|---|
| `--addr <host:port>` | `127.0.0.1:47613` | Where to listen. Only a loopback IP address is accepted. |
| `--backup-every <duration>` | `0` (never) | Also run the backup inside the server this often, for example `1h`. Background transcription stays off. With it on you can remove the hourly job, whose launcher then no longer needs its own grant. |
| `--in-place` | off | Run the `whatsapp-mcp` you ran where it is, instead of copying it. See [Running the binary in place](#running-the-binary-in-place). |
| `--proxy-addr <host:port>` | none | Pass `--proxy-http` to the server. Needs `--allow-host`. See [Reaching the server from another machine](#reaching-the-server-from-another-machine). |
| `--allow-host <name:port>` | none | Pass `--allow-host` to the server. Repeatable. |

The copy lives outside Homebrew, so `brew upgrade` never replaces it. To move to a new build, run `whatsapp-mcp http install` again from that build, with the same options: install writes the job from the options you give it, so leaving out `--proxy-addr` and `--allow-host` turns access from other machines off.

### Running the binary in place

If you keep whatsapp-mcp at a stable path of your own, for example built from a pinned clone of the repository, `whatsapp-mcp http install --in-place` points the job at that binary instead of copying it. The path is the binary's real location, with symlinks resolved. You then grant that path, not the copy, and `http install` prints it in the grant steps and in the `claude mcp add-json` line.

- Install refuses a binary in a temporary directory, which includes one started with `go run`, and one in Homebrew's Cellar, whose path changes on every upgrade. For a Homebrew install, leave out `--in-place`.
- If an earlier install left a copy at `~/Library/Application Support/whatsapp-mcp/bin/whatsapp-mcp`, install removes it and says so, so only one binary looks granted. Take the copy out of the two permission lists too.
- Rebuilding the binary at that path changes its contents, so grant it again after each rebuild, as below. The running server keeps the old build until it restarts; restart it with `launchctl kickstart -k gui/$(id -u)/com.mieubrisse.whatsapp-mcp.serve`. Run `http install --in-place` again only if the path changes.

### Grant the permissions to the installed binary

In System Settings > Privacy & Security, add `~/Library/Application Support/whatsapp-mcp/bin/whatsapp-mcp`, or with `--in-place` the path install printed, to Full Disk Access and to Accessibility (in the file dialog, press Cmd-Shift-G and paste the path). The server does not open WhatsApp's data until the first tool call, so the first `list_chats` may bring up a macOS prompt that names `whatsapp-mcp` and asks to access data from other apps. The call waits until you answer it.

A grant belongs to one build. Go signs the binary ad hoc, so its signature is a hash of the file's contents, and the grant is tied to that signature. Building the same commit again with the same Go version gives identical bytes, but by default any other commit gives different ones, even one that changes only documentation, because Go stamps the commit into the binary. So does a file that git does not track lying in the clone (measured: an empty untracked file changed the hash), because Go also stamps whether the clone was modified. To keep a granted build's hash from depending on those, build with `-buildvcs=false`, as `make install` does; see [Building a binary you grant](installation.md#building-a-binary-you-grant). Running `http install` again with identical bytes leaves the installed file alone, keeps the grants and says so; otherwise it says the binary was copied in and must be granted again.

### Register the server with Claude Code

Remove any stdio registration of the same name first, then add the HTTP one. Claude Code runs the `headersHelper` command each time it connects and sends the header it prints, so the token never appears in Claude Code's configuration:

```console
claude mcp remove whatsapp --scope user
claude mcp add-json --scope user whatsapp '{"type":"http","url":"http://127.0.0.1:47613/mcp","headersHelper":"\"/Users/<you>/Library/Application Support/whatsapp-mcp/bin/whatsapp-mcp\" http headers"}'
```

`http install` prints this command with your own path filled in. `whatsapp-mcp http headers` prints `{"Authorization":"Bearer <token>"}`. Register at user scope: Claude Code runs a project-scoped helper only after you trust that project. Any client that can send a fixed header can use the server the same way.

### Reaching the server from another machine

The server listens only on loopback, but a reverse proxy on your Mac can forward to it from another machine you own, for example `tailscale serve` from your Tailscale network. The proxy forwards to a second loopback port of its own, which admits only client tokens: each other machine gets one, and only the token's SHA-256 is kept on your Mac. The server's own token works only on its main port, which refuses any request carrying the headers a proxy adds (`X-Forwarded-*`, `Forwarded`, `Tailscale-*`), so a proxy pointed there by mistake gets nothing.

1. Give the server the proxy's port, and the name the proxy forwards. `tailscale serve` passes on the `Host` the client asked for, which is your Mac's MagicDNS name with the port, so install with that name:

   ```console
   whatsapp-mcp http install --proxy-addr 127.0.0.1:47614 --allow-host <your-mac>.<tailnet>.ts.net:47614
   ```

2. Publish that port to your tailnet only, never with Funnel. Point the proxy at the proxy port, never at the main one, whose token any program on your Mac can read:

   ```console
   tailscale serve --bg --https=47614 http://127.0.0.1:47614
   ```

3. Give the other machine a token: generate at least 32 random letters and digits, keep them in your password manager, and record the token as a client by piping it in, so it never appears on a command line:

   ```console
   <command that prints the token> | whatsapp-mcp http client add <name>
   ```

   `whatsapp-mcp http client list` shows the clients, and `whatsapp-mcp http client remove <name>` stops accepting one. Both take effect on the next request, with no restart. Put any `--state-dir` before the name.

4. On the other machine, send `Authorization: Bearer <token>` to `https://<your-mac>.<tailnet>.ts.net:47614/mcp`. With Claude Code, register an HTTP server whose `headersHelper` prints that header from a file only you can read.

The other machine can reach the server only while your Mac is awake and on the tailnet. While it is not, a connection times out rather than being refused, so give the client a short connection timeout.

### What protects the server

- It listens only on loopback addresses, so other machines can reach it only through a proxy you run, and then only with a client token.
- Every request must carry `Authorization: Bearer <token>`. The token is 32 random bytes, created on first run in `~/Library/Application Support/whatsapp-mcp/http-token` with mode 0600. A token file that other users can read, or that is a symlink, is refused; delete it and run the server again to make a new one.
- A request that carries an `Origin` or `Sec-Fetch-Site` header, which web browsers add, is refused, as is one whose `Host` the port does not take: on the main port the server's own address or `localhost` with its port, on the proxy port only the names `--allow-host` gives. A web page you visit therefore cannot use the server, even through DNS rebinding.
- Which token a request may use depends on the port it arrived on, never on anything the request says: the server's own token only on the main port, a client token only on the proxy port. A proxy forwards whatever `Host` its client sends, so this is what keeps the server's token, which any program on your Mac can read, useless from another machine. The main port also refuses any request that carries a proxy's forwarding headers, in case a proxy is pointed at it. A client token file, or the `http-clients` directory, that is not private to your user is ignored.

The token does not stop a program running as your user: such a program can read the token file. Without the server, it would also need Full Disk Access to read WhatsApp's data. Run the server only if you accept that.

### Turn it off

```console
whatsapp-mcp http uninstall
```

This unloads the job and removes its plist. The installed binary and the token stay, so installing again keeps the grants. Remove the binary from the two permission lists, then delete `~/Library/Application Support/whatsapp-mcp/bin` and `http-token` if you are done with it.

Where state lives
-----------------

whatsapp-mcp keeps its own files in one directory, `~/Library/Application Support/whatsapp-mcp`. Only your user can open it: the server, the backup and the model download each set it to mode 0700, even if it already exists, because it holds transcripts of your messages.

| File | Written by | What it is |
|---|---|---|
| `models/ggml-large-v3-turbo.bin` | setup | The Whisper model, about 1.6 GB. |
| `transcripts.sqlite` | server and backup | The voice note transcript cache (mode 0600), so each note is transcribed once. |
| `draft.lock` | server | A lock file that stops two server processes using WhatsApp's window at once, for example from two client sessions. |
| `outbox.sqlite` | server | The send queue (mode 0600): messages waiting to be sent, and what became of each, kept 7 days after it finishes. See [the send queue](architecture.md#the-send-queue). |
| `send-queue.lock` | server | A lock file that lets one server process at a time work the send queue. |
| `drafts.sqlite`, `draft-queue.lock` | older server | Left by a drafting build, if you ran one. Never read; you can delete them once no such server runs. |
| `backup.sqlite` | backup | Your backup. See [the backup guide](backup.md#where-it-lives). |
| `backup.sqlite.lock` | backup | A lock file that stops two backups of the same file running at once. It sits beside the backup, wherever `--backup-file` puts it. |
| `no-backup-transcription` | setup `--no-backup-transcription`, or you | Optional. While it exists, the hourly job and any backup run without `--max-transcriptions` transcribe no voice notes. See [the backup guide](backup.md#voice-note-transcription). |
| `backup-photos` | setup `--backup-photos`, or you | Optional. While it exists, every backup run, the hourly job included, copies photos into the folder whose absolute path it holds. See [the backup guide](backup.md#photos). |
| `backup-snapshot.sqlite` | backup | A complete copy of the backup for off-site backup tools, replaced after each run that worked. It sits beside the backup, named after it, wherever `--backup-file` puts it. See [the backup guide](backup.md#what-the-backup-is-for). |
| `backup.log` | backup job | The hourly job's output. |
| `whatsapp-mcp-backup` | setup | The launcher the hourly job runs, which holds its Full Disk Access grant. |
| `bin/whatsapp-mcp` | `http install` | Only if you serve over HTTP: the copy the LaunchAgent runs, which holds its Full Disk Access and Accessibility grants. |
| `http-token` | `http install` or `serve --http` | Only if you serve over HTTP: the bearer token clients send (mode 0600). |
| `http-clients/<name>.sha256` | `http client add` | Only if other machines reach the server through a proxy: the SHA-256 of each one's token (mode 0600). |
| `serve.log` | the HTTP LaunchAgent | Only if you serve over HTTP: the server's log. |

Outside that directory, whatsapp-mcp changes only these files:

| File | Written by | What it is |
|---|---|---|
| `~/Library/LaunchAgents/com.swade1987.whatsapp-mcp.backup.plist` | setup | The hourly backup job. |
| `~/Library/LaunchAgents/com.mieubrisse.whatsapp-mcp.serve.plist` | `http install` | Only if you serve over HTTP: the job that runs the server. |
| `~/Library/Application Support/Claude/claude_desktop_config.json` and its `.bak` | setup | Claude Desktop's configuration and its backup copy. |
| `~/.cursor/mcp.json` and its `.bak` | setup | Cursor's configuration and its backup copy. |
| The photos folder, `~/Pictures/WhatsApp` by default | backup, only while `backup-photos` exists | Copies of your photos, one folder per chat. It is outside the state directory, and deleting the state directory does not delete it. See [the backup guide](backup.md#photos). |
| Claude Code's own configuration | `claude mcp add`, run by setup | Setup changes it only through the `claude` command, never by editing the file. |

WhatsApp's own files are only ever read, never written. [The safety model](safety.md#read-only-access-to-whatsapps-database) explains how.

Deleting `~/Library/Application Support/whatsapp-mcp` deletes your backup and every transcript with it, and cannot be undone. [The installation guide](installation.md#uninstall) removes everything in the right order.
