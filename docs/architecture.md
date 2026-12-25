Architecture
============

whatsapp-mcp is one Go binary for macOS with commands such as `serve` and `backup`. `whatsapp-mcp serve` is the MCP server your MCP client starts and talks to over stdin and stdout, or, with `--http`, a long-running server that clients reach over local HTTP. `whatsapp-mcp backup` copies WhatsApp's messages into a private database, and an hourly launchd job runs it through a small launcher program. This page shows how the pieces fit, how a queued message is sent, and where each file lives on disk.

For the reasoning behind these choices, see [the design decisions page](design.md). For the guarantees they add up to, see [the safety model](safety.md).

Components
----------

```mermaid
flowchart LR
    client["MCP client<br/>(your AI assistant app)"]

    subgraph serve["whatsapp-mcp serve"]
        tools["tools<br/>pkg/commands/serve"]
        store["store<br/>pkg/store"]
        transcribe["transcribe<br/>pkg/transcribe"]
        draft["draft<br/>pkg/draft"]
        ax["ax (cgo)<br/>pkg/draft/ax"]
    end

    subgraph wa["WhatsApp desktop app"]
        db[("ChatStorage.sqlite<br/>ContactsV2.sqlite")]
        media["Message/ media files"]
        ui["WhatsApp window"]
    end

    subgraph tools_ext["Local tools"]
        ffmpeg["ffmpeg"]
        whisper["whisper-cli + model"]
    end

    subgraph state["~/Library/Application Support/whatsapp-mcp"]
        cache[("transcripts.sqlite")]
        queue[("outbox.sqlite")]
        lock["draft.lock<br/>send-queue.lock"]
    end

    macos["macOS: lsappinfo, ioreg, CoreAudio, open -g"]

    client -- "stdio (MCP)" --> tools
    tools --> store
    tools --> transcribe
    tools --> draft
    store -- "read-only" --> db
    transcribe -- "reads audio" --> media
    transcribe --> ffmpeg
    transcribe --> whisper
    transcribe --> cache
    draft --> store
    draft --> lock
    draft --> queue
    draft --> macos
    draft --> ax
    ax -- "Accessibility API" --> ui
```

