Architecture
============

whatsapp-mcp is one Go binary for macOS with commands such as `serve` and `backup`. `whatsapp-mcp serve` is the MCP server your MCP client starts and talks to over stdin and stdout, or, with `--http`, a long-running server that clients reach over local HTTP. `whatsapp-mcp backup` copies WhatsApp's messages into a private database, and an hourly launchd job runs it through a small launcher program. This page shows how the pieces fit, what `draft_message` checks before it touches WhatsApp, and where each file lives on disk.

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
        queue[("drafts.sqlite")]
        lock["draft.lock"]
    end

    macos["macOS: lsappinfo, ioreg, open -g"]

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
| `pkg/commands/serve` | Defines the nine MCP tools (`list_chats`, `read_chat`, `search_messages`, `find_contact`, `draft_message`, `draft_status`, `list_drafts`, `update_draft`, `cancel_draft`) and the instructions the server sends to the client. See `tools.go`. It also runs the draft queue's worker. |
| `pkg/store` | Opens WhatsApp's `ChatStorage.sqlite` and `ContactsV2.sqlite` read-only and answers every query. `list_chats` and `find_contact` show only the chats WhatsApp's own chat list shows (status sessions and broadcasts are left out). |
| `pkg/transcribe` | Turns voice notes into text with ffmpeg and whisper.cpp on your Mac, and caches each transcript so a note is transcribed once. |
| `pkg/draft` | The drafting procedure: every refusal check, the cross-process lock, navigation, and read-back verification. |
| `pkg/draft/ax` | The cgo layer over the macOS Accessibility API. It reads element attributes, presses chat-list rows, and sets the message box's value. Nothing else. |
| `pkg/backup`, `pkg/commands/backup` | The `backup` command and the backup database it writes. |
| `pkg/commands/httpagent` | The `http` command: installs `serve --http` as a LaunchAgent from its own copy of the binary, prints the header clients send, and records the tokens of other machines that reach the server through a proxy (`http client`). `serve --http` itself is in `pkg/commands/serve/http.go`, and its client tokens in `clients.go`. See [the configuration guide](configuration.md#serving-over-http-from-a-launchagent). |
| `cmd/whatsapp-mcp-backup` | The launcher launchd runs every hour. It holds the Full Disk Access grant and starts `whatsapp-mcp backup` as a child process. |

How a tool call flows
---------------------

Reading is a straight line: the client calls `list_chats`, `read_chat`, `search_messages` or `find_contact`, the server queries WhatsApp's database through its read-only connection, and returns JSON. `read_chat` also asks `pkg/transcribe` about any voice notes in the page of messages. A voice note whose audio is on disk is looked up in the transcript cache and, on a miss, converted to 16 kHz WAV with ffmpeg and transcribed with `whisper-cli`. At most five uncached notes are transcribed per call; the rest come back as `pending` and are transcribed on a later read.

Message text and transcripts are capped at 4,000 characters in tool output, with ` [truncated]` marking a cut.

Drafting is where the care goes, because it is the only tool that touches the WhatsApp app.

`draft_message`, step by step
-----------------------------

`draft_message` takes a `chat_id` and the draft `text`. It refuses at the first check that fails, and each refusal comes back to the client as an error that says what you or the assistant should do next, except the refusals that waiting fixes, which queue the draft instead (see [the draft queue](#the-draft-queue)). The order below is the order of the code in `pkg/draft/draft.go`. A queued draft goes through the same steps when the server places it.

```mermaid
sequenceDiagram
    autonumber
    participant C as MCP client
    participant D as draft (pkg/draft)
    participant DB as WhatsApp database (read-only)
    participant M as macOS
    participant L as draft.lock
    participant W as WhatsApp (Accessibility)

    C->>D: draft_message(chat_id, text)
    Note over D: Refuse if the text is empty
    D->>DB: Load the chat by id
    Note over D: Refuse if no chat has that id, if it is a status or broadcast session, or if it has no name
    D->>DB: Find listed chats with the same name
    Note over D: Refuse if another chat has the same name
    D->>W: Connect to the running app
    Note over D: Refuse if WhatsApp is not running or Accessibility is not granted
    D->>W: Is there a window, and is the chat list showing?
    Note over D: Refuse if there is no window, or no chat list (for example, WhatsApp is locked)
    D->>M: Which app is frontmost? (lsappinfo)
    opt WhatsApp is frontmost, or the frontmost app is unknown
        D->>M: Seconds since last keyboard or mouse input (ioreg)
        Note over D: Refuse (queue) if idle time cannot be read or is under 20 seconds
    end
    D->>L: Take the exclusive lock
    Note over D: Refuse if another draft holds it for more than 30 seconds
    Note over D: Repeat the window, chat list, frontmost and idle checks under the lock
    D->>W: Read the open chat's title
    alt The chat is already open
        Note over D: No navigation (the live message box is checked below)
    else Another chat must be opened
        D->>M: Which app is frontmost? (lsappinfo)
        Note over D: Refuse (queue) if WhatsApp is, or may be, frontmost, however idle the Mac is, or was within the last 10 seconds (mayNavigate)
    end
    alt The chat has a phone number, and is not open
        D->>DB: Does the chat have a saved, unsent draft? (read twice, 2 seconds apart)
        Note over D: Refuse if it has one, or one that cannot be read (the link would erase it); queue if the two reads differ
        D->>W: Read the open chat's message box
        Note over D: Refuse if it holds text (the link could erase it)
        Note over D: Repeat the frontmost, idle and mayNavigate checks
        D->>M: open -g whatsapp://send?phone=DIGITS (opens the chat in the background)
    else No phone number (groups and some contacts), and not open
        D->>DB: Does the chat have a saved, unsent draft? (read twice, 2 seconds apart)
        Note over D: Refuse if it has one, or one that cannot be read; queue if the two reads differ
        Note over D: Repeat the frontmost, idle and mayNavigate checks
        D->>W: Read the visible chat-list rows
        Note over D: Refuse if two visible rows have the chat's name
        opt Row not visible and the chat is archived
            D->>W: Press the Archived entry, then look for the row again
            Note over D: Refuse if the Archived entry is not visible
        end
        opt Row still not visible
            loop Up to 1,500 times, until the row shows or the list stops moving
                Note over D: Stop if WhatsApp is frontmost, or was in the last 10 seconds
                D->>W: Scroll the last visible row fully into view (AXScrollToVisible), read the rows again
            end
        end
        Note over D: Refuse if the row is still not visible
        Note over D: Repeat the frontmost, idle and mayNavigate checks
        D->>W: Press the chat's row
        opt The list was scrolled
            D->>W: Scroll it back until the row first on screen before is first again
        end
        opt The Archived list was opened above
            D->>W: Press the Archived list's Back button (best effort, also when the row was not found; skipped if WhatsApp is in front)
        end
    end
    loop Up to 5 seconds
        D->>W: Read the open chat's title
    end
    Note over D: Stop if the title never matches. The message box is not touched
    loop For a 500 ms settle window
        D->>W: Read the message box
    end
    Note over D: Refuse if the box holds text at any read (WhatsApp can restore a saved draft a moment after opening)
    D->>W: Re-read the title
    Note over D: Stop if WhatsApp switched chats
    D->>W: Set the message box's value (once)
    loop Up to 5 seconds
        D->>W: Read the message box back
    end
    Note over D: Fail if it never reads back exactly as the draft
    D->>W: Re-read the title
    Note over D: Fail, and warn the draft may be in the wrong chat, if WhatsApp switched chats
    D->>L: Release the lock
    D-->>C: id, state: placed, chat_id, chat_name, text, placed_text, verified: true
```

A few things the diagram compresses:

- **The lock is a file lock** (`flock`) on `draft.lock` in the state directory, so it serialises drafts across every `serve` process on your Mac, not only within one. Each MCP client session usually starts its own server process, and two drafts at once would race the single WhatsApp window.
- **The frontmost app is read from LaunchServices** (`/usr/bin/lsappinfo`) in a fresh process each time. If it cannot be determined, the code treats it as possibly WhatsApp. Each read that finds WhatsApp (or cannot tell) is recorded, in memory shared by the server's tool calls and its queue worker, as the last time WhatsApp was seen in front; `mayNavigate` (`pkg/draft/foreground.go`) opens no other chat within 10 seconds of it. A server counts WhatsApp as seen in front when it starts. Idle time is `HIDIdleTime` from `/usr/sbin/ioreg`, which counts keyboard and mouse input to the whole Mac.
- **Names are compared exactly**, after stripping the invisible left-to-right and right-to-left marks WhatsApp puts in some labels and the surrounding spaces.
- **The link is `open -g`**, which opens the chat without bringing WhatsApp forward. It only works for one-to-one chats with a known phone number. Everything else is opened by pressing its row in the chat list, which only exposes the rows currently on screen, so drafting scrolls the list to bring a row into view. See [the limitations page](limitations.md#chats-far-down-the-chat-list).

The draft queue
---------------

`draft_message` never makes the assistant wait for you to stop using WhatsApp. It records every draft in `drafts.sqlite` in the state directory, gives it an id, and tries to place it at once, unless an earlier draft for the same chat is still queued or placed. If the attempt is refused only because you are using WhatsApp, because a message box holds text, or because another draft is in progress, the draft stays queued and `draft_message` returns at once with state `queued`. Any other refusal is returned as an error and nothing is queued. The code is `pkg/draft/queue.go`.

A worker in each `serve` process looks at the queue every 5 seconds. One process at a time does the work, under `draft-queue.lock`, which `draft_message`, `update_draft` and `cancel_draft` also take, so a draft is never placed twice. The code is split across `queue.go`, `queue_ops.go` and `queue_worker.go`. Each pass:

1. Marks `failed` any draft left mid-placement by a server that stopped. Its text may be in a message box, so it is never placed again.
2. Expires drafts queued for over 24 hours, and stops watching drafts placed over 72 hours ago with no outcome (`expired`; such a draft may still be in the box).
3. Decides the outcome of each placed draft (below).
4. Empties the message box of each canceled draft that is still to be emptied, if you are not using WhatsApp.
5. Places what it can, oldest first, through `Draft` (or `Replace`, for an update to a placed draft) in `pkg/draft/draft.go`: only the oldest queued draft of each chat, and only in a chat with no draft placed or box still to be emptied. It stops at the first one that finds you using WhatsApp; one that waits only because it would open another chat while WhatsApp is in front, or just was, is passed over, so a draft for the chat already open is still placed. A placement marks the draft `placing` before it reads the text to place. A refusal that waiting fixes leaves the draft queued; so does WhatsApp not running, having no window, being locked, or Accessibility not being granted. A refusal waiting cannot fix (`ErrCannotPlace`), or a draft that was set but did not verify, marks it `failed` with the error as its reason. Any other refusal, made before anything was set, is tried again on later passes, three tries in all, then marks it `failed`. An update that fails leaves the earlier text in the box, and the draft `placed` with its earlier text.

`update_draft` and `cancel_draft` wait up to 30 seconds for `draft-queue.lock`. If it is still held, a draft that is only queued (not in any message box) is changed or canceled anyway, by one database write that applies only while the draft is still `queued`; anything else is refused with nothing changed and a time to try again.

The worker stops with the server: on shutdown it finishes or abandons the draft in hand (a draft stopped before its text was set goes back to the queue), and the server waits up to 10 seconds for it before closing the queue.

### Lifecycle and outcomes

A draft moves `queued` → `placed` → `sent`, `sent_edited`, `cleared` or `expired`. It can also end `canceled` (by `cancel_draft`) or `failed`. `update_draft` on a placed draft puts it back to `queued` until its new text is placed, or straight back to `placed` with the new text when that can happen at once; [the safety model](safety.md#changing-a-placed-draft) gives the rules for changing or emptying a box the server wrote to.

When it places a draft, the server records the chat's highest message id (`ZWAMESSAGE.Z_PK`). After that, each pass:

- **`sent`**: a message you sent in that chat (`ZISFROMME`), with an id above the recorded one, has the text the server last placed, ignoring surrounding spaces.
- Otherwise it reads the chat's message box: the live box through Accessibility when that chat is the one open in WhatsApp, else the draft WhatsApp saved for the chat (`ZSAVEDINPUT`). When the box has read empty for 15 seconds in a row (WhatsApp may save a chat's draft a moment after you leave it):
  - **`sent_edited`**: you sent at least one message in the chat since the draft was placed, with other text, most likely the draft after you edited it;
  - **`cleared`**: you sent nothing.

What this cannot tell apart, or has not been measured:

- Clearing the draft and sending something unrelated reads as `sent_edited`.
- Sending the draft from your phone while the Mac's box still holds it reads as `sent` once the message syncs; the box keeps the text.
- Whether WhatsApp keeps a draft placed through Accessibility as a saved draft when you leave the chat has not been measured. If it does not, the draft is gone from the box, and it reads as `cleared`, which is what happened to it.
- Whether a sent message's `ZTEXT` always equals the box's text byte for byte has not been measured; if WhatsApp changes the text on sending, a sent draft reads as `sent_edited`.
- An unreadable saved draft is not an empty box, so such a draft stays `placed` until it expires.

Each placement and outcome is logged with the draft id, the chat id and the durations from queueing to placement and from placement to the outcome (never the text or the chat's name), so the hint below can be checked against real waits.

### The check-back hint

`draft_message`, `draft_status` and `list_drafts` return, for a draft still queued or placed, `whatsapp_active_for_s` and `retry_after_s`:

- `whatsapp_active_for_s` is how long WhatsApp has been continuously in use (frontmost, with the Mac used in the last 20 seconds), as the worker has seen it, sampling every 5 seconds whatever the queue holds. It is 0 when WhatsApp is not in use.
- `retry_after_s` follows the Copernican (Lindy) rule: a wait is likely to last about as long again as it already has. For a queued draft it is the longer of `whatsapp_active_for_s` and the time the draft has waited; for a placed draft, the time since it was placed. Either way it is kept between 60 and 1,800 seconds.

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
| `ChatStorage.sqlite` | Chats, messages, saved drafts (opened with `mode=ro`) |
| `ContactsV2.sqlite` | Phone numbers for contacts WhatsApp identifies by a private ID (opened with `mode=ro`) |
| `Message/...` | Voice note audio, read by ffmpeg for transcription, and downloaded photos, read by the backup to copy them |

**whatsapp-mcp's own state:** `~/Library/Application Support/whatsapp-mcp/`, created with mode 0700 so only your user can open it. `serve --state-dir` and `backup --state-dir` change it.

| Path | What it is |
|---|---|
| `transcripts.sqlite` | Voice note transcript cache, mode 0600. Shared by `serve` and `backup`. |
| `models/ggml-large-v3-turbo.bin` | The Whisper model (about 1.6 GB). |
| `draft.lock` | The cross-process draft lock. Holds no data. |
| `drafts.sqlite` | The draft queue, mode 0600: each draft's chat, text, state and times. Finished drafts are deleted after 7 days. Shared by every `serve` process. |
| `draft-queue.lock` | The lock that lets one process at a time place a queued draft. Holds no data. |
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
