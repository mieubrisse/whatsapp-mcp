Troubleshooting
===============

This page lists the errors whatsapp-mcp can show you, what each one means, and how to fix it. Every message below is quoted from the code. Parts in angle brackets, such as `<path>` or `<name>`, stand for values that change from case to case.

If your problem is not here, check [the limitations page](limitations.md), which lists what whatsapp-mcp cannot do by design, and [the FAQ](faq.md). If neither covers it, [collect the details below](#collecting-information-for-a-bug-report) and open a bug report.

Where errors appear
-------------------

- **Tool errors** (a refused draft, a chat that cannot be found) come back to your AI assistant as the result of the tool call. Most clients show them in the conversation.
- **Local server errors** go to `~/Library/Application Support/whatsapp-mcp/server.log`, mostly as JSON lines. A server that stopped usually writes one with `"msg":"application error"`; one that refused to start because of its token file or its address writes a plain line starting `whatsapp-mcp serve:` instead. launchd starts it again, so the same line can repeat. Your client sees a server that is not running; see [The local server](#the-local-server).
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

macOS grants Full Disk Access and the drafting permission (System & App Protection Override on macOS 27.3 and later, Accessibility before) to the program responsible for whatsapp-mcp, and whatsapp-mcp runs with whatever that program holds. For the local server, that is the server launcher, `whatsapp-mcp-server`. With `--stdio`, it is the app that runs your MCP client: your terminal app for a command-line client such as Claude Code, or the client app itself for Claude Desktop or Cursor. For the hourly backup, it is the backup launcher. [The configuration guide](configuration.md#macos-permissions) has the details.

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

### Drafting fails: the drafting permission is missing

With the local server:

```text
this server may not use <permission>: grant <permission> to the server launcher <home>/Library/Application Support/whatsapp-mcp/whatsapp-mcp-server (System Settings > Privacy & Security > <permission>), then try again. If it still fails, restart the server with `launchctl kickstart -k gui/<uid>/com.swade1987.whatsapp-mcp.server`
```

With `--stdio`:

```text
this server may not use <permission>: grant <permission> to the app that runs your MCP client (System Settings > Privacy & Security > <permission>), restart it, then try again
```

`<permission>` is System & App Protection Override on macOS 27.3 and later, and Accessibility before. If the server cannot read the macOS version, it reads "System & App Protection Override (called Accessibility before macOS 27.3)".

**What it means:** reading works, but macOS blocks the Accessibility calls that drafting needs to find WhatsApp's message box. With the local server, the permission belongs to the server launcher, not to your client's app; with `--stdio`, it belongs to the app that runs your MCP client.

**Fix:** with the local server, in System Settings > Privacy & Security, open the pane the message names, click **+**, press Command-Shift-G, paste the launcher path from the message and choose **Open**, then make sure its switch is on, and ask for the draft again. The server needs no restart: it picks the grant up on the next draft. If drafting still fails, run the `launchctl kickstart` command from the message to restart the server.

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

Any other error that names a database table or column usually means a WhatsApp update changed its database layout. Reading cannot work around that, and it needs a fix in whatsapp-mcp; see [the limitations page](limitations.md#a-whatsapp-update-can-break-reading) and open a bug report.

Drafting
--------

Drafting stops whenever it cannot be sure the draft will land in the right, empty message box without getting in your way. When waiting can fix the problem, you see no error: the draft is queued, and its `state` and `reason` (from `draft_message`, `draft_status` or `list_drafts`) say what it waits for. Anything else is an error, or, for a draft that was already queued, state `failed` with the error as its `reason`. The messages are written for your AI assistant, so they call you "the user". The reasons behind each rule are in [the safety model](safety.md#when-drafting-refuses).

### A draft stays queued

A queued draft is placed by itself as soon as it safely can be, which may take seconds or many minutes. Its `reason` says what it waits for.

| `reason` | What to do |
|---|---|
| `the user is using WhatsApp; the draft is placed once they are not` | Nothing: it is placed once WhatsApp is not the frontmost app, or you have not touched the Mac for 3 minutes. See [the limitations page](limitations.md#not-while-you-are-using-whatsapp). |
| `placing it would open another chat while WhatsApp is, or just was, the frontmost app; ...` | Nothing: it is placed once WhatsApp has been in the background for 10 seconds. whatsapp-mcp never switches chats while WhatsApp is in front. Switch to another app if you want it sooner. |
| `a message box holds text that may be the user's or an earlier draft (in this chat, or in the chat open in WhatsApp); ...` | Send or clear the text in that chat's message box, or in the chat open in WhatsApp. It may be an earlier draft. This is also the reason when the chat's saved draft cannot be read, or read differently twice in a row because WhatsApp was still saving it. |
| `waiting for an earlier draft in this chat to be sent or cleared` | Send or clear the earlier draft in that chat. |
| `another draft is being placed; this one follows` | Nothing: another draft, possibly from another MCP client session, is being placed. |
| `being placed now` | Nothing. |
| `waiting for WhatsApp: <message>` | The message is one of those under [WhatsApp's state](#whatsapps-state). Fix that, and the draft is placed. |
| `waiting to read the chat: <error>` | whatsapp-mcp could not read the chat's newest message from WhatsApp's database. It tries again on its own. |
| `try <n> of 3 failed, and it is tried again: <message>` | WhatsApp did not cooperate on one try, for example it did not open the chat in time. Nothing was set. After three tries the draft fails with the message. |
| `placement was interrupted before anything was set; it is tried again` | The server stopped part-way, before anything was set. Nothing to do. |
| Any reason, for a long time, with nothing in it that applies | Check that a whatsapp-mcp server is running: queued drafts move only while one is. With the local server, see [The local server](#the-local-server); with `--stdio`, open your MCP client. See [the limitations page](limitations.md#queued-drafts-move-only-while-a-server-runs). |

### A draft ended without being sent

| `state` and `reason` | What it means |
|---|---|
| `expired`, `not placed within 24h0m0s; queue it again if it is still wanted` | It waited a day without being placed. Ask for it again if you still want it. |
| `expired`, `the update was not placed within 24h0m0s; the earlier text may still be in the message box` | An update waited a day. Check the chat: the earlier draft may still be there. |
| `expired`, `no outcome seen within 72h0m0s of placing it; it may still be in the message box` | whatsapp-mcp stopped watching the draft. It may still be in the box; send or clear it yourself. |
| `cleared` | The box emptied and you sent nothing in the chat. |
| `sent_edited` | The box emptied and you sent something else in the chat, most likely the draft after you edited it. See [what the outcomes cannot tell apart](architecture.md#lifecycle-and-outcomes). |
| `failed`, `the text was set but did not verify, ...` | The text may be in the chat's message box and is never set again. Check the chat before sending anything. |
| `failed`, `the server stopped while placing this draft, so the text may be in the chat's message box: ...` | A server stopped part-way through placing it. Check the chat before sending anything. |
| `failed`, with any other message | A refusal waiting cannot fix, or three failed tries. The message is one of those in the tables below. |

### Changing or canceling a draft

| Message or `reason` | What to do |
|---|---|
| `update_draft` fails with `draft <id> was not changed: the message box in chat "<name>" no longer holds exactly the draft this server placed (the user may have edited, sent or cleared it), so it was left as is` | You edited the draft, typed your own text, or sent or cleared it. Your text is left alone. Edit the draft yourself, or clear it and ask for a new draft. |
| state `placed`, reason `the update was not placed; the earlier text was left in the message box, unless opening the chat cleared it: ...` | A queued update could not be placed. Check the chat: the earlier text is normally still there. |
| `draft <id> is <state>, so it can no longer be changed; create a new draft with draft_message if one is still wanted` | The draft was sent, cleared, expired, canceled or failed. Ask for a new draft. |
| `draft <id> was already sent, so it can no longer be changed; ...` (or `so it cannot be canceled`) | You sent it. The draft is now `sent`. |
| `draft <id> is <state>; only a queued or placed draft can be canceled` | It has already finished. |
| state `canceled`, reason `canceled; the server emptied the message box` | Done. |
| state `canceled`, reason `canceled; the server empties the message box once it safely can (...)` | It waits as a queued draft would, then empties the box if it still holds exactly the draft. If it cannot within a day, the box is left alone. |
| state `canceled`, reason `canceled; the message box no longer held exactly the draft, so it was left alone` | You had changed the box. Clear it yourself if you do not want it. |
| state `canceled`, reason `canceled, but emptying the message box did not verify, ...` | Check the chat before sending anything. |
| state `canceled`, reason `canceled; the message box could not be emptied within a day, so it was left alone` | The box was never safe to empty within a day of the cancel. Clear it yourself if you do not want the draft. |
| `draft <id> was not changed: it is in, or being put in, the message box, and another draft placement has been in progress for over 30s. ...` (or `was not canceled`) | Nothing changed. The assistant should call again after `retry_after_s` seconds. |
| `draft <id> was being placed when a server stopped, ...` | A server stopped part-way through placing it. Within about 10 seconds the draft is marked `failed`. Check the chat before sending anything. |
| `nothing to draft: the text is empty; to withdraw a draft, use cancel_draft` | The assistant sent no text to `update_draft`. |
| `no draft has id <id>; list_drafts shows the drafts there are` | The assistant used a wrong id, or the draft finished more than 7 days ago and was deleted. |

### Before WhatsApp is touched

These are errors from `draft_message`. Nothing is queued.

| Message | What to do |
|---|---|
| `nothing to draft: the text is empty` | The assistant sent no text. Ask again. |
| `no chat has id <id>; find the chat id with list_chats or find_contact` | The assistant used a wrong id. It should look the chat up again. |
| `chat <id> is not a chat the user can type into (it is a <type> session, which WhatsApp's chat list does not show); ...` | Status updates and broadcast lists cannot be drafted into. The assistant should find the person's own chat. |
| `chat <id> has no name, so its title cannot be confirmed in WhatsApp; the user must draft this one themselves` | Draft it yourself. See [the limitations page](limitations.md#chats-with-no-name-are-refused). |
| `chats <id>, <id> are all named "<name>", so WhatsApp's title cannot tell them apart; refusing rather than guessing. ...` | Rename one of the chats in WhatsApp, or draft it yourself. |

### WhatsApp's state

From `draft_message`, these are errors and nothing is queued. For a draft already queued, the draft waits, with the message after `waiting for WhatsApp:` in its reason.

| Message | What to do |
|---|---|
| `WhatsApp is not running: ask the user to open WhatsApp, then try again` | Open the WhatsApp app for Mac. |
| `WhatsApp has no window open: ask the user to open a WhatsApp window (Window menu, or its Dock icon), then try again` | Open a WhatsApp window. It can stay behind other windows. |
| `WhatsApp isn't showing its chat list (it may be locked or on another screen); open or unlock it and ask again` | Unlock WhatsApp if you use Lock App, and go back to the main chat list. |
| `this server may not use <permission>: ...` | See [Drafting fails: the drafting permission is missing](#drafting-fails-the-drafting-permission-is-missing). |

On macOS 26, earlier versions of whatsapp-mcp did not recognise how macOS reports the frontmost app, so they refused every draft with `the frontmost app cannot be determined (it may be WhatsApp) and the Mac was used <n> s ago, ...`, whichever app was in front. If you see that message, update whatsapp-mcp.

### The chat you are drafting into

From `draft_message`, these are errors and nothing is queued. A draft already queued that meets one is marked `failed` with it.

| Message | What to do |
|---|---|
| `chat "<name>" is not visible in WhatsApp's chat list; open or pin it and ask again` | Groups, and chats WhatsApp has no phone number for, can only be opened from rows on screen. Drafting scrolls the chat list to look for the row, but gives up at the end of the list, after 1,500 scrolls (about 3,000 rows), or after 15 seconds of scrolling. Open or pin the chat, then ask again. See [the limitations page](limitations.md#chats-far-down-the-chat-list). |
| `more than one visible chat in WhatsApp's list is named "<name>"; refusing rather than guessing. Ask the user to draft it themselves` | Two rows on screen have the same name. Draft it yourself, or rename one. |
| `chat "<name>" is archived and WhatsApp's Archived entry is not visible; ask the user to open Archived or unarchive the chat, then try again` | Scroll to the Archived entry at the top of the chat list, or unarchive the chat. See [the limitations page](limitations.md#archived-chats-need-whatsapp-in-english) if WhatsApp is not in English. |
| WhatsApp is left showing the Archived list after a draft | Drafting goes back to the main chat list only when it can find the Archived list's Back button. Press Back yourself. See [the limitations page](limitations.md#going-back-from-the-archived-list-is-best-effort). |

### While the draft is placed

From `draft_message`, these are errors. A draft already queued is tried again, three tries in all, before it is marked `failed`, except a draft that did not verify, which is marked `failed` at once.

| Message | What to do |
|---|---|
| `WhatsApp did not open chat "<name>" within 5s (<what it saw>); the message box was not touched. ...` | WhatsApp did not show the chat in time. Ask again; if it keeps happening, open the chat yourself first. |
| `WhatsApp switched from chat "<name>" to "<other>" while drafting; try again` | Someone or something changed the open chat mid-draft. Nothing was written if this came before the draft was placed. Ask again. |
| `WhatsApp switched from chat ... The draft may be in the wrong chat: ask the user to check both before sending anything` | The chat changed just after the text was set. Check both chats in WhatsApp and clear the draft from the wrong one before sending anything. |
| `the draft did not verify: the message box in chat "<name>" holds "<text>" instead of the draft. Ask the user to check it before sending anything` | The text read back from the box did not match. Look at the box before sending. |
| `WhatsApp's window changed while drafting; try again (could not <step>)` | WhatsApp redrew its window during a step. Ask again. |
| `WhatsApp's window closed while drafting: ask the user to open a WhatsApp window, then try again (<step>)` | Open a WhatsApp window and ask again. |
| `could not <step>: an element WhatsApp normally shows is missing (<element>). ...` | First make sure WhatsApp shows its chat list and a chat. If it does and the error persists, a WhatsApp update has probably renamed part of its window; see [the limitations page](limitations.md#a-whatsapp-update-can-break-drafting) and open a bug report with the full message. |

Backup job
----------

Start with `launchctl print gui/$(id -u)/com.swade1987.whatsapp-mcp.backup` and the end of `backup.log`, as described in [the backup guide](backup.md#checking-it-is-working).

### `Could not find service "com.swade1987.whatsapp-mcp.backup"`

**What it means:** `launchctl print` cannot find the job, so it is not loaded. It was never installed, or it was unloaded with `launchctl bootout`.

**Fix:** run `whatsapp-mcp setup --skip-model --skip-clients`. See [the backup guide](backup.md#setting-up-the-hourly-job).

### `cannot read WhatsApp's data: macOS Full Disk Access is missing. ...`

See [The backup fails: Full Disk Access](#the-backup-fails-full-disk-access) above.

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

Rarer errors, from drafting, reading or the backup, name the step that failed and the underlying reason, for example `could not read the chat list: ...; try again`. Try once more. If the same error comes back, open a bug report with the full message.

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

Issues are public. Before you paste anything, remove message text, contact and chat names, and phone numbers. Errors and logs can contain all of them: a drafting error quotes the chat's name, a failed read-back quotes the text in the message box, and your MCP client's log can hold whole tool results, which means message content. Paths in logs and in `launchctl print` output also contain your macOS username. Replace each with a made-up value.

To report a security problem, such as a way around the drafting safeguards, do not open an issue. Follow [the security policy](https://github.com/swade1987/whatsapp-mcp/blob/main/SECURITY.md) instead.