| Component | What it does |
|---|---|
| `pkg/commands/serve` | Defines the nine MCP tools (`list_chats`, `read_chat`, `search_messages`, `find_contact`, `send_message`, `message_status`, `list_messages`, `update_message`, `cancel_message`) and the instructions the server sends to the client. See `tools.go`. It also runs the send queue's worker. |
| `pkg/store` | Opens WhatsApp's `ChatStorage.sqlite` and `ContactsV2.sqlite` read-only and answers every query. `list_chats` and `find_contact` show only the chats WhatsApp's own chat list shows (status sessions and broadcasts are left out). |
| `pkg/transcribe` | Turns voice notes into text with ffmpeg and whisper.cpp on your Mac, and caches each transcript so a note is transcribed once. |
| `pkg/draft` | The send queue and the sending procedure: every check, the cross-process locks, navigation, read-back, the press, pacing and confirmation. The package keeps its name from when it placed drafts. |
| `pkg/draft/ax` | The cgo layer over the macOS Accessibility API. It reads element attributes, presses chat-list rows and the send button, scrolls the chat list, and sets the message box's value. Nothing else. |
| `pkg/backup`, `pkg/commands/backup` | The `backup` command and the backup database it writes. |
| `pkg/commands/httpagent` | The `http` command: installs `serve --http` as a LaunchAgent from its own copy of the binary, prints the header clients send, and records the tokens of other machines that reach the server through a proxy (`http client`). `serve --http` itself is in `pkg/commands/serve/http.go`, and its client tokens in `clients.go`. See [the configuration guide](configuration.md#serving-over-http-from-a-launchagent). |
| `cmd/whatsapp-mcp-backup` | The launcher launchd runs every hour. It holds the Full Disk Access grant and starts `whatsapp-mcp backup` as a child process. |

How a tool call flows
---------------------

Reading is a straight line: the client calls `list_chats`, `read_chat`, `search_messages` or `find_contact`, the server queries WhatsApp's database through its read-only connection, and returns JSON. `read_chat` also asks `pkg/transcribe` about any voice notes in the page of messages. A voice note whose audio is on disk is looked up in the transcript cache and, on a miss, converted to 16 kHz WAV with ffmpeg and transcribed with `whisper-cli`. At most five uncached notes are transcribed per call; the rest come back as `pending` and are transcribed on a later read.

Message text and transcripts are capped at 4,000 characters in tool output, with ` [truncated]` marking a cut.

Sending is where the care goes, because it is the only thing that touches the WhatsApp app. It is split in two: the tools only queue and report, and a worker in the server sends.

| Tool | What it does |
|---|---|
| `send_message(chat_id, text)` | Checks that the message could ever be sent (non-empty text, a real chat the user can type into, a name no other chat shares), queues it, and returns at once with its id, state `queued` and the check-back hint. It never touches WhatsApp. A message that can never be sent is refused here and nothing is queued. |
| `message_status(id)` | The message's state, reason, times and check-back hint. |
| `list_messages()` | Every message still `queued` or `sending`, and every one finished in the last 24 hours, oldest first. |
| `update_message(id, text)` | Changes the text of a message that is still `queued`. It keeps its place in the queue. |
| `cancel_message(id)` | Withdraws a message that is still `queued`, so it is never sent. |

Each returns, per message: `id`, `state`, `chat_id`, `chat_name`, `text`, `reason`, `queued_at`, `send_pressed_at` (once the send button has been, or is about to be, pressed), `resolved_at` (once finished), and, while the message is `queued` or `sending`, `whatsapp_active_for_s` and `retry_after_s`.

Sending a message, step by step
-------------------------------

The worker sends a queued message through `Sender.Send` in `pkg/draft/send.go`. The steps and the reason for each are in [the safety model](safety.md#how-a-message-is-sent); this diagram shows the order and who is asked what. It stops at the first check that fails, and the queue then decides whether the message waits, is tried again or fails (see [the send queue](#the-send-queue)).

```mermaid
sequenceDiagram
    autonumber
    participant Q as send queue worker
    participant S as Sender (pkg/draft)
    participant DB as WhatsApp database (read-only)
    participant M as macOS
    participant L as draft.lock
    participant W as WhatsApp (Accessibility)

    Q->>DB: The chat's newest message id (the baseline)
    Q->>Q: Mark the message sending, then read its text
    Q->>S: Send(chat_id, text, record-the-press)
    Note over S: Refuse an empty text, an unknown, unlisted or unnamed chat, or a shared name
    S->>W: Connect; is there a window, and is the chat list showing?
    S->>M: Which app is frontmost? (lsappinfo)
    Note over S: Wait if that is unknown, or WhatsApp was frontmost within the last 10 seconds (mayNavigate)
    Note over S: WhatsApp in front now: the stricter steps described under the diagram
    S->>L: Take the exclusive lock
    Note over S: Repeat the window, chat list and mayNavigate checks under the lock
    S->>DB: The chat's saved draft, read twice, 2 seconds apart
    Note over S: Wait (this chat only) unless both reads agree and are empty or the message's text
    S->>W: Read the open chat's message box
    Note over S: The message's chat: wait (this chat only) if it holds other text
    Note over S: Another chat: go on only if its saved draft reads twice as exactly that text, else wait (every message)
    alt The chat is already open
        Note over S: No navigation
    else The chat has a phone number, and no text is left behind
        S->>M: open -g whatsapp://send?phone=DIGITS (after mayNavigate)
    else No phone number (groups and some contacts), or text is left behind
        S->>W: Find the row: Archived entry for an archived chat, scroll the list if needed (mayNavigate before each step)
        S->>W: Press the chat's row, then scroll back and press Back as needed
    end
    loop Up to 5 seconds
        S->>W: Read the open chat's title
    end
    Note over S: Stop if the title never matches. The message box is not touched
    loop For a 500 ms settle window
        S->>W: Read the message box
    end
    Note over S: Wait (this chat only) if the box holds other text at any read
    S->>DB: Text left behind: the chat left still has it as its saved draft? (logged; if not, switching stops)
    Note over S: mayNavigate; re-read the title; the box is still empty, or exactly the text
    S->>W: Set the message box's value (once, unless it already holds exactly the text)
    loop Up to 5 seconds
        S->>W: Read the message box back
    end
    loop Up to 5 seconds
        S->>W: Read the send button, pressing nothing
    end
    Note over S: Stop, taking the text back out, unless it shows as one pressable button
    Note over S: Last checks: not stopping, mayNavigate, the title, the box holds exactly the text
    S->>Q: Record the press (pressed_at) in outbox.sqlite
    Note over S: If the record fails, nothing is pressed
    Note over S: The last checks again; if one fails, take the record back
    S->>W: Press ChatBar_SendButton (AXPress)
    S->>L: Release the lock
    S-->>Q: Pressed, or why not
    Note over Q: Later passes look for the message in WhatsApp's database, after the baseline
```

If a check fails after the text is set and before the press, the box is emptied, but only while the chat is still open and its box holds exactly the text the server set. If it holds anything else, it is left alone, and the message fails with a warning to check the chat. Text the server found in the box rather than set is never emptied.

With WhatsApp in front of you, an attempt differs from the diagram (`pkg/draft/infront.go`; the rules are in [the safety model](safety.md#while-whatsapp-is-in-front-of-you)). `mayNavigate` then asks for a pause in keyboard and mouse input, and that no app is using a microphone, instead of 10 seconds in the background. The open chat's message box must be empty. Another chat is opened only by pressing a row already on screen, and the chat you were reading is opened again before the lock is released. The wait for the send button is 1 second.

A few things the diagram compresses:

- **The locks are file locks** (`flock`) in the state directory, so they hold across every `serve` process on your Mac, not only within one. Each MCP client session usually starts its own server process. `send-queue.lock` lets one process at a time work the queue; `draft.lock` serialises every use of the WhatsApp window. It keeps its name from the drafting builds, so an older server still running cannot race a newer one for the window.
- **The frontmost app is read from LaunchServices** (`/usr/bin/lsappinfo`) in a fresh process each time. If it cannot be determined, the code treats it as possibly WhatsApp. Each read that finds WhatsApp (or cannot tell) is recorded, in memory shared by the server's tool calls and its queue worker, as the last time WhatsApp was seen in front; `mayNavigate` (`pkg/draft/foreground.go`) lets nothing be opened or sent in the background within 10 seconds of it. A server counts WhatsApp as seen in front when it starts. Idle time (`HIDIdleTime` from `/usr/sbin/ioreg`) is read for the check-back hint, and, while WhatsApp is in front, by `mayNavigate`, to send only at a pause in your input. Whether any app is recording from a microphone comes from CoreAudio (`wa_mic_in_use` in `pkg/draft/ax`), and is read, by `mayNavigate` too, only while WhatsApp is in front.
- **Names are compared exactly**, after stripping the invisible left-to-right and right-to-left marks WhatsApp puts in some labels and the surrounding spaces. Your chat with yourself is the one whose title is not its name in the database ("You", with WhatsApp's own direction mark in front): `withOwnTitle` in `pkg/draft/send.go` works its title out from the name your address book holds for that chat's address, and the comparison with that title is as exact as any other.
- **The link is `open -g`**, which opens the chat without bringing WhatsApp forward. It only works for one-to-one chats with a known phone number. Everything else is opened by pressing its row in the chat list, which only exposes the rows currently on screen, so the server scrolls the list to bring a row into view. See [the limitations page](limitations.md#chats-far-down-the-chat-list).
- **The send button is found by its identifier**, `ChatBar_SendButton`, and must be the one such element, with the button role and `AXPress`. The server waits for it to show before recording the press, because it was not found on one of the first two live sends; see [the safety model](safety.md#the-send-button).
- **Text left in another chat is kept** only once WhatsApp has saved it as that chat's draft; see [the safety model](safety.md#leaving-text-in-another-chat).

The send queue
--------------

`send_message` records each message in `outbox.sqlite` in the state directory and returns at once; it never waits for WhatsApp. The old drafting builds' `drafts.sqlite` is never read, so nothing they queued for you to review is ever sent. The code is split across `pkg/draft/queue.go`, `queue_ops.go` and `queue_worker.go`.

A worker in each `serve` process looks at the queue every 5 seconds, and at once when a message is queued. One process at a time does the work, under `send-queue.lock`; another process that finds it held skips that pass. Each pass:

1. Deletes messages that finished over 7 days ago: the database holds their text.
2. Marks `failed` any message left `sending` with no press recorded, by a server that stopped mid-send. Its text may be in a message box, so it is never tried again.
3. Expires messages queued for over 24 hours.
4. Confirms each message whose send button was pressed (below). While any is still being confirmed, nothing else is sent.
5. Checks pacing: at least 5 seconds since the last press (`minSendGap`), and fewer than 30 presses in the last hour (`maxSendsPerHour`), counting every press recorded in the database whatever became of it. Otherwise every queued message waits, with the reason.
6. Makes at most one send attempt, on the oldest queued message of the first chat whose head may go (the head-of-line rule below). The attempt marks the message `sending`, with the baseline, in a write that applies only while it is `queued`, and only then reads its text.

The result of an attempt:

- **Pressed**: the message stays `sending` while it is confirmed.
- **The press returned an error**: the message may have gone, so it stays `sending` and is confirmed like any other. It is never pressed again.
- **A wait** (you using WhatsApp, text in a box, WhatsApp out of reach, the lock): the message goes back to `queued` with the reason.
- **Text may be left in a box, or the message can never be sent**: `failed` at once.
- **Anything else, with nothing pressed** (the send button not showing among them): back to `queued`, and tried again; the third failed try marks it `failed`. A wait does not count as a try.

The worker stops with the server: on shutdown it finishes the attempt in hand and records its result (an attempt stopped before the press goes back to the queue), and the server waits up to 15 seconds for it before closing the queue.

### Order and the head-of-line rule

- One send attempt at a time, across every chat and every server process.
- Messages to one chat go strictly in the order queued. A later message to a chat is not tried while an earlier one is queued; its reason says it waits for an earlier message.
- When the oldest queued message of a chat waits only because of text other than its own in that chat's message box or saved draft, it holds up that chat alone, and the pass moves on to the oldest message of the next chat. Text in another chat's open box that WhatsApp has saved as that chat's draft holds up nothing. Every other wait holds up the whole queue: the pass stops there, and every later message gets the same reason.

### Lifecycle and outcomes

A message moves `queued` → `sending` → `sent`, `unconfirmed` or `failed`. While `queued` it can also end `canceled` (by `cancel_message`) or `expired`.

| State | Meaning |
|---|---|
| `queued` | Waiting its turn. `reason` says what it waits for. `update_message` and `cancel_message` work. |
| `sending` | An attempt is under way, or the send button was pressed and the message is being confirmed. It can no longer be changed or canceled. |
| `sent` | A message from you with this text appeared in the chat after the press. |
| `unconfirmed` | The send button was pressed (or may have been), or the text left the box before the press, but no matching message appeared within 60 seconds. It may or may not have gone out; check the chat. It is never sent again. |
| `failed` | It could not be sent. `reason` says why, and whether its text may be left in the chat's message box. |
| `canceled` | Withdrawn with `cancel_message` while queued. |
| `expired` | Still queued 24 hours after it was queued. |

Before each attempt, the worker records the chat's highest message id (`ZWAMESSAGE.Z_PK`) as the baseline. A message is `sent` when a message you sent in that chat (`ZISFROMME`), with an id above the baseline, has the same text, ignoring surrounding white space and line-ending style. Not seen within 60 seconds (`confirmTimeout`) of the press, it is `unconfirmed`. A retry also checks first for the text after the first attempt's baseline, and if it is there the message is `sent` without another try (see [docs/safety.md](safety.md#sending-at-most-once)). How long WhatsApp takes to write a sent message to its database has not been measured.

Each queueing, press and outcome is logged with the message id, the chat id, the state and the durations from queueing to the press and to the outcome; never the text, the chat's name or the reason. A try that finds no send button also logs a `send button not found` line, with what stood around the message box instead ([the safety model](safety.md#the-send-button) lists what it holds).

### The check-back hint

For a message still `queued` or `sending`, the tools return `whatsapp_active_for_s` and `retry_after_s`:

- `whatsapp_active_for_s` is how long WhatsApp has been continuously in use (frontmost, with the Mac used in the last 20 seconds), as the worker has seen it, sampling every 5 seconds while messages are pending and every 30 seconds otherwise. It is 0 when WhatsApp is not in use.
- `retry_after_s` follows the Copernican (Lindy) rule: a wait is likely to last about as long again as it already has. For a queued message it is the longer of `whatsapp_active_for_s` and the time the message has waited; for a message being sent, the shortest hint. Either way it is kept between 60 and 1,800 seconds.

Backup data flow
----------------

The backup runs outside the MCP server. It needs no MCP client and does not touch the WhatsApp app, only its database. The full reference is [the backup guide](backup.md).

```mermaid
flowchart TD
    launchd["launchd<br/>(every hour, and at load)"]
    launcher["whatsapp-mcp-backup<br/>(holds Full Disk Access)"]
    cmd["whatsapp-mcp backup"]
    src[("WhatsApp's ChatStorage.sqlite<br/>and ContactsV2.sqlite")]
    bk[("backup.sqlite")]
    tr["transcribe<br/>(up to 20 new voice notes per run)"]
    cache[("transcripts.sqlite")]
    photos[("photos folder<br/>(only if turned on)")]
    log["backup.log"]

    launchd --> launcher
    launcher -- "spawns as a child,<br/>which inherits the grant" --> cmd
    cmd -- "read-only" --> src
    cmd -- "one IMMEDIATE transaction:<br/>upsert chats and messages,<br/>mark missing rows gone" --> bk
    cmd -- "copy downloaded photos,<br/>a folder per chat" --> photos
    cmd --> tr
    tr --> cache
    tr -- "fill empty transcripts only" --> bk
    cmd -- "one JSON line per run" --> log
```

In order, one run:

1. launchd starts `whatsapp-mcp-backup`. The launcher reads no arguments or environment of its own; the path of `whatsapp-mcp` is fixed when the launcher is built (`cmd/whatsapp-mcp-backup/main.go`). The child it starts inherits the environment launchd sets, including the `PATH` from the job's plist.
2. The launcher spawns `whatsapp-mcp backup` as a child, rather than replacing itself with it, so the child runs under the launcher's Full Disk Access grant.
3. `backup` opens WhatsApp's databases read-only. If Full Disk Access is missing, it records a `failed` run naming the launcher and the System Settings pane, and exits non-zero.
4. Inside one write transaction, it upserts every chat and message, saves the old text of any edited message to `message_text_history`, and marks rows WhatsApp no longer has with `gone_from_source_at`. Nothing is deleted; triggers abort any `DELETE` on the `chats` and `messages` tables. On any error the transaction rolls back.
5. After the copy commits, if the `backup-photos` file exists, it copies each downloaded photo not yet copied into the photos folder it names, one folder per chat, recording each in `messages.photo_copy_path`. A photo that fails is logged and retried next run; copying never fails the run. See [the backup guide](backup.md#photos).
6. It transcribes up to 20 voice notes that have no transcript yet, sharing the cache with `serve`. A transcription failure is logged and never fails the run.
7. It records counts in `backup_runs`, then, still holding the backup lock, writes `backup-snapshot.sqlite`, a complete copy for off-site backup tools. A snapshot failure is logged and never fails the run.
8. It writes a log line to `backup.log`.

Where state lives on disk
-------------------------

whatsapp-mcp reads one directory it does not own and writes to one it does, plus a photos folder if you turn on photo copying.

**WhatsApp's data, read only:** `~/Library/Group Containers/group.net.whatsapp.WhatsApp.shared/`

| Path | Used for |
|---|---|
| `ChatStorage.sqlite` | Chats, messages, the drafts WhatsApp saves for each chat (opened with `mode=ro`) |
| `ContactsV2.sqlite` | Phone numbers for contacts WhatsApp identifies by a private ID (opened with `mode=ro`) |
| `Message/...` | Voice note audio, read by ffmpeg for transcription, and downloaded photos, read by the backup to copy them |

**whatsapp-mcp's own state:** `~/Library/Application Support/whatsapp-mcp/`, created with mode 0700 so only your user can open it. `serve --state-dir` and `backup --state-dir` change it.

| Path | What it is |
|---|---|
| `transcripts.sqlite` | Voice note transcript cache, mode 0600. Shared by `serve` and `backup`. |
| `models/ggml-large-v3-turbo.bin` | The Whisper model (about 1.6 GB). |
| `draft.lock` | The cross-process lock every use of the WhatsApp window takes. Holds no data. |
| `outbox.sqlite` | The send queue, mode 0600: each message's chat, chat name, text, state, reason and times. Finished messages are deleted after 7 days. Shared by every `serve` process. |
| `send-queue.lock` | The lock that lets one process at a time work the send queue. Holds no data. |
| `drafts.sqlite`, `draft-queue.lock` | Left by drafting builds, if you ran one. Never read; safe to delete once no such server runs. |
| `backup.sqlite` | The backup, mode 0600. |
| `backup-snapshot.sqlite` | A complete copy of the backup, mode 0600, replaced after each run that worked. |
| `backup-photos` | Present only while photo copying is on; holds the absolute path of the photos folder. |
| `backup.log` | Output of the hourly backup job. |
| `whatsapp-mcp-backup` | The launcher launchd runs. Its Full Disk Access grant is tied to this exact file. |
| `bin/whatsapp-mcp` | Only when serving over HTTP without `--in-place`: the copy of whatsapp-mcp the server's LaunchAgent runs. Its Full Disk Access and Accessibility grants are tied to this exact build. |
| `http-token` | Only when serving over HTTP: the bearer token, mode 0600. |
| `http-clients/<name>.sha256` | Only when other machines reach the server through a proxy: the SHA-256 of each one's token, mode 0600. |
| `serve.log` | Only when serving over HTTP: the server's log. |

**The photos folder, only if you turn on photo copying:** `~/Pictures/WhatsApp` unless you chose another with `--photos-dir`. It is outside the state directory. Folders are mode 0700 and photos mode 0600. See [the backup guide](backup.md#photos).

**The launchd jobs:** `~/Library/LaunchAgents/com.swade1987.whatsapp-mcp.backup.plist`, and, only when serving over HTTP, `~/Library/LaunchAgents/com.mieubrisse.whatsapp-mcp.serve.plist`.

**Temporary files:** each transcription writes a WAV file to a fresh directory under the system temporary directory and removes it when done.

Logs from `serve` go to stderr, because stdout carries the MCP protocol. Your MCP client decides where stderr ends up; for the HTTP LaunchAgent, launchd writes them to `serve.log`.
