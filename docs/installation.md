Installation
============

This page takes you from nothing to an AI assistant that can read your WhatsApp chats. Most people need only the first six sections. Building from source and the release archives are covered at the end, followed by how to uninstall.

At a glance
-----------

1. Install whatsapp-mcp with Homebrew.
2. Run `whatsapp-mcp setup`.
3. Give the app that runs your MCP client Full Disk Access and Accessibility.
4. Give the backup launcher Full Disk Access.
5. Quit the app that runs your MCP client completely, and open it again.
6. Ask your assistant to list your most recent WhatsApp chats.

If you would rather not give your terminal or client app these permissions, you can run the server as a LaunchAgent that clients reach over local HTTP, and grant them to its own binary instead, either a copy it keeps or, with `--in-place`, a binary you keep at a stable path. See [the configuration guide](configuration.md#serving-over-http-from-a-launchagent).

Your assistant cannot use whatsapp-mcp until steps 3 and 5 are done, and every hourly backup fails until step 4 is. Setup prints steps 3 to 5 at the end as its **What to do next** list, and [Grant the macOS permissions](#grant-the-macos-permissions) gives them in the same words.

What you need
-------------

- **A Mac with Apple silicon or Intel, running macOS 13 Ventura or later.** whatsapp-mcp runs only on macOS. Windows: planned, being evaluated. Linux: not currently possible without an unofficial WhatsApp client. See [the limitations page](limitations.md#macos-only).
- **The WhatsApp app for Mac**, installed, opened and signed in on the same Mac user account, with your chats loaded. whatsapp-mcp reads the database that app keeps on your Mac, so WhatsApp Web and other WhatsApp clients do not work ([the limitations page](limitations.md#only-the-whatsapp-app-for-mac-not-whatsapp-web)).
- **An MCP client**: an AI assistant app that can use MCP servers. Setup configures Claude Code, Claude Desktop and Cursor for you; [the configuration guide](configuration.md#other-mcp-clients) covers others.
- **[Homebrew](https://brew.sh)**, to install whatsapp-mcp and the tools it uses to transcribe voice notes. At the time of writing (2026), Homebrew fully supports only Apple silicon Macs running macOS 15 Sequoia or later. On macOS 13 or 14, or on an Intel Mac, Homebrew calls your Mac unsupported: it may still work, but it may have to build `ffmpeg` and `whisper.cpp` from source, which takes much longer. Homebrew's [support tiers](https://docs.brew.sh/Support-Tiers) page has the current list.
- **Access to System Settings > Privacy & Security on this Mac.** After setup you switch on Full Disk Access and Accessibility for the app that runs your MCP client, and Full Disk Access for the backup launcher. macOS asks for your password or Touch ID when you change these.
- **About 1.6 GB of free disk space** for the speech recognition model that transcribes voice notes. You can skip it if you do not need voice notes transcribed.

Install with Homebrew
---------------------

```console
brew install swade1987/tap/whatsapp-mcp
```

Homebrew builds whatsapp-mcp from source on your Mac, so macOS does not block it as a download from the internet. It also installs `ffmpeg` and `whisper.cpp`, which transcribe voice notes on your Mac, and the backup launcher that the hourly backup runs.

Run setup
---------

Run setup as yourself, not with `sudo`:

```console
whatsapp-mcp setup
```

It runs three steps and prints what each one did:

1. **Transcription model.** Downloads the Whisper model (about 1.6 GB) and checks it. This takes a while on a slow connection. Press Ctrl-C to stop; nothing half-downloaded is left behind, and running setup again starts the download over.
2. **MCP clients.** Registers whatsapp-mcp with each of Claude Code, Claude Desktop and Cursor that it finds on your Mac, and says which it skipped and why.
3. **Hourly backup.** Installs a job that copies your chats into a private backup on your Mac every hour. See [the backup guide](backup.md).

It ends with a **What to do next** section. When there is something left for you to do, this is a numbered list of the permissions to grant and the apps to restart, named for the clients it set up. Keep it open for the next step.

To leave out a step, add `--skip-model`, `--skip-clients` or `--skip-backup`. To set up only some clients, add `--client` once for each: `claude-code`, `claude-desktop` or `cursor`. [The configuration guide](configuration.md#what-setup-configures) lists every option and shows exactly what setup changes in each client's configuration.

Running setup again is safe: it changes nothing that is already set up and does not download the model again, though it does reload the hourly backup job. Rerun it after fixing a failed step, installing another client, or upgrading.

### Optional: copy your photos

The hourly backup can also copy each photo WhatsApp has downloaded into a folder per chat, `~/Pictures/WhatsApp` unless you choose another, so you can browse them in Finder. It is off unless you turn it on. To turn it on during your first setup, add `--backup-photos`:

```console
whatsapp-mcp setup --backup-photos
```

To turn it on later, add the skip flags so that setup only changes this setting and does not repeat its other steps, such as downloading the model if you left it out the first time:

```console
whatsapp-mcp setup --skip-model --skip-clients --skip-backup --backup-photos
```

Setup prints a line saying whether backups copy photos and where. Photos are copied by the hourly backup once its launcher has Full Disk Access, which the next section covers. To see the first photos arrive, follow [Check photos are being copied](backup.md#check-photos-are-being-copied). [The backup guide](backup.md#photos) also explains how to choose another folder, how to turn copying off, and what gets copied.

Grant the macOS permissions
---------------------------

whatsapp-mcp needs two permissions, and macOS gives them to the app that runs your MCP client, not to whatsapp-mcp: Full Disk Access to read WhatsApp's database, and Accessibility to send messages through WhatsApp's window. The hourly backup's launcher needs Full Disk Access as well. A new permission only applies once the app starts again, so the last step is a restart.

For Claude Desktop, setup's **What to do next** list reads as below. Follow it in order:

1. Give Claude Full Disk Access and Accessibility: in System Settings > Privacy & Security > Full Disk Access, add Claude with + (or switch it on if it is already listed), then do the same in Privacy & Security > Accessibility.
2. Give the backup launcher Full Disk Access: in System Settings > Privacy & Security > Full Disk Access, click +, press Command-Shift-G, paste `/Users/<you>/Library/Application Support/whatsapp-mcp/whatsapp-mcp-backup` and choose Open, then make sure its switch is on. Until you do, every hourly backup fails.
3. Quit Claude completely (Claude > Quit Claude, not just closing the window) and open it again.

In step 2, setup prints the path with your own user name in place of `<you>`. Command-Shift-G is needed because the launcher is in a hidden folder.

For other clients the steps are the same apart from the app:

- **Cursor.** Step 1 reads "Give Cursor Full Disk Access and Accessibility: in System Settings > Privacy & Security > Full Disk Access, add Cursor with + (or switch it on if it is already listed), then do the same in Privacy & Security > Accessibility." Step 3 reads "Quit Cursor completely (Cursor > Quit Cursor, not just closing the window) and open it again."
- **Claude Code.** The permissions go to the terminal app you run `claude` in, such as Terminal (in Applications > Utilities), iTerm2 or Ghostty. If you run `claude` in an editor's built-in terminal, such as VS Code's or Cursor's, they go to the editor. Setup checks the terminal it runs in, and when that terminal lacks both permissions, step 1 reads "Give your terminal app Full Disk Access and Accessibility: in System Settings > Privacy & Security > Full Disk Access, add the terminal app with + (or switch it on if it is already listed), then do the same in Privacy & Security > Accessibility. This terminal does not have it yet; do the same for each terminal app you run claude in, then quit and reopen the terminal." When it lacks only one, the step names only that one. The restart step reads "Start a new Claude Code session: sessions already running do not see the change."

With more than one client, setup lists every permission step first and every restart after them. With `--skip-backup`, or on a rerun that keeps the launcher you already granted, there is no launcher step. When setup has nothing new for you to do, the list says so.

[The backup guide](backup.md#granting-full-disk-access-to-the-launcher) has more on the launcher, and [the configuration guide](configuration.md#macos-permissions) explains why each permission goes where it does.

Check that it works
-------------------

Make sure WhatsApp is open, then ask your assistant:

```text
List my most recent WhatsApp chats.
```

It should call the `list_chats` tool and show your chats. If your client asks whether to allow the tool, allow it. Once it does, [the example prompts page](use-cases.md) has prompts to try next, from catching up on a chat to sending a reply.

If it does not work:

- **The assistant has no WhatsApp tools.** The client has not loaded the server. Check that you restarted the client after setup. In Claude Code, the `/mcp` command shows whether `whatsapp` is connected; `claude mcp get whatsapp` shows how it is registered.
- **The server fails to start, or the error mentions "operation not permitted".** The app that runs your client is missing Full Disk Access, or was not restarted after you granted it.
- **Anything else.** [The troubleshooting guide](troubleshooting.md) lists each error and its fix.

Sending really sends, so try it first on a chat with yourself. It needs a WhatsApp window open, and a message waits while you are busy in WhatsApp or have text in its message box, so leave both alone for ten seconds or so after asking. The server has no approval step of its own yet: agree the text with the assistant first, and keep your client's approval prompt on for `send_message`. [The safety model](safety.md) explains how a message is sent and what can stop it.

Upgrading
---------

With Homebrew:

```console
brew upgrade whatsapp-mcp
```

Your clients and the backup job run whatsapp-mcp through Homebrew's `bin` path, which stays the same across upgrades, so nothing needs reconfiguring and the backup launcher keeps its Full Disk Access grant. Restart your MCP client (or start a new Claude Code session) to run the new version.

The first backup after an upgrade updates the backup's format by itself if the new version needs it, so there is nothing to migrate by hand. A feature that is off by default stays off: photo copying, for example, starts only when you [turn it on](#optional-copy-your-photos). See [the backup guide](backup.md#upgrading-an-existing-backup).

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

`make setup` runs `make install` and then `whatsapp-mcp setup`. `make install` builds `whatsapp-mcp` and the backup launcher, `whatsapp-mcp-backup`, into your Go bin directory (`$(go env GOBIN)`, or `$(go env GOPATH)/bin` if `GOBIN` is not set). Setup then does the same three steps as above, with your clients pointing at the binary in that directory. Grant the permissions and check that it works as described above.

`make setup` runs whatsapp-mcp by its full path, so it works even if the Go bin directory is not on your `PATH`. To type `whatsapp-mcp` on its own later, for example to rerun setup, add that directory to your `PATH`. With zsh, the default shell on macOS:

```console
echo "export PATH=\"$(go env GOPATH)/bin:\$PATH\"" >> ~/.zshrc
```

Then open a new terminal window. If you set `GOBIN`, add that directory instead.

To upgrade, pull and reinstall:

```console
git pull
make install
```

### Building a binary you grant

macOS ties a Full Disk Access or Accessibility grant to the exact contents of an ad hoc signed binary, so a build you grant should change only when its code does. By default, `go build` stamps the commit and whether the clone has changes into the binary, and counts a file git does not track as a change: on a clean clone, adding one empty untracked file changed the built binary's hash (measured). Pass `-buildvcs=false` to leave that stamp out. `make install` does, and still stamps the version and commit through `-ldflags`, which `whatsapp-mcp --version` reports. A build of your own should do the same:

```console
CGO_ENABLED=1 go build -buildvcs=false -ldflags "-X 'github.com/swade1987/whatsapp-mcp/pkg/common.COMMIT=$(git rev-parse HEAD)'" -o whatsapp-mcp .
```

The backup launcher setup copied into the state directory is never replaced by a reinstall, so it keeps its Full Disk Access grant. It runs `whatsapp-mcp` from your Go bin directory, so if you later switch to Homebrew, see [the backup guide](backup.md#the-launcher-and-full-disk-access) to point it at the new path.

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

2. **Stop and remove the hourly backup job.**

   ```console
   launchctl bootout gui/$(id -u)/com.swade1987.whatsapp-mcp.backup
   rm ~/Library/LaunchAgents/com.swade1987.whatsapp-mcp.backup.plist
   ```

   If the job is not loaded, `launchctl bootout` reports an error; that is fine.

   If you [serve over HTTP](configuration.md#serving-over-http-from-a-launchagent), also stop that job with `whatsapp-mcp http uninstall`, and remove `~/Library/Application Support/whatsapp-mcp/bin/whatsapp-mcp`, or the binary you installed with `--in-place`, from the Full Disk Access and Accessibility lists.

3. **Delete whatsapp-mcp's state directory.** It holds your backup, the voice note transcripts, the model, the backup log and the backup launcher.

   This deletes your WhatsApp backup and every transcript, and cannot be undone. To keep the backup, first copy `backup.sqlite` somewhere private, as described in [the backup guide](backup.md#what-the-backup-is-for). If you turned on photo copying, the photos are in their own folder outside the state directory (`~/Pictures/WhatsApp` unless you chose another), which this step does not delete; see [the backup guide](backup.md#photos).

   ```console
   rm -rf ~/Library/Application\ Support/whatsapp-mcp
   ```

4. **Remove the program.**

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

5. **Revoke the permissions.** In System Settings > Privacy & Security > Full Disk Access, select `whatsapp-mcp-backup` and click **−**. The entry can stay in the list after the launcher file is gone, so remove it even though step 3 deleted the file. Then, only for apps you granted access just for whatsapp-mcp, remove them from Full Disk Access and Accessibility in the same way. Your terminal or another tool may still need them.
