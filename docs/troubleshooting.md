Troubleshooting
===============

This page lists the errors whatsapp-mcp can show you, what each one means, and how to fix it. Every message below is quoted from the code. Parts in angle brackets, such as `<path>` or `<name>`, stand for values that change from case to case.

If your problem is not here, check [the limitations page](limitations.md), which lists what whatsapp-mcp cannot do by design, and [the FAQ](faq.md). If neither covers it, [collect the details below](#collecting-information-for-a-bug-report) and open a bug report.

Where errors appear
-------------------

- **Tool errors** (a message that can never be sent, a chat that cannot be found) come back to your AI assistant as the result of the tool call. Most clients show them in the conversation.
- **Local server errors** go to `~/Library/Application Support/whatsapp-mcp/server.log` (`serve.log` in the same folder for a server run by `whatsapp-mcp http install`), mostly as JSON lines. A server that stopped usually writes one with `"msg":"application error"`; one that refused to start because of its token file or its address writes a plain line starting `whatsapp-mcp serve:` instead. launchd starts it again, so the same line can repeat. Your client sees a server that is not running; see [The local server](#the-local-server).
- **Bridge errors** (`whatsapp-mcp connect`, which Claude Desktop and Cursor run) come back to your assistant as the error for the request that failed, and also go to the client's MCP server log. Each ends with a link to this page.
- **Startup errors**, with `--stdio`, stop `whatsapp-mcp serve` before your client can use it. The client then reports that the server failed to start or disconnected, and the reason is in the client's MCP server log as a JSON line with `"msg":"application error"`. Where that log lives depends on the client; see [the configuration guide](configuration.md).
- **Backup errors** go to `~/Library/Application Support/whatsapp-mcp/backup.log` and to the `backup_runs` table in the backup. See [the backup guide](backup.md#checking-it-is-working).

Installing
----------

### `go: go.mod requires go >= <version> (running go <older version>; GOTOOLCHAIN=local)`

This message comes from Go while `brew install` builds whatsapp-mcp, so it is not quoted from whatsapp-mcp's code.

**What it means:** Homebrew builds whatsapp-mcp from source with its own Go, and that Go is older than the version whatsapp-mcp's `go.mod` requires. `GOTOOLCHAIN=local` means the build uses that Go as it is and does not download a newer one. This happens when Homebrew has not updated itself since the newer Go arrived, for example because its automatic update is turned off with `HOMEBREW_NO_AUTO_UPDATE`.

**Fix:** update Homebrew, then install again:

```console
brew update
brew install swade1987/tap/whatsapp-mcp
```

Or turn Homebrew's automatic update back on (unset `HOMEBREW_NO_AUTO_UPDATE`) and install again.

Permissions
-----------

macOS grants Full Disk Access and the permission to send (System & App Protection Override on macOS 27.3 and later, Accessibility before) to the program responsible for whatsapp-mcp, and whatsapp-mcp runs with whatever that program holds. For the local server, that is the server launcher, `whatsapp-mcp-server`. With `--stdio`, it is the app that runs your MCP client: your terminal app for a command-line client such as Claude Code, or the client app itself for Claude Desktop or Cursor. For the hourly backup, it is the backup launcher. [The configuration guide](configuration.md#macos-permissions) has the details.

### A tool fails: Full Disk Access is missing for the server

```text
cannot read WhatsApp's data: macOS Full Disk Access is missing. Grant it to <home>/Library/Application Support/whatsapp-mcp/whatsapp-mcp-server in System Settings > Privacy & Security > Full Disk Access; the next tool call picks it up, with no restart: whatsapp database: open <home>/Library/Group Containers/group.net.whatsapp.WhatsApp.shared/ChatStorage.sqlite: operation not permitted
```

**What it means:** the local server is running, but its launcher does not have Full Disk Access, so macOS refuses to let it open WhatsApp's database. Every tool returns this error until it does. The server keeps running and tries again at each tool call.

**Fix:** grant Full Disk Access to the launcher at the path in the message: in System Settings > Privacy & Security > Full Disk Access, click **+**, press Command-Shift-G, paste the path and choose **Open**, then make sure its switch is on. If it is already listed, check that its switch is on. The next tool call picks the grant up, with no restart. If it does not, restart the server with `launchctl kickstart -k gui/$(id -u)/com.swade1987.whatsapp-mcp.server`.

A grant stops working when the launcher file is replaced, so if you deleted and recreated it, grant the new one and remove the old entry.

### The server does not start: "operation not permitted"

```text
whatsapp database: open <home>/Library/Group Containers/group.net.whatsapp.WhatsApp.shared/ChatStorage.sqlite: operation not permitted
```

This one happens with `--stdio`.

**What it means:** the app that runs your MCP client does not have Full Disk Access, so macOS refuses to let the server open WhatsApp's database. The server stops, and none of the tools work.

**Fix:** open System Settings > Privacy & Security > Full Disk Access, add the app that runs your MCP client (or switch it on if it is already listed), then quit and reopen that app so the grant takes effect.

### The server does not start: "no such file or directory"

```text
whatsapp database: open <home>/Library/Group Containers/group.net.whatsapp.WhatsApp.shared/ChatStorage.sqlite: no such file or directory
```

**What it means:** WhatsApp's database is not where the WhatsApp app for Mac keeps it. Usually the app is not installed, or it has never been opened and signed in on this Mac user account.

With the local server, the same message comes back from each tool call instead, and the server keeps running.

**Fix:** install the WhatsApp app for Mac, open it, sign in and let it load your chats, then restart your MCP client (with `--stdio`) or try the tool again. WhatsApp Web and other WhatsApp clients do not work; see [the limitations page](limitations.md#only-the-whatsapp-app-for-mac-not-whatsapp-web). If you pass `--container-dir` to `serve`, check that the path is right.

### Messages wait: the permission to send is missing

With the local server:

```text
waiting for WhatsApp: this server may not use <permission>: grant <permission> to <program> (System Settings > Privacy & Security > <permission>); the message waits until then. If it still waits, restart the server with `launchctl kickstart -k gui/<uid>/<job>`
```

With `--stdio`:

```text
waiting for WhatsApp: this server may not use <permission>: grant <permission> to the app that runs your MCP client (System Settings > Privacy & Security > <permission>) and restart it; the message waits until then
```

`<permission>` is System & App Protection Override on macOS 27.3 and later, and Accessibility before. If the server cannot read the macOS version, it reads "System & App Protection Override (called Accessibility before macOS 27.3)".

**What it means:** reading works, but macOS blocks the Accessibility calls that sending needs to find WhatsApp's message box and send button. Queued messages wait; nothing is lost. With the local server, the permission belongs to the program the message names, not to your client's app: the server launcher, or, for a server run by `whatsapp-mcp http install`, the `whatsapp-mcp` binary its job runs; with `--stdio`, it belongs to the app that runs your MCP client.

**Fix:** with the local server, in System Settings > Privacy & Security, open the pane the message names, click **+**, press Command-Shift-G, paste the path from the message and choose **Open**, then make sure its switch is on. The server needs no restart: it picks the grant up the next time it looks at the queue. If messages still wait, run the `launchctl kickstart` command from the message to restart the server.

With `--stdio`, add the app that runs your MCP client in the pane the message names, switch it on, then quit and reopen the app so it picks up the new grant.

If you cannot add whatsapp-mcp to the Accessibility pane, use System & App Protection Override: [the configuration guide](configuration.md#macos-permissions) explains which pane applies to your macOS version, including that macOS 27.0 to 27.2 may name it differently, which has not been checked.

### The backup fails: Full Disk Access

```text
cannot read WhatsApp's data: macOS Full Disk Access is missing. Grant it to <home>/Library/Application Support/whatsapp-mcp/whatsapp-mcp-backup (the hourly job) in System Settings > Privacy & Security > Full Disk Access, or run the backup from an app that has it: whatsapp database: open <home>/Library/Group Containers/group.net.whatsapp.WhatsApp.shared/ChatStorage.sqlite: operation not permitted
```

**What it means:** the hourly backup job's launcher has no Full Disk Access grant. A launchd job does not inherit your terminal's or MCP client's grant. A grant also stops working when the launcher file is rebuilt, moved or replaced.

**Fix:** grant Full Disk Access to the launcher at the path in the message, as described in [the backup guide](backup.md#granting-full-disk-access-to-the-launcher), then run the job once to check: `launchctl kickstart -k gui/$(id -u)/com.swade1987.whatsapp-mcp.backup` (or `make backup-now` from a clone of this repository).

The local server
----------------

These errors are about reaching the local server. Start with these two checks from [the installation guide](installation.md#check-that-it-works): `launchctl print gui/$(id -u)/com.swade1987.whatsapp-mcp.server` shows whether launchd is running it, and the end of `~/Library/Application Support/whatsapp-mcp/server.log` shows why it stopped, if it did.

They are written for the server `whatsapp-mcp setup` installs. If you run your own with `whatsapp-mcp http install`, do not run `whatsapp-mcp setup` where an entry or a message says to, because that installs a second server on the same address. Run `whatsapp-mcp http install` again instead, with the options you used before. Its job is `com.mieubrisse.whatsapp-mcp.serve` and its log `serve.log`; [Serving over HTTP](#serving-over-http) covers it.

### The server is not running

```text
the whatsapp-mcp server is not running at 127.0.0.1:47613. Start it with `launchctl kickstart -k gui/<uid>/com.swade1987.whatsapp-mcp.server`, or run `whatsapp-mcp setup` if it was never installed, then try again. See https://github.com/swade1987/whatsapp-mcp/blob/main/docs/troubleshooting.md#the-server-is-not-running
```

**What it means:** the bridge found nothing listening at the server's address. The server job was never installed, was removed (for example by `whatsapp-mcp setup --stdio`), or the server keeps stopping. Claude Code cannot connect either, for the same reason.

**Fix:** run the command in the message, which starts the server, or restarts it. If `launchctl` says it cannot find the service, run `whatsapp-mcp setup`. If the server starts and stops again, the last lines of `server.log` say why; the entries below cover the usual reasons. Then try the request again: the bridge needs no restart.

### No token

From the bridge:

```text
whatsapp-mcp could not read the HTTP token: open <home>/Library/Application Support/whatsapp-mcp/http-token: no such file or directory. Run `whatsapp-mcp setup` to create the token, then try again. See https://github.com/swade1987/whatsapp-mcp/blob/main/docs/troubleshooting.md#no-token
```

From `whatsapp-mcp headers`, which Claude Code runs:

```text
no HTTP token in <home>/Library/Application Support/whatsapp-mcp: run `whatsapp-mcp setup` to create one: open <home>/Library/Application Support/whatsapp-mcp/http-token: no such file or directory
```

**What it means:** the token file is missing, usually because setup has only ever run with `--stdio`, or has not run since the token or the state directory was deleted. Neither command creates a token.

**Fix:** run `whatsapp-mcp setup`. It creates the token and restarts the server, which reads it at startup.

### The token file is refused

The bridge, `whatsapp-mcp headers` and the server itself refuse a token file that something other than whatsapp-mcp may have written or read. The bridge's message starts `whatsapp-mcp could not read the HTTP token:` and ends with a link to this entry. The server writes the message to `server.log`, starting `whatsapp-mcp serve:`, and stops; launchd keeps restarting it, so clients find it not running until the file is fixed (see [The server keeps restarting](#the-server-keeps-restarting)). The message names the file and the reason, then says what to do:

| The message contains | Fix |
|---|---|
| ``can be read by other users (mode <mode>); run `whatsapp-mcp setup` to replace it with a new token`` | Run `whatsapp-mcp setup`. It replaces the token, because one that others could read may have been seen. |
| ``does not hold a whatsapp-mcp token; run `whatsapp-mcp setup` to replace it with a new token`` | Run `whatsapp-mcp setup`. |
| ``is not a regular file; remove it, then run `whatsapp-mcp setup` to make a new token`` | It is a link, folder or other special file. Look at what it is, remove it, then run setup. |
| ``is not owned by you; remove it, then run `whatsapp-mcp setup` to make a new token`` | Another user's file is in your state directory. Find out how it got there, remove it, then run setup. |

Setup leaves the last two alone, and reports `Token: failed` with the same message.

### The server refused the token

```text
the whatsapp-mcp server at 127.0.0.1:47613 refused this app's token. Run `whatsapp-mcp setup` to make the token and the server match, then try again. See https://github.com/swade1987/whatsapp-mcp/blob/main/docs/troubleshooting.md#the-server-refused-the-token
```

A request made by hand, such as the `curl` check in [the installation guide](installation.md#check-that-it-works), gets HTTP status 401 and `missing or wrong bearer token` instead.

**What it means:** the server answered, but not with the token in the file. The server reads the token only when it starts, so the file changed after the server started, or something other than your whatsapp-mcp server is listening on the port (see [The port is already in use](#the-port-is-already-in-use)). That includes another user's whatsapp-mcp server, when someone else logged in to this Mac uses the local server too; see [the limitations page](limitations.md#one-user-at-a-time-on-a-shared-mac).

**Fix:** run `whatsapp-mcp setup`, which restarts the server with the token in the file. If the error comes back, check the port.

### The port is already in use

In `server.log`:

```text
"msg":"application error","error":"listen on 127.0.0.1:47613: listen tcp 127.0.0.1:47613: bind: address already in use"
```

**What it means:** another program is listening on port 47613, so the server cannot start. launchd keeps trying. Depending on what the other program does, clients report that the server refused the token, or that whatsapp-mcp `could not reach its server`.

**Fix:** find the program:

```console
lsof -nP -iTCP:47613 -sTCP:LISTEN
```

If it is an earlier `whatsapp-mcp serve --http` you started yourself, stop it. Otherwise stop or reconfigure the other program. The server job always uses port 47613, so there is no setting to move it. Then start the server with `launchctl kickstart -k gui/$(id -u)/com.swade1987.whatsapp-mcp.server`. Until you do, any program listening on that port receives the token from your clients; see [the safety model](safety.md#the-local-server).

### The server keeps restarting

`server.log` repeats the same error, a new copy about every 10 seconds, and clients find the server not running.

**What it means:** the server stops at once each time it starts, for example because its token file is refused or the port is taken (the entries above). launchd starts it again after each stop, waiting about 10 seconds between starts, which is its default, so `server.log` keeps growing until the cause is fixed.

**Fix:** fix the cause the log names, then run `whatsapp-mcp setup`, which loads and restarts the server. If you cannot fix it straight away, stop launchd restarting it meanwhile:

```console
launchctl bootout gui/$(id -u)/com.swade1987.whatsapp-mcp.server
```

This stops the server until you next log in or run `whatsapp-mcp setup`. Your clients cannot use whatsapp-mcp meanwhile. You can then delete `~/Library/Application Support/whatsapp-mcp/server.log` to reclaim the space; launchd creates it again when the server next starts.

### `server.log` shows backups, not the server

`server.log` fills with the output of backup runs, such as `"msg":"backup complete"` or a backup error, a new run about every 10 seconds, and clients find the server not running.

**What it means:** the server launcher, `whatsapp-mcp-server`, is a copy of a backup launcher from before the local server existed. Such a launcher runs the backup whatever its file name, so launchd keeps starting backups instead of the server.

**Fix:** replace the launcher with one from your current install: delete `~/Library/Application Support/whatsapp-mcp/whatsapp-mcp-server`, run `whatsapp-mcp setup`, grant the new launcher both permissions as setup lists, and remove the old entry from the two settings panes. Setup keeps an existing launcher, so it must be deleted first.

### `whatsapp-mcp-server: target <path> not found. ...`

The full message, in `server.log`, ends with: ``Put whatsapp-mcp back at that path, or delete this launcher, run `whatsapp-mcp setup` again, and give the new launcher Full Disk Access, and System & App Protection Override (Accessibility before macOS 27.3).``

**What it means:** the server launcher could not find `whatsapp-mcp` at the path it was built with, usually because `whatsapp-mcp` was moved or installed somewhere else, for example after moving from `make install` to Homebrew. A message that starts `whatsapp-mcp-server: target not set` means the launcher was built without that path, for example with a plain `go build`.

**Fix:** put `whatsapp-mcp` back at that path. If it now lives somewhere else for good, replace the launcher: delete `~/Library/Application Support/whatsapp-mcp/whatsapp-mcp-server`, run `whatsapp-mcp setup`, grant the new launcher both permissions, and remove the old entries from the two settings panes. Setup keeps an existing launcher, so it must be deleted first. The backup launcher needs the same; see [Backup job](#backup-job).

### Claude Code cannot connect after whatsapp-mcp moved

`/mcp` in Claude Code shows `whatsapp` failing to connect, and the server itself is running.

**What it means:** Claude Code's entry runs `whatsapp-mcp headers` from the path whatsapp-mcp had when setup added it, and nothing is there any more.

**Fix:** run `whatsapp-mcp setup` from the install you use now, then start a new Claude Code session. Setup reads the old path from Claude Code's configuration file and, when it differs, adds the entry again and reports `Claude Code: updated` ([how setup checks it](configuration.md#claude-code)). If it reports `Claude Code: failed:` because the entry has settings that may hold a secret, follow [Setup left Claude Code's entry alone because it may hold a secret](#setup-left-claude-codes-entry-alone-because-it-may-hold-a-secret).

If setup still says `Claude Code: unchanged`, it could not read the path: for example, the file is not where setup looks, or the `headersHelper` was written by hand in another form. Remove the entry and let setup add it again with the current path:

```console
claude mcp remove whatsapp -s user
whatsapp-mcp setup
```

Setup adds only the URL and `headersHelper`, so any other settings the old entry had are lost. If you added settings of your own, such as `headers` or `timeout`, copy the `whatsapp` entry from Claude Code's configuration file first, and add them back afterwards as in [Setup left Claude Code's entry alone because it may hold a secret](#setup-left-claude-codes-entry-alone-because-it-may-hold-a-secret).

Then start a new Claude Code session.

### Setup left Claude Code's entry alone because it may hold a secret

Setup says one of:

- `Claude Code: failed: the whatsapp server registered with Claude Code gets its token from "<old path>", not from this whatsapp-mcp ("<path>"), but setup left it alone because it also sets <settings>, which may hold a secret, ...`
- With `--stdio`: `Claude Code: failed: the whatsapp server registered with Claude Code runs "<old path>", not this whatsapp-mcp ("<path>"), but setup left it alone because it also sets the environment variables <names>, which may hold a secret, ...`
- With `--stdio`: `Claude Code: failed: the whatsapp server registered with Claude Code runs this whatsapp-mcp ("<path>") without the argument "serve", but setup left it alone because it also sets the environment variables <names>, which may hold a secret, ...`

**What it means:** whatsapp-mcp moved, so Claude Code's entry runs the old path (or, with `--stdio`, the entry runs this whatsapp-mcp without `serve`), and the entry has settings setup does not write: `headers` or `env`, for example, or with `--stdio` any environment variable. Setup would have to pass them to `claude` on its command line to keep them, and other users of the Mac can see a command line while it runs, so it changed nothing. With `--stdio`, the one exception is an entry whose only variable is `PATH`, set as in [Setting PATH and other environment variables](configuration.md#setting-path-and-other-environment-variables): `PATH` is not a secret, so setup updates that entry and keeps it. A local-server entry with `env`, `PATH` included, is still left alone. Setup names the settings but never prints their values. (With `--stdio`, setup reads the variables from `claude mcp get`, which hides some values, showing `[REDACTED]`, so setup could not copy those anyway.)

**Fix:** update the entry yourself.

1. Open the configuration file the message names (`~/.claude.json`, or `.claude.json` in the folder `CLAUDE_CONFIG_DIR` names). Under `mcpServers`, copy the value of `whatsapp`: everything from its `{` to the matching `}`.
2. In the copy, change the path to the one the message gives. For the local server, replace the `headersHelper` line with the one in the message, such as `"headersHelper": "'/opt/homebrew/bin/whatsapp-mcp' headers"`. With `--stdio`, change `"command"` to the new path, such as `"command": "/opt/homebrew/bin/whatsapp-mcp"`, and keep `args` and `env` as they are. If the message says the entry runs this whatsapp-mcp without `serve`, set `"args"` to `["serve"]` instead of changing `"command"`.
3. Remove the old entry and add the edited one, pasting your copy between the two `EOF` lines. The entry may contain single quotes, so it is passed this way rather than in quotes on the command line:

   ```console
   claude mcp remove whatsapp -s user
   claude mcp add-json --scope user whatsapp "$(cat <<'EOF'
   {"type": "http", "url": "http://127.0.0.1:47613/mcp", "headersHelper": "'/opt/homebrew/bin/whatsapp-mcp' headers", "headers": {"X-Example": "your value"}}
   EOF
   )"
   ```

   With `--stdio`, the copy looks like `{"type": "stdio", "command": "/opt/homebrew/bin/whatsapp-mcp", "args": ["serve"], "env": {"PATH": "/opt/homebrew/bin:/usr/bin:/bin", "MY_SETTING": "your value"}}`.

   Your settings are on `claude`'s command line while this runs, as with any `claude mcp add` command.
4. Run `whatsapp-mcp setup` again (with `--stdio` if you use it). It reports `Claude Code: unchanged`. Start a new Claude Code session.

### Setup cannot install the server

When setup cannot set up the server, because of any message below except the restart message and the `Claude Code: failed` messages, or because of `Token: failed` (see [The token file is refused](#the-token-file-is-refused)), it also leaves your clients as they were and says so under **MCP clients**:

```text
Left each client as it was, because the local server could not be set up (see Local server above). Fix that and run setup again, or run setup with --stdio to have each client run whatsapp-mcp itself.
```

A client that ran whatsapp-mcp itself keeps doing so, so nothing that worked stops working. Fix the cause and run setup again to switch your clients to the server.

| Message | Fix |
|---|---|
| `Server: failed: the launcher whatsapp-mcp-backup, which the server job runs, was not found next to <path>. ...` | The install has no launcher, for example a binary copied by hand. Install with Homebrew, or with `make install` from a clone, then run setup again. Or run setup with `--stdio`. |
| ``Server: failed: launchctl bootstrap <plist> failed twice: ...; the launcher and job file were removed so nothing is half-installed, run setup again`` | launchd would not load the job. Run setup again; if it fails the same way, the text after `failed twice:` says why. |
| ``Server: failed: launchctl bootstrap <plist> failed twice: ...; the job is installed and will start at your next login, or load it now with `launchctl bootstrap gui/<uid> '<plist>'` `` | Run the command in the message, or log out and in. Your existing launcher was kept, with its permissions. |
| ``Server: failed: the server job is installed but restarting it failed: ...; restart it with `launchctl kickstart -k gui/<uid>/com.swade1987.whatsapp-mcp.server` `` | The line above it says the launcher was installed or kept and `it has not been restarted (see below)`. The job is installed, so setup still sets up your clients. Run that command. The permission steps are still listed. |
| `Claude Code: failed: the whatsapp server registered with Claude Code gets its token from "<old path>", not from this whatsapp-mcp ("<path>"), but setup left it alone because it also sets <settings>, which may hold a secret, ...` | whatsapp-mcp moved, and the entry has settings setup will not put on a command line. Follow [Setup left Claude Code's entry alone because it may hold a secret](#setup-left-claude-codes-entry-alone-because-it-may-hold-a-secret). |
| `Claude Code: failed: the whatsapp server registered with Claude Code runs "<old path>", not this whatsapp-mcp ("<path>"), but setup left it alone because it also sets the environment variables <names>, which may hold a secret, ...` | With `--stdio`: whatsapp-mcp moved, and the entry has environment variables setup will not put on a command line. Follow [Setup left Claude Code's entry alone because it may hold a secret](#setup-left-claude-codes-entry-alone-because-it-may-hold-a-secret). |
| `Claude Code: failed: the whatsapp server registered with Claude Code runs this whatsapp-mcp ("<path>") without the argument "serve", but setup left it alone because it also sets the environment variables <names>, which may hold a secret, ...` | With `--stdio`: the entry runs the current whatsapp-mcp with no arguments, and has environment variables setup will not put on a command line. Follow [Setup left Claude Code's entry alone because it may hold a secret](#setup-left-claude-codes-entry-alone-because-it-may-hold-a-secret), setting `"args"` to `["serve"]`. |
| `Claude Code: failed: the whatsapp server registered with Claude Code runs "<old path>" with arguments "serve ...", so setup left it alone rather than guess where one argument ends and the next begins. ...` | With `--stdio`: whatsapp-mcp moved, and the entry passes arguments after `serve`, which setup cannot rebuild exactly. Run the two commands the message gives, appending your arguments to the second as it says. |
| `Claude Code: failed: the whatsapp server registered with Claude Code ... so setup left it alone. ...` | Your Claude Code entry has arguments or environment variables that switching would lose. Run `claude mcp remove whatsapp -s user` and setup again to use the local server, or run setup with `--stdio` to keep it. If the entry runs an old path and sets variables other than `PATH`, setup with `--stdio` leaves it alone too; follow [Setup left Claude Code's entry alone because it may hold a secret](#setup-left-claude-codes-entry-alone-because-it-may-hold-a-secret). |

Voice notes
-----------

`read_chat` returns a `transcript_status` for each voice note it could not transcribe. Two of the values are not errors:

- `pending`: `read_chat` transcribes at most five new voice notes per call. Read the chat again to continue.
- `not_downloaded`: WhatsApp has not downloaded the audio to your Mac. Play the voice note in WhatsApp, then read the chat again.

The rest start with `unavailable:` and give a reason.

### "unavailable: ffmpeg not found" or "unavailable: whisper-cli not found"

**What it means:** the server could not find `ffmpeg` or `whisper-cli` on the `PATH` it was started with. The tools may not be installed, or your MCP client may start the server with a shorter `PATH` than your terminal has. Apps opened from the Dock or Finder often do not include Homebrew's `/opt/homebrew/bin`.

**Fix:** install the tools with `brew install ffmpeg whisper.cpp`. The local server looks in `/opt/homebrew/bin`, `/usr/local/bin`, `/usr/bin` and `/bin`, so tools installed with Homebrew are found. With `--stdio`, if they are installed and the error persists, set `PATH` for the server in your client's configuration so it includes the directory `which ffmpeg` prints; see [the configuration guide](configuration.md#setting-path-and-other-environment-variables). Then restart the client.

### "unavailable: whisper model not found at \<path\>"

**What it means:** the Whisper model file is missing from `~/Library/Application Support/whatsapp-mcp/models/ggml-large-v3-turbo.bin`.

**Fix:** download it with `whatsapp-mcp setup --skip-clients --skip-backup`, which checks the file's size and SHA-256. The model is about 1.6 GB. The download goes to a `.part` file and is renamed only when it completes, so an interrupted download leaves no broken model behind; run it again to retry.

### "unavailable: ffmpeg: ...", "unavailable: whisper-cli: ..." or "unavailable: whisper-cli produced no text"

**What it means:** the tools were found and ran, but one of them failed on this voice note. The text after `ffmpeg:` or `whisper-cli:` is usually `exit status <n>:` followed by the end of that tool's own error output. "produced no text" means Whisper finished but heard no speech.

**Fix:** a failure on one voice note does not affect the others. If every voice note fails the same way, run the tool from a terminal to see its full error (`ffmpeg -version`, `whisper-cli --help`), and reinstall it with Homebrew if it does not start.

Reading
-------

These errors go to your AI assistant, which normally corrects the call itself.

| Message | What it means |
|---|---|
| `no chat with id <id>` | No chat has that id. The assistant should look it up with `list_chats` or `find_contact`. |
| `no chat matches "<name>"` | No chat name or phone number contains that text. |
| `<n> chats match "<name>"; call again with chat_id set to one of:` | The name is ambiguous. The message lists each matching chat's id; the assistant picks one. |
| `give chat_id or name` | `read_chat` was called with neither. |
| `text must not be empty` | `search_messages` was called with no search text. |
| `query must not be empty` | `find_contact` was called with no query. |
| `before must be an RFC 3339 time such as 2026-12-08T09:30:00Z: ...` | The `before` or `after` time could not be read. |

### The result has a warning that WhatsApp is not running

**What it means:** `list_chats`, `read_chat` and `search_messages` answered from the copy of your chats on this Mac, and nothing has been added to that copy since WhatsApp was closed. The warning gives the time of the newest message in any chat.

**Fix:** open the WhatsApp app for Mac, give it a moment to fetch new messages, and ask again. See [the limitations page](limitations.md#nothing-new-arrives-while-whatsapp-is-closed).

### Other reading errors

Any other error that names a database table or column usually means a WhatsApp update changed its database layout. Reading cannot work around that, and it needs a fix in whatsapp-mcp; see [the limitations page](limitations.md#a-whatsapp-update-can-break-reading) and open a bug report.

Sending
-------

`send_message` only queues: it fails at once only when the message can never be sent. Everything else shows up later, as a message's `state` and `reason` in `message_status` or `list_messages`. Queued is normal; the server sends one message at a time, and waits while you are typing in WhatsApp. The messages are written for your AI assistant, so they call you "the user". The reasons behind each rule are in [the safety model](safety.md#how-a-message-is-sent).

### `send_message`, `update_message` or `cancel_message` fails

| Message | What to do |
|---|---|
| `nothing to send: the text is empty` | The assistant sent no text. Ask again. To withdraw a message, the assistant uses `cancel_message`. |
| `no chat has id <id>; find the chat id with list_chats or find_contact` | The assistant used a wrong id. It should look the chat up again. |
| `chat <id> is not a chat the user can type into (it is a <type> session, which WhatsApp's chat list does not show); ...` | Status updates and broadcast lists cannot be sent to. The assistant should find the person's own chat. |
| `chat <id> has no name, so its title cannot be confirmed in WhatsApp; the user must send this one themselves` | Send it yourself. See [the limitations page](limitations.md#chats-with-no-name-are-refused). |
| `chats <id>, <id> are all named "<name>", so WhatsApp's title cannot tell them apart; refusing rather than guessing. ...` | Rename one of the chats in WhatsApp, or send it yourself. |
| `message <id> is being sent now, so it can no longer be changed` (or `canceled`) | Sending has started; it cannot be stopped. Check it with `message_status`. |
| `message <id> is <state>, so it can no longer be changed ...` | It has finished. Queue a new message if one is still wanted. |
| `no message has id <id>; ...` | A wrong id, or a message that finished over 7 days ago and was deleted. |

### A message stays queued

| `reason` | What to do |
|---|---|
| `queued; the server sends it as soon as it safely can` | Nothing: the worker has not looked at it yet. |
| `waiting because the user is, or just was, using WhatsApp; ...` | Nothing: with WhatsApp in front, it is sent once the open chat's message box is empty and you have not used the keyboard or mouse for 3 seconds (10 for another chat); otherwise once WhatsApp has been in the background for 10 seconds. See [the limitations page](limitations.md#not-while-you-are-typing-in-whatsapp). If it stays this way whatever app is in front, macOS may not be saying which app is: whatsapp-mcp then assumes it may be WhatsApp. Before this was fixed, macOS 26 always looked like this, because `lsappinfo` there prints the bundle id in a form whatsapp-mcp did not recognize; update whatsapp-mcp. |
| `waiting because this chat's message box or saved draft holds text that may be the user's; ...` | Send or clear the text in that chat in WhatsApp. If the chat's saved draft cannot be read, or changes between two reads, it is treated the same way. Messages to other chats go ahead meanwhile. |
| `waiting: the message box of the chat open in WhatsApp has text, which may be the user's, ...` | The part in brackets says why the server will not switch away from it. Usually WhatsApp has not saved the text as that chat's draft yet: nothing to do if it does, since the server then switches away and leaves the text there; otherwise send or clear it, or open another chat. If it says switching away is off because an earlier switch changed a chat's saved draft, check that chat's text, then restart the server, and please open a bug report. Every message waits until then. See [the safety model](safety.md#leaving-text-in-another-chat). |
| `waiting: WhatsApp is the frontmost app and the message box of the open chat has text; ...` | Send or clear that text. Or leave it and switch to another app: messages to other chats then go out once WhatsApp has saved the text as that chat's draft, and messages to that chat still wait. Every message waits until then, and your text is not touched. |
| `waiting because WhatsApp is in front and this message's chat, or the one the user is reading, is not on screen in the chat list; ...` | Nothing: it is sent when both chats show in the chat list, or once WhatsApp is in the background. If the chat you are reading shares its name with another, or is one the server does not list, such as a channel, the server could not find its way back to it, so the message waits for the background. Messages to other chats go ahead meanwhile. |
| `waiting because WhatsApp is in front and an app is using the microphone, ...` | Nothing: it is sent when the recording or the call ends, or once WhatsApp is in the background. macOS before 14.2 does not say whether an app is recording, so there every message waits for the background. |
| `waiting for WhatsApp to be in the background, because earlier tries with WhatsApp in front were interrupted ...` | Switch to another app for 10 seconds. Messages to other chats go ahead meanwhile. |
| `waiting for WhatsApp: WhatsApp is the frontmost app and the open chat shows no message box ...` | Finish the voice note, or open another chat, or switch to another app. Every message waits until then. |
| `waiting for WhatsApp: WhatsApp is the frontmost app and the open chat's title cannot be read` | Nothing: usually WhatsApp was redrawing its window. If it stays, open another chat, or switch to another app. |
| `waiting for an earlier message to this chat to be sent` | Nothing: messages to one chat go in order. Look at the earlier one's reason. |
| `waiting for another send to finish` | Nothing: another server process is using WhatsApp's window. |
| `waiting so that sends are at least 5s apart` | Nothing: pacing. |
| `waiting: 30 messages were sent in the last hour, the most allowed; ...` | Nothing: it goes out when the hour's oldest send is an hour old. |
| `waiting for WhatsApp: WhatsApp is not running; ...` | Open the WhatsApp app for Mac. |
| `waiting for WhatsApp: WhatsApp has no window open: ...` | Open a WhatsApp window (Window menu, or its Dock icon). It can stay behind other windows. |
| `waiting for WhatsApp: WhatsApp isn't showing its chat list (it may be locked or on another screen); ...` | Unlock WhatsApp if you use Lock App, and go back to the main chat list. |
| `waiting for WhatsApp: this server may not use <permission>: ...` | Grant the permission the message names to the program it names. See [Messages wait: the permission to send is missing](#messages-wait-the-permission-to-send-is-missing). |
| `waiting for WhatsApp: WhatsApp's window closed while sending ...` | Open a WhatsApp window. |
| `try <n> of 3 failed, and it is tried again: ...` | WhatsApp did not cooperate on one try, for example it did not open the chat in time. Nothing was pressed. If the text had to be taken back out, the next try may put it in another way. After three tries it fails with the reason. |
| `queued` for a long time with no reason that applies | Check that a server is running: the queue is worked by the `serve` process. Over stdio, that means an open MCP client session. |

### A message is sending, unconfirmed or expired

| State | What to do |
|---|---|
| `sending` | Nothing: it is being sent, or the send button was pressed and the server is looking for the message in WhatsApp's database. It ends `sent` or `unconfirmed` within about a minute. |
| `unconfirmed` | The send button was pressed, or the text left the message box before the server pressed it (you may have sent or deleted it), but the message did not appear in WhatsApp's database within 60 seconds. Check the chat: it may have gone out, or its text may still be in the message box. It is never sent again. |
| `sending`, reason starting `pressing WhatsApp's send button in chat "<name>" returned an error ...` | The press failed part-way, so the message may have gone. It is confirmed like any other and never pressed again. |
| `expired` | It was not sent within 24 hours of being queued, usually because a message box held text all that time. Queue it again if it is still wanted. |

### A message failed

| `reason` | What to do |
|---|---|
| `a server stopped while sending this message, before pressing send, so its text may be in the chat's message box: ...` | Check the chat. If the text is in its box, send or clear it yourself. |
| `gave up after 3 tries: WhatsApp's send button did not show as one pressable button ...`, or `... WhatsApp's send button, seen a moment before, was not found ... when pressing ...` | Nothing was pressed. The reason ends by saying whether the text was taken back out of the box (it normally was). The part in brackets says what was found instead of the button. If every message fails this way, an update may have changed the button; see [the safety model](safety.md#the-send-button) and open a bug report with the full reason and the `send button not found` lines from the server's log, which are built to hold no names or message text (they do hold the chat's id in your own database; read them before you post them). Otherwise queue the message again. |
| `... The text was set, but chat "<name>" could not be confirmed open to remove it ...` | Another chat was opened, or WhatsApp's window changed, while the text was in the box. Check that chat, and the one you switched to, and clear the text if it is there. |
| `... The text was set in chat "<name>"'s message box and <why>, so it may still be there: ask the user to check the chat. ...` | A check failed after the text was set, and the server could not make sure the text was gone: the box held something else, so it was left alone, or WhatsApp still showed its send button after the box was emptied. Check the chat, and clear the text if it is there or comes back. |
| `... A link carrying the text was opened for chat "<name>" and the text had not shown in its message box when this try ended, so it may still appear there: ask the user to check the chat. ...` | On the third try the server had WhatsApp fill its own message box, and the text had not shown when it gave up. Check the chat, and clear the text if it is there. |
| `chat "<name>" is not visible in WhatsApp's chat list, even after scrolling it; ...` | Groups, and chats WhatsApp has no phone number for, can only be opened from rows on screen. The server scrolls the chat list to look for the row, but gives up at the end of the list or after 1,500 scrolls (about 3,000 rows). Open or pin the chat, then queue the message again. See [the limitations page](limitations.md#chats-far-down-the-chat-list). |
| `more than one visible chat in WhatsApp's list is named "<name>"; refusing rather than guessing. ...` | Two rows on screen have the same name. Send it yourself, or rename one. |
| `chat "<name>" is archived and WhatsApp's Archived entry is not visible; ...` | Scroll to the Archived entry at the top of the chat list, or unarchive the chat, then queue it again. See [the limitations page](limitations.md#archived-chats-need-whatsapp-in-english) if WhatsApp is not in English. |
| `gave up after 3 tries: WhatsApp did not open chat "<name>" within 5s ...` | WhatsApp did not show the chat in time, three times. Open the chat yourself, then queue the message again. |
| `gave up after 3 tries: WhatsApp switched from chat "<name>" to another chat while sending` | Something changed the open chat mid-send. Nothing was pressed. Queue it again. |
| `gave up after 3 tries: WhatsApp's window changed while sending (could not <step>)` | WhatsApp redrew its window during a step. Queue it again. |
| `gave up after 3 tries: could not <step>: an element WhatsApp normally shows is missing (<element>)` | First make sure WhatsApp shows its chat list and a chat. If it does and the error persists, a WhatsApp update has probably renamed part of its window; see [the limitations page](limitations.md#a-whatsapp-update-can-break-sending) and open a bug report with the full message. |

### Other

| What you see | What to do |
|---|---|
| WhatsApp is left showing the Archived list after a send | The server goes back to the main chat list only when it can find the Archived list's Back button. Press Back yourself. See [the limitations page](limitations.md#going-back-from-the-archived-list-is-best-effort). |

Backup job
----------

Start with `launchctl print gui/$(id -u)/com.swade1987.whatsapp-mcp.backup` and the end of `backup.log`, as described in [the backup guide](backup.md#checking-it-is-working).

### `Could not find service "com.swade1987.whatsapp-mcp.backup"`

**What it means:** `launchctl print` cannot find the job, so it is not loaded. It was never installed, or it was unloaded with `launchctl bootout`.

**Fix:** run `whatsapp-mcp setup --skip-model --skip-clients`. See [the backup guide](backup.md#setting-up-the-hourly-job).

### `403 proxied requests are refused on this port; point the proxy at --proxy-http`

A reverse proxy forwards to the server's main port. Point it at the proxy port instead, for example `tailscale serve --bg --https=47614 http://127.0.0.1:47614`, and turn the old route off (`tailscale serve --https=<its port> off`).

### `cannot read WhatsApp's data: macOS Full Disk Access is missing. ...`

See [The backup fails: Full Disk Access](#the-backup-fails-full-disk-access) above. If the backup runs inside an HTTP server (`--backup-every`), the message names that server's binary instead of the launcher, and the grant goes to it.

### `whatsapp-mcp-backup: target <path> not found. ...`

**What it means:** the launcher could not find `whatsapp-mcp` at the path it was built with, usually because `whatsapp-mcp` was moved, deleted or installed somewhere else, for example after moving from `make install` to Homebrew.

**Fix:** put `whatsapp-mcp` back at that path (`make install` puts it in your Go bin directory). If it now lives somewhere else for good, replace the launcher: delete it, run `whatsapp-mcp setup --skip-model --skip-clients`, and grant Full Disk Access to the new one, as described in [the backup guide](backup.md#the-launcher-and-full-disk-access). Setup keeps an existing launcher, so it must be deleted first.

### `whatsapp-mcp-backup: target not set: ...`

**What it means:** the launcher was built without the path of `whatsapp-mcp`, for example with a plain `go build` instead of `make install`.

**Fix:** delete the launcher, run `whatsapp-mcp setup --skip-model --skip-clients`, and grant Full Disk Access to the new launcher.

### `open WhatsApp's data: whatsapp database: open <path>: no such file or directory`

**What it means:** WhatsApp's database is not where the backup looked. See [The server does not start: "no such file or directory"](#the-server-does-not-start-no-such-file-or-directory).

### `whatsapp-mcp backup: another backup is running (it holds <path>), so this run did nothing`

**What it means:** a backup of the same file was already running, for example the hourly job while you ran one by hand. Only one runs at a time, and this one stopped without changing anything.

**Fix:** nothing, unless it keeps happening. Let the running backup finish, then run yours again if you still need it. If no backup is running and you still see this, another process holds the lock: `lsof <path>` lists the processes that have the file open.

### `record backup run: database is locked (5) (SQLITE_BUSY)`

This line in `backup.log`, or a `failed` row in `backup_runs` whose error says `database is locked`, means the same thing.

**What it means:** another program held a lock on `backup.sqlite` for more than 30 seconds, so the run gave up without changing the backed-up chats and messages. The cause is a long-running query, or a transaction left open in a SQLite client (some graphical clients keep one open). An idle `sqlite3` session does not cause this. The next hourly run tries again.

**Fix:** let the query finish, or commit or roll back the open transaction and close the client. See [the backup guide](backup.md#reading-it).

### `attempt to write a readonly database (8)` from a `sqlite3 -readonly` query

**What it means:** a backup run was killed part-way through a write, so `backup.sqlite` has an unfinished change that only a read-write open can roll back. Everything backed up before that run is intact.

**Fix:** let a backup run once, then query again. The next run rolls the change back before it starts. Any of these works: `launchctl kickstart -k gui/$(id -u)/com.swade1987.whatsapp-mcp.backup`, `make backup-now` from a clone of this repository, running `whatsapp-mcp backup` once, or waiting for the next hourly run.

### `"msg":"backup: transcription unavailable"`

**What it means:** this is a warning. The messages were backed up, but voice notes could not be transcribed. The `reason` field says why, with the same wording as the [voice note errors](#voice-notes) above.

**Fix:** as for the matching voice note error. If you removed the model on purpose to stop the hourly job transcribing, run `whatsapp-mcp setup --skip-clients --skip-backup --no-backup-transcription` instead. It downloads the model again for the MCP server, and backups then skip transcription without this warning. See [the backup guide](backup.md#voice-note-transcription).

### `"msg":"backup: snapshot failed"`

**What it means:** this is a warning. The run worked and its copy is saved in `backup.sqlite`, but `backup-snapshot.sqlite` could not be replaced, so it still holds the previous run's copy. The `error` field says why. A run stopped with Ctrl-C or SIGTERM while writing the snapshot logs this too, for example with `context canceled`; that needs no fix.

**Fix:** check the `error` field. The snapshot needs as much free disk space again as the backup, so a full disk is one likely cause; free some space. The next run that works writes a new snapshot. See [the backup guide](backup.md#what-the-backup-is-for).

### `"msg":"backup: photos setting unreadable, copying no photos this run"`

**What it means:** this is a warning. The messages were backed up, but no photos were copied, because the `backup-photos` file in the state directory, which holds the photos folder's path, is empty, does not hold an absolute path, or cannot be read. The `error` field says which. A setup run without `--backup-photos` or `--no-backup-photos` reports the same problem, in a line that starts `Backup photos: failed`.

**Fix:** run setup again to rewrite the file, with `--photos-dir` if you use a folder other than `~/Pictures/WhatsApp`:

```console
whatsapp-mcp setup --skip-model --skip-clients --skip-backup --backup-photos
```

To stop copying photos instead, run this, without `--photos-dir`:

```console
whatsapp-mcp setup --skip-model --skip-clients --skip-backup --no-backup-photos
```

See [the backup guide](backup.md#photos).

### `"msg":"backup: photos folder missing; no photos copied this run"`

**What it means:** this is a warning. The messages were backed up, but neither the photos folder nor the folder it goes in exists, so the backup copied no photos. The usual reason is a folder on an external or network drive that is not connected. A run creates a missing photos folder only when the folder it goes in exists, so a drive mounted under `/Volumes` that is not connected gets nothing; this has not yet been checked on a Mac with a real drive. The `fix` field repeats what to do. Nothing is lost: the photos are copied on the first run after the folder is back.

**Fix:** if the folder is on a drive, connect the drive. Otherwise, run setup again to create the folder, with `--photos-dir` if you use a folder other than `~/Pictures/WhatsApp`:

```console
whatsapp-mcp setup --skip-model --skip-clients --skip-backup --backup-photos
```

Photos already copied into the deleted folder are not copied again unless you ask for that, as described in [Copy photos again](backup.md#copy-photos-again).

### `"msg":"backup: photos folder unavailable; no photos copied this run"`

**What it means:** this is a warning. The messages were backed up, but the backup could not open the photos folder, or found a file where the folder should be, so it copied no photos. The `cause` field says why. Nothing is lost: the photos are copied on the first run after the folder is available again.

With a drive that is not connected, this is the warning you see in two cases, rather than `photos folder missing`:

- `--photos-dir` is the drive itself, such as `/Volumes/Photos`. The run tries to create it in `/Volumes`, which only macOS can write to, so the `cause` is `permission denied`.
- The photos folder is a symlink to a folder on the drive. While the drive is not connected the symlink points at nothing, and the run cannot create a folder in its place, so the `cause` is `file exists`.

Neither has yet been checked with a real drive unplugged.

**Fix:** if the folder is on a drive, connect it; the photos are copied on the next run. To stop seeing this whenever the drive is unplugged, point `--photos-dir` at a folder inside the drive, as described in [choosing a folder inside the drive](backup.md#photos). Otherwise, check that you can open the folder yourself, and that it is a folder. To use another folder, run setup with `--backup-photos --photos-dir <folder>`, as described in [the backup guide](backup.md#photos).

### `Backup photos: failed: create the photos folder: ...` from setup

**What it means:** setup could not create the photos folder, so it left photo copying as it was. The text after `create the photos folder:` says why. The usual reason is a folder on a drive that is not connected, whose path then cannot be created. A message that the photos folder `is a file, not a folder` means `--photos-dir` names a file, and `is a symlink to something that does not exist` means it names a symlink whose target is gone.

**Fix:** connect the drive and run setup again, or remove the file or symlink, or choose another folder with `--photos-dir`, as described in [the backup guide](backup.md#photos).

### `"msg":"backup: could not make the photos folder private"`

**What it means:** this is a warning. The backup could not set the photos folder so that only your user can open it (mode 0700), for example because it is on a network share or a drive that does not support that. The `cause` field says why. Copying carries on, but other users of this Mac, or of the share, may be able to open your photos.

**Fix:** if that matters to you, choose a folder on your Mac's own disk with `--backup-photos --photos-dir <folder>`, as described in [the backup guide](backup.md#photos).

### `"msg":"backup: copy photo"` and other warnings about one photo

The others are `backup: create photo folder`, `backup: record photo copy`, `backup: set photo time` and `backup: list photos to copy`.

**What it means:** this is a warning, and nothing is lost. The messages were backed up, and so were the other photos. The `message_id` field says which photo, as a row in the backup's `messages` table, and `cause` or `error` gives the reason. A photo that was not copied or not recorded is tried again on the next run. After `backup: set photo time`, the photo was copied but its modified time was not set to the time it was sent, so it may sort out of order in Finder; it is not retried. `backup: list photos to copy` means the run could not list the photos to copy, so it copied none, and the next run tries again.

**Fix:** usually nothing. If the same photo fails on every run, check the `cause`: a full disk or a folder you cannot write to are the likely reasons. See [the backup guide](backup.md#photos).

### Photos are not appearing in the folder

Check these in order:

- **Copying is on.** Run `whatsapp-mcp setup --skip-model --skip-clients --skip-backup`. Its output says whether backups copy photos and to which folder. If it says they do not, turn copying on as described in [the backup guide](backup.md#photos). If it says the folder `does not exist`, connect the drive it is on, or run setup with `--backup-photos` and your `--photos-dir` to create it.
- **A backup has run since you turned it on.** Look for `photos_copied` on the latest `"msg":"backup complete"` line in `backup.log`, as described in [Check photos are being copied](backup.md#check-photos-are-being-copied).
- **WhatsApp has downloaded the photo.** Only photos on this Mac can be copied. Open the photo in WhatsApp once to download it; the next backup copies it.
- **You did not delete or move it from the folder.** Each photo is copied once. A photo you deleted or moved out of the folder is not copied again unless you [copy photos again](backup.md#copy-photos-again).
- **The drive is connected**, if the folder is on an external or network drive. See [the missing folder warning](#msgbackup-photos-folder-missing-no-photos-copied-this-run) above.
- **You are looking in the right folder.** Photos go to a folder named after the chat, and a chat that was renamed gets a new folder for photos copied after the rename. If you changed `--photos-dir`, photos copied before the change are still in the old folder.

Other errors
------------

Rarer errors, from sending, reading or the backup, name the step that failed and the underlying reason, for example `could not read the chat list: ...; try again`. Try once more. If the same error comes back, open a bug report with the full message.

Serving over HTTP
-----------------

These apply only if you [serve over HTTP from a LaunchAgent](configuration.md#serving-over-http-from-a-launchagent). The server's log is `~/Library/Application Support/whatsapp-mcp/serve.log`, and `launchctl print gui/$(id -u)/com.mieubrisse.whatsapp-mcp.serve` shows whether the job is running.

### `401 missing or wrong bearer token`

The request had no `Authorization: Bearer <token>` header, or the wrong token. Check that the client is registered with the `headersHelper` from `whatsapp-mcp http install`, and that `whatsapp-mcp http headers` prints a header. If you deleted `http-token`, the server made a new one when it next started; a client that cached the old header must reconnect (in Claude Code, `/mcp`).

On the proxy port (`--proxy-http`), the server takes only a client token, never its own, and on its main port only its own token. Check that the proxy forwards to the proxy port, that the client is recorded (`whatsapp-mcp http client list`), and that the token it sends is the one you piped into `http client add`. The log warns `skipped an HTTP client token` when a client's file is not private to your user or does not hold a hash; run `http client add` for that client again. It warns `refused the HTTP client tokens` when the `http-clients` directory is not private to your user; run `chmod 700` on it.

### `403 requests from web browsers are refused` or `403 host not allowed`

The request carried an `Origin` or `Sec-Fetch-Site` header, which browsers add, or a `Host` other than the server's own address. Connect with an MCP client, not a browser, and use the address `http install` printed. Through a proxy, the `Host` is the name the client connected to, so the server must be installed with that exact name and port in `--allow-host`, and the proxy must forward to the proxy port, which is the only one that takes those names. Running `http install` again without `--proxy-addr` and `--allow-host`, for example to move to a new build, turns the proxy port off; run it again with both.

### `403 proxied requests are refused on this port; point the proxy at --proxy-http`

A reverse proxy forwards to the server's main port. Point it at the proxy port instead, for example `tailscale serve --bg --https=47614 http://127.0.0.1:47614`, and turn the old route off (`tailscale serve --https=<its port> off`).

### `cannot read WhatsApp's data: macOS Full Disk Access is missing. Grant it to <path> ...`

A tool call found the server's binary has no Full Disk Access. Grant it to the path in the message, which for the LaunchAgent is `~/Library/Application Support/whatsapp-mcp/bin/whatsapp-mcp`, or the binary you installed with `--in-place`. The server picks the grant up on the next call, without a restart. If you granted it before and then ran `http install` from a new build, grant it again: the grant belonged to the old build.

### A tool call hangs, and macOS asks whether `whatsapp-mcp` may access data from other apps

The first tool call opens WhatsApp's data, and macOS holds that open while it asks. Answer the prompt, or grant Full Disk Access as above, and the call goes on.

### ``no HTTP token in <folder>: run `whatsapp-mcp http install` first``

The token is made by `http install`, or by the server on its first start. Run `whatsapp-mcp http install`.

### `--http "<addr>": the host must be a loopback IP address such as 127.0.0.1`

The server only listens on loopback addresses, so nothing outside your Mac can reach it. Names such as `localhost` are refused too, because a resolver could point them elsewhere.

### `--allow-host "<name>" is not name:port`, or is an IP address or a loopback name

Give the name the proxy is reached at and its port, exactly as they arrive in the `Host` header, for example `mac.example.ts.net:47614`: no scheme, no path, no trailing dot, and not an IP address or a loopback name.

### `--proxy-http and --allow-host go together`, or `--proxy-http "<addr>" must differ from --http`

The proxy port and the names it takes come as a pair (with `http install`, `--proxy-addr` and `--allow-host`), and the proxy port must be a loopback address other than the main one, such as `127.0.0.1:47614`.

### `whatsapp-mcp http client: give one client name, and the token on stdin`

Flags go before the name (`http client add --state-dir <dir> <name>`), and the token comes piped in on stdin, not as an argument or typed at a terminal. A token must be at least 32 printable characters with no spaces, at most 4096 bytes, and not the server's own token.

### A client on another machine times out

The proxy runs on your Mac, so the server answers other machines only while the Mac is awake and on the network. Wake it, then reconnect the client.

### `launchctl bootstrap ... failed twice: ... Bootstrap failed: 5: Input/output error`

The previous copy of the job was still stopping. Wait half a minute and run `whatsapp-mcp http install` again.

Collecting information for a bug report
---------------------------------------

The [bug report form](https://github.com/swade1987/whatsapp-mcp/issues/new?template=bug_report.yml) asks for the following. Gathering it first makes the issue quicker to fix.

1. **whatsapp-mcp version:** the output of `whatsapp-mcp --version`.
2. **macOS version:** Apple menu > About This Mac, or `sw_vers -productVersion`.
3. **WhatsApp desktop version:** WhatsApp menu > About WhatsApp.
4. **MCP client:** which one, its version, and whether you use the local server (the default) or `--stdio`.
5. **What happened:** the exact error or refusal message, copied in full. The messages on this page are matched by their wording, so a paraphrase makes the cause harder to find.
6. **Steps to reproduce:** what you or the assistant did, ideally starting from a fresh client session.
7. **What you expected.**
8. **Logs:** for the local server, the last lines of `~/Library/Application Support/whatsapp-mcp/server.log` and the output of `launchctl print gui/$(id -u)/com.swade1987.whatsapp-mcp.server`; with `--stdio`, or for the bridge, the lines from your MCP client's server log around the failure. For the backup, the last few lines of `~/Library/Application Support/whatsapp-mcp/backup.log`, the output of `launchctl print gui/$(id -u)/com.swade1987.whatsapp-mcp.backup`, and the latest rows of `backup_runs`:

   ```console
   sqlite3 -readonly "file:$HOME/Library/Application Support/whatsapp-mcp/backup.sqlite?mode=ro" \
     "SELECT run_id, started_at, status, version, error FROM backup_runs ORDER BY run_id DESC LIMIT 5;"
   ```

Issues are public. Before you paste anything, remove message text, contact and chat names, and phone numbers. Errors and logs can contain all of them: a send error quotes the chat's name, `message_status` and `list_messages` return the message text, and your MCP client's log can hold whole tool results, which means message content. Paths in logs and in `launchctl print` output also contain your macOS username. Replace each with a made-up value.

To report a security problem, such as a way around the sending safeguards, do not open an issue. Follow [the security policy](https://github.com/swade1987/whatsapp-mcp/blob/main/SECURITY.md) instead.
