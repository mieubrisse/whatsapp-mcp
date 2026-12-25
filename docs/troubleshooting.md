Troubleshooting
===============

This page lists the errors whatsapp-mcp can show you, what each one means, and how to fix it. Every message below is quoted from the code. Parts in angle brackets, such as `<path>` or `<name>`, stand for values that change from case to case.

If your problem is not here, check [the limitations page](limitations.md), which lists what whatsapp-mcp cannot do by design, and [the FAQ](faq.md). If neither covers it, [collect the details below](#collecting-information-for-a-bug-report) and open a bug report.

Where errors appear
-------------------

- **Tool errors** (a message that can never be sent, a chat that cannot be found) come back to your AI assistant as the result of the tool call. Most clients show them in the conversation.
- **Startup errors** stop `whatsapp-mcp serve` before your client can use it. The client then reports that the server failed to start or disconnected, and the reason is in the client's MCP server log as a JSON line with `"msg":"application error"`. Where that log lives depends on the client; see [the configuration guide](configuration.md).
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

macOS grants Full Disk Access and Accessibility to an app, and whatsapp-mcp runs with whatever its parent app holds. For the MCP server, that is the app that runs your MCP client: your terminal app for a command-line client such as Claude Code, or the client app itself for Claude Desktop or Cursor. For the hourly backup, it is the backup launcher. [The configuration guide](configuration.md) has the details for each client.

### The server does not start: "operation not permitted"

```text
whatsapp database: open <home>/Library/Group Containers/group.net.whatsapp.WhatsApp.shared/ChatStorage.sqlite: operation not permitted
```

**What it means:** the app that runs your MCP client does not have Full Disk Access, so macOS refuses to let the server open WhatsApp's database. The server stops, and none of the tools work.

**Fix:** open System Settings > Privacy & Security > Full Disk Access, add the app that runs your MCP client (or switch it on if it is already listed), then quit and reopen that app so the grant takes effect.

### The server does not start: "no such file or directory"

```text
whatsapp database: open <home>/Library/Group Containers/group.net.whatsapp.WhatsApp.shared/ChatStorage.sqlite: no such file or directory
```

**What it means:** WhatsApp's database is not where the WhatsApp app for Mac keeps it. Usually the app is not installed, or it has never been opened and signed in on this Mac user account.

**Fix:** install the WhatsApp app for Mac, open it, sign in and let it load your chats, then restart your MCP client. WhatsApp Web and other WhatsApp clients do not work; see [the limitations page](limitations.md#only-the-whatsapp-app-for-mac-not-whatsapp-web). If you pass `--container-dir` to `serve`, check that the path is right.

### Messages wait: Accessibility

```text
waiting for WhatsApp: this server may not use Accessibility: grant Accessibility to the app that runs it (System Settings > Privacy & Security > Accessibility) and restart it; the message waits until then
```

**What it means:** reading works, but macOS blocks the Accessibility calls that sending needs to find WhatsApp's message box and send button. Queued messages wait; nothing is lost.

**Fix:** do what the message says. Add the app that runs the server (your MCP client app, or the server's own binary if you serve over HTTP) in System Settings > Privacy & Security > Accessibility, switch it on, then quit and reopen it so it picks up the new grant.

### The backup fails: Full Disk Access

```text
cannot read WhatsApp's data: macOS Full Disk Access is missing. Grant it to <home>/Library/Application Support/whatsapp-mcp/whatsapp-mcp-backup (the hourly job) in System Settings > Privacy & Security > Full Disk Access, or run the backup from an app that has it: whatsapp database: open <home>/Library/Group Containers/group.net.whatsapp.WhatsApp.shared/ChatStorage.sqlite: operation not permitted
```

**What it means:** the hourly backup job's launcher has no Full Disk Access grant. A launchd job does not inherit your terminal's or MCP client's grant. A grant also stops working when the launcher file is rebuilt, moved or replaced.

**Fix:** grant Full Disk Access to the launcher at the path in the message, as described in [the backup guide](backup.md#granting-full-disk-access-to-the-launcher), then run the job once to check: `launchctl kickstart -k gui/$(id -u)/com.swade1987.whatsapp-mcp.backup` (or `make backup-now` from a clone of this repository).

Voice notes
-----------

`read_chat` returns a `transcript_status` for each voice note it could not transcribe. Two of the values are not errors:

- `pending`: `read_chat` transcribes at most five new voice notes per call. Read the chat again to continue.
- `not_downloaded`: WhatsApp has not downloaded the audio to your Mac. Play the voice note in WhatsApp, then read the chat again.

The rest start with `unavailable:` and give a reason.

### "unavailable: ffmpeg not found" or "unavailable: whisper-cli not found"

**What it means:** the server could not find `ffmpeg` or `whisper-cli` on the `PATH` it was started with. The tools may not be installed, or your MCP client may start the server with a shorter `PATH` than your terminal has. Apps opened from the Dock or Finder often do not include Homebrew's `/opt/homebrew/bin`.

**Fix:** install the tools with `brew install ffmpeg whisper.cpp`. If they are installed and the error persists, set `PATH` for the server in your client's configuration so it includes the directory `which ffmpeg` prints; see [the configuration guide](configuration.md). Then restart the client.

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
| `chat <id> is the user's own, which WhatsApp titles "<name> (You)", and chat <id> has that name too, ...` | Rename the other chat in WhatsApp, or send it yourself. |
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
| `waiting for WhatsApp: this server may not use Accessibility: ...` | Grant Accessibility to the app that runs the server, and restart it. See [the configuration guide](configuration.md#macos-permissions). |
| `waiting for WhatsApp: WhatsApp's window closed while sending ...` | Open a WhatsApp window. |
| `try <n> of 3 failed, and it is tried again: ...` | WhatsApp did not cooperate on one try, for example it did not open the chat in time. Nothing was pressed. After three tries it fails with the reason. |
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
| `... The text was set in chat "<name>"'s message box and <why>, so it may still be there: ask the user to check the chat. ...` | A check failed after the text was set, and the box held something other than exactly that text, so it was left alone. Check the chat, and clear the text if it is there. |
| `chat "<name>" is not visible in WhatsApp's chat list, even after scrolling it; ...` | Groups, and chats WhatsApp has no phone number for, can only be opened from rows on screen. The server scrolls the chat list to look for the row, but gives up at the end of the list or after 1,500 scrolls (about 3,000 rows). Open or pin the chat, then queue the message again. See [the limitations page](limitations.md#chats-far-down-the-chat-list). |
| `more than one visible chat in WhatsApp's list is named "<name>"; refusing rather than guessing. ...` | Two rows on screen have the same name. Send it yourself, or rename one. |
| `chat "<name>" is archived and WhatsApp's Archived entry is not visible; ...` | Scroll to the Archived entry at the top of the chat list, or unarchive the chat, then queue it again. See [the limitations page](limitations.md#archived-chats-need-whatsapp-in-english) if WhatsApp is not in English. |
| `gave up after 3 tries: WhatsApp did not open chat "<name>" within 5s ...` | WhatsApp did not show the chat in time, three times. Open the chat yourself, then queue the message again. If it is your chat with yourself, check that your own number is saved under one name; see [the limitations page](limitations.md#your-chat-with-yourself). |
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

### `"msg":"backup: photos folder unavailable; no photos copied this run"`

**What it means:** this is a warning. The messages were backed up, but the backup could not create or open the photos folder, so it copied no photos. The `cause` field says why. The usual reason is a folder on an external or network drive that is not connected. Nothing is lost: the photos are copied on the first run after the folder is available again.

**Fix:** connect the drive, or check that you can create the folder yourself. To use another folder, run setup with `--backup-photos --photos-dir <folder>`, as described in [the backup guide](backup.md#photos).

### `"msg":"backup: could not make the photos folder private"`

**What it means:** this is a warning. The backup could not set the photos folder so that only your user can open it (mode 0700), for example because it is on a network share or a drive that does not support that. The `cause` field says why. Copying carries on, but other users of this Mac, or of the share, may be able to open your photos.

**Fix:** if that matters to you, choose a folder on your Mac's own disk with `--backup-photos --photos-dir <folder>`, as described in [the backup guide](backup.md#photos).

### `"msg":"backup: copy photo"` and other warnings about one photo

The others are `backup: create photo folder`, `backup: record photo copy`, `backup: set photo time` and `backup: list photos to copy`.

**What it means:** this is a warning, and nothing is lost. The messages were backed up, and so were the other photos. The `message_id` field says which photo, as a row in the backup's `messages` table, and `cause` or `error` gives the reason. A photo that was not copied or not recorded is tried again on the next run. After `backup: set photo time`, the photo was copied but its modified time was not set to the time it was sent, so it may sort out of order in Finder; it is not retried. `backup: list photos to copy` means the run could not list the photos to copy, so it copied none, and the next run tries again.

**Fix:** usually nothing. If the same photo fails on every run, check the `cause`: a full disk or a folder you cannot write to are the likely reasons. See [the backup guide](backup.md#photos).

### Photos are not appearing in the folder

Check these in order:

- **Copying is on.** Run `whatsapp-mcp setup --skip-model --skip-clients --skip-backup`. Its output says whether backups copy photos and to which folder. If it says they do not, turn copying on as described in [the backup guide](backup.md#photos).
- **A backup has run since you turned it on.** Look for `photos_copied` on the latest `"msg":"backup complete"` line in `backup.log`, as described in [Check photos are being copied](backup.md#check-photos-are-being-copied).
- **WhatsApp has downloaded the photo.** Only photos on this Mac can be copied. Open the photo in WhatsApp once to download it; the next backup copies it.
- **You did not delete or move it from the folder.** Each photo is copied once. A photo you deleted or moved out of the folder is not copied again.
- **The drive is connected**, if the folder is on an external or network drive. See [the folder warning](#msgbackup-photos-folder-unavailable-no-photos-copied-this-run) above.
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

### `whatsapp-mcp http headers: no token yet; run whatsapp-mcp http install first`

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
4. **MCP client:** which one runs the server, and its version.
5. **What happened:** the exact error or refusal message, copied in full. The messages on this page are matched by their wording, so a paraphrase makes the cause harder to find.
6. **Steps to reproduce:** what you or the assistant did, ideally starting from a fresh client session.
7. **What you expected.**
8. **Logs:** for the server, the lines from your MCP client's server log around the failure. For the backup, the last few lines of `~/Library/Application Support/whatsapp-mcp/backup.log`, the output of `launchctl print gui/$(id -u)/com.swade1987.whatsapp-mcp.backup`, and the latest rows of `backup_runs`:

   ```console
   sqlite3 -readonly "file:$HOME/Library/Application Support/whatsapp-mcp/backup.sqlite?mode=ro" \
     "SELECT run_id, started_at, status, version, error FROM backup_runs ORDER BY run_id DESC LIMIT 5;"
   ```

Issues are public. Before you paste anything, remove message text, contact and chat names, and phone numbers. Errors and logs can contain all of them: a send error quotes the chat's name, `message_status` and `list_messages` return the message text, and your MCP client's log can hold whole tool results, which means message content. Paths in logs and in `launchctl print` output also contain your macOS username. Replace each with a made-up value.

To report a security problem, such as a way around the sending safeguards, do not open an issue. Follow [the security policy](https://github.com/swade1987/whatsapp-mcp/blob/main/SECURITY.md) instead.
