Installation
============

This page takes you from nothing to an AI assistant that can read your WhatsApp chats. Most people need only the first six sections. Upgrading, building from source and the release archives come after them, followed by how to uninstall.

At a glance
-----------

1. Install whatsapp-mcp with Homebrew.
2. Run `whatsapp-mcp setup`. It installs a small local server that runs in the background while you are logged in, and connects your MCP clients to it.
3. Give the server launcher Full Disk Access, and System & App Protection Override (called Accessibility before macOS 27.3) if you want to send messages.
4. Give the backup launcher Full Disk Access.
5. Restart your MCP clients.
6. Ask your assistant to list your most recent WhatsApp chats.

If you would rather not give your terminal or client app these permissions, you can run the server as a LaunchAgent that clients reach over local HTTP, and grant them to its own binary instead, either a copy it keeps or, with `--in-place`, a binary you keep at a stable path. See [the configuration guide](configuration.md#serving-over-http-from-a-launchagent).

Your assistant cannot use whatsapp-mcp until steps 3 and 5 are done, and every hourly backup fails until step 4 is. Setup prints steps 3 to 5 at the end as its **What to do next** list, and [Grant the macOS permissions](#grant-the-macos-permissions) gives them in the same words.

What you need
-------------

- **A Mac with Apple silicon or Intel, running macOS 13 Ventura or later.** whatsapp-mcp runs only on macOS. Windows: planned, being evaluated. Linux: not currently possible without an unofficial WhatsApp client. See [the limitations page](limitations.md#macos-only).
- **The WhatsApp app for Mac**, installed, opened and signed in on the same Mac user account, with your chats loaded. whatsapp-mcp reads the database that app keeps on your Mac, so WhatsApp Web and other WhatsApp clients do not work ([the limitations page](limitations.md#only-the-whatsapp-app-for-mac-not-whatsapp-web)).
- **An MCP client**: an AI assistant app that can use MCP servers. Setup configures Claude Code, Claude Desktop and Cursor for you; [the configuration guide](configuration.md#other-mcp-clients) covers others.
- **[Homebrew](https://brew.sh)**, to install whatsapp-mcp and the tools it uses to transcribe voice notes. At the time of writing (2026), Homebrew fully supports only Apple silicon Macs running macOS 15 Sequoia or later. On macOS 13 or 14, or on an Intel Mac, Homebrew calls your Mac unsupported: it may still work, but it may have to build `ffmpeg` and `whisper.cpp` from source, which takes much longer. Homebrew's [support tiers](https://docs.brew.sh/Support-Tiers) page has the current list.
- **Access to System Settings > Privacy & Security on this Mac.** After setup you switch on two permissions for the server launcher and one for the backup launcher. macOS asks for your password or Touch ID when you change these.
- **About 1.6 GB of free disk space** for the speech recognition model that transcribes voice notes. You can skip it if you do not need voice notes transcribed.

Install with Homebrew
---------------------

```console
brew install swade1987/tap/whatsapp-mcp
```

Homebrew builds whatsapp-mcp from source on your Mac, so macOS does not block it as a download from the internet. It also installs `ffmpeg` and `whisper.cpp`, which transcribe voice notes on your Mac, and the launcher program that the local server and the hourly backup run through.

Run setup
---------

Run setup as yourself, not with `sudo`:

```console
whatsapp-mcp setup
```

It runs four steps and prints what each one did:

1. **Transcription model.** Downloads the Whisper model (about 1.6 GB) and checks it. This takes a while on a slow connection. Press Ctrl-C to stop; nothing half-downloaded is left behind, and running setup again starts the download over.
2. **Local server.** Creates the token your clients send to the server, copies the launcher into the state directory as `whatsapp-mcp-server`, and installs a launchd job that keeps the server running at `http://127.0.0.1:47613/mcp` while you are logged in. Only programs on this Mac can reach that address.
3. **MCP clients.** Connects Claude Code to the server over HTTP, and sets Claude Desktop and Cursor to run `whatsapp-mcp connect`, a small bridge to the server, for each of them it finds on your Mac. It says which it skipped and why.
4. **Hourly backup.** Installs a job that copies your chats into a private backup on your Mac every hour. See [the backup guide](backup.md).

It ends with a **What to do next** section. When there is something left for you to do, this is a numbered list of the permissions to grant and the apps to restart. Keep it open for the next step. Its last line links to [Check that it works](#check-that-it-works).

If the local server cannot be set up, for example because your install has no launcher, setup leaves each client as it was rather than pointing it at a server that is not there, and says so under **MCP clients**. Fix the cause it reports under **Local server** and run setup again, or use [`--stdio`](#without-the-local-server). [The troubleshooting guide](troubleshooting.md#setup-cannot-install-the-server) lists the causes.

To leave out a step, add `--skip-model`, `--skip-clients` or `--skip-backup`. With `--skip-clients`, setup restarts the local server if it is installed and otherwise leaves it uninstalled, so a skip-only run never gives you a server you did not choose. To set up only some clients, add `--client` once for each: `claude-code`, `claude-desktop` or `cursor`. [The configuration guide](configuration.md#what-setup-configures) lists every option and shows exactly what setup changes in each client's configuration.

Running setup again is safe: it changes nothing that is already set up and does not download the model again, though it does restart the local server and reload the hourly backup job. Rerun it after fixing a failed step, installing another client, or upgrading.

If you would rather each client ran whatsapp-mcp itself, as releases before the local server did, see [Without the local server](#without-the-local-server).

### Optional: copy your photos

The hourly backup can also copy each photo WhatsApp has downloaded into a folder per chat, `~/Pictures/WhatsApp` unless you choose another, so you can browse them in Finder. It is off unless you turn it on. To turn it on during your first setup, add `--backup-photos`:

```console
whatsapp-mcp setup --backup-photos
```

To turn it on later, add the skip flags so that setup does not repeat its model, client and backup steps, such as downloading the model if you left it out the first time:

```console
whatsapp-mcp setup --skip-model --skip-clients --skip-backup --backup-photos
```

Because of `--skip-clients`, this command restarts the local server only if it is already installed, and does not install it.

Setup creates the folder and prints a line saying whether backups copy photos and where. Photos are copied by the hourly backup once its launcher has Full Disk Access, which the next section covers. To see the first photos arrive, follow [Check photos are being copied](backup.md#check-photos-are-being-copied). [The backup guide](backup.md#photos) also explains how to choose another folder, how to turn copying off, and what gets copied.

Grant the macOS permissions
---------------------------

You grant three permissions, once:

| Launcher | Permission | What it allows | Without it |
|---|---|---|---|
| `whatsapp-mcp-server` | Full Disk Access | Reading your chats from WhatsApp's database | Your assistant cannot read WhatsApp |
| `whatsapp-mcp-server` | System & App Protection Override (macOS 27.3 and later), or Accessibility (earlier) | Sending messages through WhatsApp's window | Reading still works; queued messages wait |
| `whatsapp-mcp-backup` | Full Disk Access | The hourly backup | Every backup fails |

The permissions go to these two small launcher files and to nothing else: not to whatsapp-mcp, your terminal or your MCP client apps, so no other program those apps run gains the access. Setup never replaces a launcher once it exists, so the grants survive upgrades and you give them only once. Setup checks your macOS version and names the right pane.

On macOS 27.3, after a first setup with all three clients, the **What to do next** list reads as below. Follow it in order:

1. Give the server launcher Full Disk Access and System & App Protection Override: in System Settings > Privacy & Security > Full Disk Access, click +, press Command-Shift-G, paste `/Users/<you>/Library/Application Support/whatsapp-mcp/whatsapp-mcp-server` and choose Open, then make sure its switch is on. Then do the same in Privacy & Security > System & App Protection Override. Until you do, your clients cannot read WhatsApp or place drafts.
2. Give the backup launcher Full Disk Access: in System Settings > Privacy & Security > Full Disk Access, click +, press Command-Shift-G, paste `/Users/<you>/Library/Application Support/whatsapp-mcp/whatsapp-mcp-backup` and choose Open, then make sure its switch is on. Until you do, every hourly backup fails.
3. Start a new Claude Code session: sessions already running do not see the change.
4. Quit Claude completely (Claude > Quit Claude, not just closing the window) and open it again.
5. Quit Cursor completely (Cursor > Quit Cursor, not just closing the window) and open it again.

Setup prints your own user name in place of `<you>`. The server does not need restarting: it picks up both permissions on your assistant's next request. Command-Shift-G is needed because the launchers are in a hidden folder. [The configuration guide](configuration.md#macos-permissions) explains why the pane's name changed in macOS 27.3; what macOS 27.0 to 27.2 call it has not been checked.

Before macOS 27.3, step 1 reads "Give the server launcher Full Disk Access and Accessibility: in System Settings > Privacy & Security > Full Disk Access, click +, press Command-Shift-G, paste `/Users/<you>/Library/Application Support/whatsapp-mcp/whatsapp-mcp-server` and choose Open, then make sure its switch is on. Then do the same in Privacy & Security > Accessibility. Until you do, your clients cannot read WhatsApp or place drafts." If setup cannot read the macOS version, it names the permission "System & App Protection Override (called Accessibility before macOS 27.3)".

The restart steps list only the clients setup set up. With `--skip-backup`, or on a rerun that keeps a launcher you already granted, there is no step for that launcher. When setup has nothing new for you to do, the list says so.

If you used whatsapp-mcp before the local server, see [Moving from an earlier version](#moving-from-an-earlier-version) for the permissions you can now remove. [The configuration guide](configuration.md#macos-permissions) explains why each permission goes where it does, and [the backup guide](backup.md#granting-full-disk-access-to-the-launcher) has more on the backup launcher.

Check that it works
-------------------

Make sure WhatsApp is open, then ask your assistant:

```text
List my most recent WhatsApp chats.
```

It should call the `list_chats` tool and show your chats. If your client asks whether to allow the tool, allow it. Once it does, [the example prompts page](use-cases.md) has prompts to try next, from catching up on a chat to sending a reply.

If it does not, check the server itself. First, that launchd is running it:

```console
launchctl print gui/$(id -u)/com.swade1987.whatsapp-mcp.server
```

This prints the job's details, including its `state`, which should be `running`. If the job is not loaded, it prints `Could not find service "com.swade1987.whatsapp-mcp.server"`; run `whatsapp-mcp setup` again.

Second, that it answers. This sends the request a client sends first, with the token read from its file, and prints the HTTP status:

```console
printf 'Authorization: Bearer %s\n' "$(cat "$HOME/Library/Application Support/whatsapp-mcp/http-token")" |
  curl -sS -o /dev/null -w '%{http_code}\n' -H @- \
    -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
    -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"curl","version":"1"}}}' \
    http://127.0.0.1:47613/mcp
```

`200` means the server is running and accepts the token. `401` means it refused the token, and `curl: (7) Failed to connect` means nothing is listening. The token reaches `curl` on its standard input rather than its command line, where other processes could see it. This check does not touch WhatsApp's data, so it passes even before you grant Full Disk Access.

Then:

- **The assistant has no WhatsApp tools.** The client has not loaded the server. Check that you restarted the client after setup. In Claude Code, the `/mcp` command shows whether `whatsapp` is connected; `claude mcp get whatsapp` shows how it is registered.
- **A tool fails with "Full Disk Access is missing".** The server launcher does not have Full Disk Access yet. See [the troubleshooting guide](troubleshooting.md#a-tool-fails-full-disk-access-is-missing-for-the-server).
- **Anything else.** [The troubleshooting guide](troubleshooting.md) lists each error and its fix. [The local server](troubleshooting.md#the-local-server) section covers a server that is not running, a refused token and a port that is taken.

Sending really sends, so try it first on a chat with yourself. It needs a WhatsApp window open, and a message waits while you are busy in WhatsApp or have text in its message box, so leave both alone for ten seconds or so after asking. The server has no approval step of its own yet: agree the text with the assistant first, and keep your client's approval prompt on for `send_message`. [The safety model](safety.md) explains how a message is sent and what can stop it.

Upgrading
---------

With Homebrew:

```console
brew upgrade whatsapp-mcp
whatsapp-mcp setup
```

The upgrade replaces whatsapp-mcp but not the server that is already running, which keeps running the old version until it restarts. Running setup again restarts it. To restart only the server, without setup's other steps, run:

```console
launchctl kickstart -k gui/$(id -u)/com.swade1987.whatsapp-mcp.server
```

Nothing needs granting again. The permissions belong to the launchers in the state directory, which an upgrade does not touch, and the launchers run whatsapp-mcp through Homebrew's `bin` path, which stays the same across upgrades. Claude Desktop and Cursor start a new bridge each time they open, so they use the new version once you quit and reopen them.

The first backup after an upgrade updates the backup's format by itself if the new version needs it, so there is nothing to migrate by hand. A feature that is off by default stays off: photo copying, for example, starts only when you [turn it on](#optional-copy-your-photos). See [the backup guide](backup.md#upgrading-an-existing-backup).

### Moving from an earlier version

Before the local server, each client ran whatsapp-mcp itself, so the permissions went to the app that ran it: your terminal app for Claude Code, and Claude or Cursor themselves. After you upgrade, run `whatsapp-mcp setup`. It moves each client entry it set up before over to the local server and says so ("switched from running whatsapp-mcp itself to the local server"). Then grant the server launcher its permissions as in [Grant the macOS permissions](#grant-the-macos-permissions).

When setup switched a client, its list includes a line naming the apps that no longer need Full Disk Access or System & App Protection Override (Accessibility before macOS 27.3) for whatsapp-mcp once the server launcher has them. Grant the server launcher first, so your clients keep working, then in System Settings > Privacy & Security select each named app in Full Disk Access, and in System & App Protection Override or Accessibility, and click **−**, unless something else needs it. Your terminal often does.

Setup leaves alone a client entry it did not write in the usual shape, such as a Claude Code entry with extra arguments or environment variables, and says how to replace it. [The configuration guide](configuration.md#how-setup-edits-the-json-files) has the rules.

Install from source
-------------------

Build from source if you want to change whatsapp-mcp or run it before a release. You need:

- Go 1.27.5 or later (`brew install go`).
- Apple's Command Line Tools (`xcode-select --install`). whatsapp-mcp uses C code for the Accessibility API, so it needs a C compiler.
- `ffmpeg` and `whisper.cpp`, to transcribe voice notes: `brew install ffmpeg whisper.cpp`.

Clone the repository and install:

```console
git clone https://github.com/swade1987/whatsapp-mcp.git
cd whatsapp-mcp
make setup
```

`make setup` runs `make install` and then `whatsapp-mcp setup`. `make install` builds `whatsapp-mcp` and the launcher, `whatsapp-mcp-backup`, into your Go bin directory (`$(go env GOBIN)`, or `$(go env GOPATH)/bin` if `GOBIN` is not set). Setup then does the same four steps as above, with your clients and both launchers pointing at the binary in that directory. Grant the permissions and check that it works as described above.

`make setup` runs whatsapp-mcp by its full path, so it works even if the Go bin directory is not on your `PATH`. To type `whatsapp-mcp` on its own later, for example to rerun setup, add that directory to your `PATH`. With zsh, the default shell on macOS:

```console
echo "export PATH=\"$(go env GOPATH)/bin:\$PATH\"" >> ~/.zshrc
```

Then open a new terminal window. If you set `GOBIN`, add that directory instead.

To upgrade, pull, reinstall and restart the server:

```console
git pull
make install
launchctl kickstart -k gui/$(id -u)/com.swade1987.whatsapp-mcp.server
```

The launchers setup copied into the state directory are never replaced by a reinstall, so they keep their permissions. They run `whatsapp-mcp` from your Go bin directory, so if you later switch to Homebrew, see [the backup guide](backup.md#the-launcher-and-full-disk-access) to replace them. Running `whatsapp-mcp setup` from the Homebrew install also points Claude Code's entry at the new path and reports `Claude Code: updated`, unless the entry has settings that may hold a secret, in which case it leaves the entry alone and says why ([what to do then](troubleshooting.md#setup-left-claude-codes-entry-alone-because-it-may-hold-a-secret)); if it reports `unchanged` and Claude Code cannot connect, see [the troubleshooting guide](troubleshooting.md#claude-code-cannot-connect-after-whatsapp-mcp-moved).

### Building a binary you grant permissions to

macOS ties a Full Disk Access or Accessibility grant given to a program file to that file's exact contents. By default, Go stamps the commit, and whether the clone has changes, into every binary it builds, and a file git does not track counts as a change: in a clean clone, adding one empty untracked file changes the built binary. `make install` builds with `-buildvcs=false`, so files lying in the clone do not change the binary, and stamps the version and commit through `-ldflags` instead (`whatsapp-mcp --version` shows the version). A new commit still gives a new binary, which needs granting again. If you build whatsapp-mcp yourself and grant the result a permission, pass `-buildvcs=false` too.

Without the local server
------------------------

`whatsapp-mcp setup --stdio` sets each client to run whatsapp-mcp itself over stdin and stdout, as releases before the local server did, and stops and removes the server job if it was installed, so two servers do not run. With `--skip-clients` as well, no client changes, so it leaves the server running for any client still connected to it. The server launcher stays in the state directory with its permissions, in case you switch back. Running `whatsapp-mcp setup` without `--stdio` later switches the clients back to the local server.

With `--stdio`, the permissions go to the app that runs your MCP client instead of the server launcher, and a queued message is sent only while a client is open ([the limitations page](limitations.md#queued-messages-are-sent-only-while-a-server-runs)). For Claude Desktop on macOS before 27.3, setup's **What to do next** list then reads:

1. Give Claude Full Disk Access and Accessibility: in System Settings > Privacy & Security > Full Disk Access, add Claude with + (or switch it on if it is already listed), then do the same in Privacy & Security > Accessibility.
2. Give the backup launcher Full Disk Access: in System Settings > Privacy & Security > Full Disk Access, click +, press Command-Shift-G, paste `/Users/<you>/Library/Application Support/whatsapp-mcp/whatsapp-mcp-backup` and choose Open, then make sure its switch is on. Until you do, every hourly backup fails.
3. Quit Claude completely (Claude > Quit Claude, not just closing the window) and open it again.

For other clients the steps are the same apart from the app. On macOS 27.3 and later, each says System & App Protection Override where these say Accessibility.

- **Cursor.** Step 1 reads "Give Cursor Full Disk Access and Accessibility: in System Settings > Privacy & Security > Full Disk Access, add Cursor with + (or switch it on if it is already listed), then do the same in Privacy & Security > Accessibility." Step 3 reads "Quit Cursor completely (Cursor > Quit Cursor, not just closing the window) and open it again."
- **Claude Code.** The permissions go to the terminal app you run `claude` in, such as Terminal (in Applications > Utilities), iTerm2 or Ghostty. If you run `claude` in an editor's built-in terminal, such as VS Code's or Cursor's, they go to the editor. Setup checks the terminal it runs in, and when that terminal lacks both permissions, step 1 reads "Give your terminal app Full Disk Access and Accessibility: in System Settings > Privacy & Security > Full Disk Access, add the terminal app with + (or switch it on if it is already listed), then do the same in Privacy & Security > Accessibility. This terminal does not have it yet; do the same for each terminal app you run claude in, then quit and reopen the terminal." When it lacks only one, the step names only that one. The restart step reads "Start a new Claude Code session: sessions already running do not see the change."

Release archives
----------------

Each [release](https://github.com/swade1987/whatsapp-mcp/releases) also has an archive for Apple silicon (`darwin-arm64`) and Intel (`darwin-amd64`). The archives exist mainly so that anyone can check exactly what was built and released, as described in [the release verification guide](verifying-releases.md).

They are not the way to run whatsapp-mcp. The binary in an archive is not notarized by Apple, so if you download it with a web browser, macOS Gatekeeper blocks it. The [FAQ](faq.md#why-isnt-the-binary-notarized) explains why it is not notarized. To run whatsapp-mcp, install it with Homebrew, which builds it from source on your Mac so macOS does not quarantine it, or [build it from source](#install-from-source) yourself.

Uninstall
---------

Remove the pieces in this order. Each step undoes one thing setup or the install did, so you can also stop after any of them.

1. **Remove whatsapp-mcp from your MCP clients.**

   - Claude Code:

     ```console
     claude mcp remove whatsapp -s user
     ```

   - Claude Desktop: delete the `whatsapp` entry under `mcpServers` in `~/Library/Application Support/Claude/claude_desktop_config.json`, then quit and reopen Claude.
   - Cursor: delete the `whatsapp` entry under `mcpServers` in `~/.cursor/mcp.json`, then quit and reopen Cursor.

   Setup saved each JSON file as it was before its first change, with `.bak` added to the name. You can restore that copy instead, but it also undoes any change you made to the file since, so editing out the entry is usually safer. Delete the `.bak` file when you no longer need it.

2. **Stop and remove the local server.**

   ```console
   launchctl bootout gui/$(id -u)/com.swade1987.whatsapp-mcp.server
   rm ~/Library/LaunchAgents/com.swade1987.whatsapp-mcp.server.plist
   ```

   If the job is not loaded, `launchctl bootout` reports an error; that is fine. If you set up with `--stdio`, there is nothing to remove here.

3. **Stop and remove the hourly backup job.**

   ```console
   launchctl bootout gui/$(id -u)/com.swade1987.whatsapp-mcp.backup
   rm ~/Library/LaunchAgents/com.swade1987.whatsapp-mcp.backup.plist
   ```

   If the job is not loaded, `launchctl bootout` reports an error; that is fine.

4. **Stop and remove the `http install` job, if you installed one.** If you [serve over HTTP from a LaunchAgent of your own](configuration.md#serving-over-http-from-a-launchagent), stop that job with `whatsapp-mcp http uninstall`, and remove `~/Library/Application Support/whatsapp-mcp/bin/whatsapp-mcp`, or the binary you installed with `--in-place`, from the permission lists.

5. **Delete whatsapp-mcp's state directory.** It holds your backup, the voice note transcripts, the send queue, the model, the server's token, both launchers and their logs.

   This deletes your WhatsApp backup and every transcript, and cannot be undone. To keep the backup, first copy `backup.sqlite` somewhere private, as described in [the backup guide](backup.md#what-the-backup-is-for). If you turned on photo copying, the photos are in their own folder outside the state directory (`~/Pictures/WhatsApp` unless you chose another), which this step does not delete; see [the backup guide](backup.md#photos).

   ```console
   rm -rf ~/Library/Application\ Support/whatsapp-mcp
   ```

5. **Remove the program.**

   - Homebrew:

     ```console
     brew uninstall whatsapp-mcp
     ```

     This leaves `ffmpeg` and `whisper.cpp` installed. Remove them with `brew uninstall` too if nothing else on your Mac uses them.

   - From source:

     ```console
     rm "$(go env GOPATH)/bin/whatsapp-mcp" "$(go env GOPATH)/bin/whatsapp-mcp-backup"
     ```

     If you set `GOBIN`, remove the two files from that directory instead.

6. **Revoke the permissions.** In System Settings > Privacy & Security > Full Disk Access, select `whatsapp-mcp-server` and click **−**, then do the same for `whatsapp-mcp-backup`. Remove `whatsapp-mcp-server` from System & App Protection Override (Accessibility before macOS 27.3) in the same way. The entries can stay in the lists after the launcher files are gone, so remove them even though step 4 deleted the files. If you used whatsapp-mcp before the local server, or with `--stdio`, also remove the apps you granted access just for whatsapp-mcp. Your terminal or another tool may still need them.
