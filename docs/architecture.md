Architecture
============

whatsapp-mcp is one Go binary for macOS with commands such as `serve`, `connect` and `backup`. `whatsapp-mcp serve` is the MCP server. By default a launchd job keeps one running over HTTP on a loopback address, started through a small launcher program that holds its macOS permissions, and your MCP clients connect to it: Claude Code directly, other clients through `whatsapp-mcp connect`, a stdio bridge. With `setup --stdio`, each client starts its own `serve` over stdin and stdout instead. `whatsapp-mcp backup` copies WhatsApp's messages into a private database, and an hourly launchd job runs it through another copy of the launcher. This page shows how the pieces fit, what `draft_message` checks before it touches WhatsApp, how the draft queue works, and where each file lives on disk.

For the reasoning behind these choices, see [the design decisions page](design.md). For the guarantees they add up to, see [the safety model](safety.md).

Components
----------

```mermaid
flowchart LR
    cc["Claude Code"]
    other["Claude Desktop, Cursor<br/>(any stdio client)"]
    helper["whatsapp-mcp headers<br/>(headersHelper)"]
    bridge["whatsapp-mcp connect<br/>pkg/commands/connect"]
    launchd["launchd<br/>com.swade1987.whatsapp-mcp.server"]
    launcher["whatsapp-mcp-server<br/>(launcher, holds the permissions)"]

    subgraph serve["whatsapp-mcp serve --http 127.0.0.1:47613"]
        http["HTTP guard: token, Host, no browsers<br/>pkg/commands/serve/http.go"]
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
        token["http-token"]
        cache[("transcripts.sqlite")]
        lock["draft.lock"]
        queue[("drafts.sqlite<br/>draft-queue.lock")]
    end

    macos["macOS: lsappinfo, ioreg, open -g"]

    launchd -- "starts at login, keeps alive" --> launcher
    launcher -- "spawns as a child,<br/>which runs under its grants" --> http
    cc -- "runs for the token" --> helper
    helper -- "reads" --> token
    cc -- "HTTP (MCP) + bearer token" --> http
    other -- "stdio (MCP)" --> bridge
    bridge -- "reads" --> token
    bridge -- "HTTP (MCP) + bearer token" --> http
    http --> tools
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

With `--stdio` there is no launchd job, launcher, bridge or HTTP guard: each client starts `whatsapp-mcp serve` and talks to `tools` over stdin and stdout, and the client's app holds the permissions.

| Component | What it does |
|---|---|
| `pkg/commands/serve` | Defines the nine MCP tools (`list_chats`, `read_chat`, `search_messages`, `find_contact`, `draft_message`, `draft_status`, `list_drafts`, `update_draft`, `cancel_draft`) and the instructions the server sends to the client. See `tools.go`. It also runs the draft queue's worker for as long as the server runs. |
| `pkg/store` | Opens WhatsApp's `ChatStorage.sqlite` and `ContactsV2.sqlite` read-only and answers every query. `list_chats` and `find_contact` show only the chats WhatsApp's own chat list shows (status sessions and broadcasts are left out). Both order chats by the chat's last-message time (falling back to WhatsApp's last-message date when there is no message row), not by that date alone, which WhatsApp sets far in the future for pinned chats. |
| `pkg/transcribe` | Turns voice notes into text with ffmpeg and whisper.cpp on your Mac, and caches each transcript so a note is transcribed once. |
| `pkg/draft` | The drafting procedure: every refusal check, the cross-process locks, navigation, and read-back verification. It also holds the draft queue (`queue.go`, `queue_ops.go`, `queue_worker.go`), which keeps drafts that must wait, places them, and watches what became of each. |
| `pkg/draft/ax` | The cgo layer over the macOS Accessibility API. It reads element attributes, presses chat-list rows, and sets the message box's value. Nothing else. |
| `pkg/backup`, `pkg/commands/backup` | The `backup` command and the backup database it writes. |
| `pkg/commands/serve/http.go`, `lazy_store.go` | `serve --http`: the HTTP listener and its guard, which refuses requests without the bearer token, with browser headers, or with an unexpected `Host`. WhatsApp's data is opened at the first tool call, not at startup, and again at each call until it can be, so the server stays up while it waits for Full Disk Access. |
| `pkg/localhttp` | What the server and its clients share: the default address, the `/mcp` path, the loopback rule, and creating and reading the token file. It imports nothing that opens WhatsApp's data. |
| `pkg/commands/connect` | `whatsapp-mcp connect`, the stdio bridge. It forwards each message from the client to the server over its own short HTTP connection, and answers a request it cannot forward with an error saying how to fix it. It does not import `pkg/store` or `pkg/draft`. |
| `pkg/commands/headers` | `whatsapp-mcp headers`, which prints the `Authorization` header for Claude Code's `headersHelper`. |
| `cmd/whatsapp-mcp-backup` | The launcher. It picks what to run from its own file name: as `whatsapp-mcp-server`, which launchd keeps running, it starts `whatsapp-mcp serve --http 127.0.0.1:47613`; as `whatsapp-mcp-backup`, which launchd runs every hour, it starts `whatsapp-mcp backup`. Either way it starts the command as a child process, so the child runs under the launcher's grants. |

How a tool call flows
---------------------

Reading is a straight line: the client calls `list_chats`, `read_chat`, `search_messages` or `find_contact`, the server queries WhatsApp's database through its read-only connection, and returns JSON. `read_chat` also asks `pkg/transcribe` about any voice notes in the page of messages. A voice note whose audio is on disk is looked up in the transcript cache and, on a miss, converted to 16 kHz WAV with ffmpeg and transcribed with `whisper-cli`. At most five uncached notes are transcribed per call; the rest come back as `pending` and are transcribed on a later read.

Message text and transcripts are capped at 4,000 characters in tool output, with ` [truncated]` marking a cut.

With the local server, a tool call from Claude Desktop or Cursor passes through the bridge first; Claude Code skips the bridge and sends the same HTTP request itself, with the header `whatsapp-mcp headers` printed:

```mermaid
sequenceDiagram
    participant C as Claude Desktop or Cursor
    participant B as whatsapp-mcp connect
    participant T as http-token
    participant S as whatsapp-mcp serve --http
    participant DB as WhatsApp database (read-only)

    C->>B: tools/call list_chats (stdio)
    B->>T: Read the token (refused if others can read the file)
    alt No token, or the file is refused
        B-->>C: Error saying what to run, with a link to troubleshooting
    else
        B->>S: POST /mcp with the token in an Authorization header
        alt Nothing listening
            B-->>C: Error saying how to start the server
        else Request with Origin or Sec-Fetch-Site, or another Host
            S-->>B: 403
            B-->>C: Error
        else Missing or wrong token
            S-->>B: 401
            B-->>C: Error saying to run setup
        else Admitted
            S->>DB: Open WhatsApp's data, if not yet open
            alt Full Disk Access is missing
                S-->>B: Tool error naming the launcher and the permission
            else
                S->>DB: Query
                S-->>B: Result
            end
            B-->>C: The server's reply (stdio)
        end
    end
```

The server keeps no session between requests, so the bridge opens a new connection for each one, and a request after a server restart works without restarting the client. The bridge reads the token for each request too, so a token replaced by setup takes effect without restarting the client.

Drafting is where the care goes, because `draft_message`, `update_draft` and `cancel_draft` are the only tools that touch the WhatsApp app. `draft_status` and `list_drafts` only read the draft queue.

`draft_message`, step by step
-----------------------------

`draft_message` takes a `chat_id` and the draft `text`. It stops at the first check that fails. A check that waiting can fix (you are using WhatsApp, a message box holds text, another draft is in progress) queues the draft instead of refusing it; see [the draft queue](#the-draft-queue). Every other refusal comes back to the client as an error that says what you or the assistant should do next. The order below is the order of the code in `pkg/draft/draft.go`, and a queued draft goes through the same steps when the server places it.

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
        Note over D: Wait (queue) if idle time cannot be read or is under 3 minutes
    end
    D->>L: Take the exclusive lock
    Note over D: Wait (queue) if another draft holds it for more than 30 seconds
    Note over D: Repeat the window, chat list, frontmost and idle checks under the lock
    D->>W: Read the open chat's title
    alt The chat is already open
        Note over D: No navigation (the live message box is checked below)
    else Another chat must be opened
        Note over D: Wait (queue) if WhatsApp is, or may be, frontmost, however idle the Mac is, or was in the last 10 seconds (mayNavigate)
    end
    alt The chat has a phone number
        D->>DB: Read the chat's saved, unsent draft twice, 2 seconds apart
        Note over D: Wait (queue) if the reads differ, or if it has one, or one that cannot be read (the link would erase it)
        D->>W: Read the open chat's message box
        Note over D: Wait (queue) if it holds text (the link could erase it)
        Note over D: Repeat the in-use and mayNavigate checks
        D->>M: open -g whatsapp://send?phone=DIGITS (opens the chat in the background)
    else No phone number (groups and some contacts)
        D->>DB: Read the chat's saved, unsent draft twice, 2 seconds apart
        Note over D: Wait (queue) if the reads differ, or if it has one, or one that cannot be read
        Note over D: Repeat the in-use and mayNavigate checks
        D->>W: Read the visible chat-list rows
        Note over D: Refuse if two visible rows have the chat's name
        opt Row not visible and the chat is archived
            D->>W: Press the Archived entry, then look for the row again
            Note over D: Refuse if the Archived entry is not visible
        end
        opt Row still not visible
            loop Up to 1,500 times or 15 seconds, until the row shows or the list stops moving
                Note over D: Stop and wait (queue) if WhatsApp is, or was in the last 10 seconds, frontmost
                D->>W: Scroll the last visible row fully into view (AXScrollToVisible), read the rows again
            end
        end
        Note over D: Refuse if the row is still not visible
        Note over D: Repeat the in-use and mayNavigate checks
        D->>W: Press the chat's row
        opt The list was scrolled
            D->>W: Scroll it back until the row first on screen before is first again (at most 15 seconds)
        end
        opt The Archived list was opened above
            D->>W: Press the Archived list's Back button (best effort, also when the row was not found; skipped if the user is in WhatsApp)
        end
    end
    loop Up to 5 seconds
        D->>W: Read the open chat's title
    end
    Note over D: Stop if the title never matches. The message box is not touched
    loop For a 500 ms settle window
        D->>W: Read the message box
    end
    Note over D: Wait (queue) if the box holds text at any read (WhatsApp can restore a saved draft a moment after opening)
    D->>W: Re-read the title
    Note over D: Stop if WhatsApp switched chats
    Note over D: Repeat the in-use check, and read the box once more (wait if it now holds text)
    D->>W: Set the message box's value (once)
    loop Up to 5 seconds
        D->>W: Read the message box back
    end
    Note over D: Fail if it never reads back exactly as the draft
    D->>W: Re-read the title
    Note over D: Fail, and warn the draft may be in the wrong chat, if WhatsApp switched chats
    D->>L: Release the lock
    D-->>C: id, state: placed, chat_id, chat_name, text, verified: true
```

A few things the diagram compresses:

- **The lock is a file lock** (`flock`) on `draft.lock` in the state directory, so it serialises drafts across every `serve` process on your Mac, not only within one. With `--stdio`, each MCP client session usually starts its own server process; with the local server, sessions share one process, and requests from several of them can still arrive at once. Two drafts at once would race the single WhatsApp window. The queue takes a second lock, `draft-queue.lock`, around each placement (see [the draft queue](#the-draft-queue)).
- **The frontmost app is read from LaunchServices** (`/usr/bin/lsappinfo`) in a fresh process each time. If it cannot be determined, the code treats it as possibly WhatsApp. Each read that finds WhatsApp (or cannot tell) is recorded in the server process's memory as the last time WhatsApp was seen in front, and `mayNavigate` (`pkg/draft/foreground.go`) opens no other chat within 10 seconds of it. A server counts WhatsApp as seen in front when it starts. Idle time is `HIDIdleTime` from `/usr/sbin/ioreg`, which counts keyboard and mouse input to the whole Mac.
- **Names are compared exactly**, after stripping the invisible left-to-right and right-to-left marks WhatsApp puts in some labels and the surrounding spaces.
- **The link is `open -g`**, which opens the chat without bringing WhatsApp forward. It only works for one-to-one chats with a known phone number. Everything else is opened by pressing its row in the chat list, which only exposes the rows currently on screen, so drafting scrolls the list to bring a row into view. See [the limitations page](limitations.md#chats-far-down-the-chat-list).

The draft queue
---------------

`draft_message` never makes the assistant wait for you to stop using WhatsApp. It records every draft in `drafts.sqlite` in the state directory, gives it an id, and tries to place it at once, unless an earlier draft for the same chat is still queued or placed. If the attempt is refused only because you are using WhatsApp, because a message box holds text, or because another draft is in progress, the draft stays queued and `draft_message` returns at once with state `queued`. Any other refusal is returned as an error and nothing is queued.

A worker in each `serve` process looks at the queue every 5 seconds. One process at a time does the work, under `draft-queue.lock`, which `draft_message`, `update_draft` and `cancel_draft` also take, so a draft is never placed twice. Each pass:

1. Marks `failed` any draft left mid-placement by a server that stopped. Its text may be in a message box, so it is never placed again.
2. Expires drafts queued for over 24 hours, and stops watching drafts placed over 72 hours ago with no outcome (`expired`; such a draft may still be in the box).
3. Decides the outcome of each placed draft (below).
4. Empties the message box of each canceled draft that is still to be emptied, if you are not using WhatsApp.
5. Places what it can, oldest first, through `Draft` (or `Replace`, for an update to a placed draft) in `pkg/draft/draft.go`: only the oldest queued draft of each chat, and only in a chat with no draft placed or box still to be emptied. It stops at the first one that finds you using WhatsApp; one that waits only because it would open another chat while WhatsApp is in front, or just was, is passed over, so a draft for the chat already open is still placed. A placement marks the draft `placing` (shown as `queued`) before it reads the text to place. A refusal that waiting fixes leaves the draft queued; so does WhatsApp not running, having no window, being locked, or Accessibility not being granted. A refusal waiting cannot fix (`ErrCannotPlace`), or a draft that was set but did not verify, marks it `failed` with the error as its reason. Any other refusal, made before anything was set, is tried again on later passes, three tries in all, then marks it `failed`. An update that fails leaves the earlier text in the box, and the draft `placed` with its earlier text.

`update_draft` and `cancel_draft` wait up to 30 seconds for `draft-queue.lock`. If it is still held, a draft that is only queued (not in any message box) is changed or canceled anyway, by one database write that applies only while the draft is still `queued`; anything else is refused with nothing changed and a time to try again.

The worker runs only inside a `serve` process, and stops with it. The local server runs while you are logged in, so by default the queue keeps moving with no client open. On shutdown, the worker finishes or abandons the draft in hand (a draft stopped before its text was set goes back to the queue), and the server waits up to 10 seconds for it before closing the queue. With no server running, nothing in the queue moves; see [the limitations page](limitations.md#queued-drafts-move-only-while-a-server-runs).

Finished drafts are listed by `list_drafts` for 24 hours, and deleted from `drafts.sqlite` 7 days after they finished, because the file holds draft text.

### Lifecycle and outcomes

```mermaid
stateDiagram-v2
    [*] --> queued: draft_message
    queued --> placed: placed and read back exactly
    queued --> failed: cannot be placed, three failed tries, set but not verified, or a server stopped mid-placement
    queued --> expired: still queued after 24 hours
    queued --> canceled: cancel_draft
    placed --> queued: update_draft, until the new text is placed
    placed --> sent: you sent exactly that text
    placed --> sent_edited: box emptied after you sent other text
    placed --> cleared: box emptied and nothing sent
    placed --> expired: no outcome after 72 hours
    placed --> canceled: cancel_draft (box emptied only if it still holds this draft)
    sent --> [*]
    sent_edited --> [*]
    cleared --> [*]
    expired --> [*]
    canceled --> [*]
    failed --> [*]
```

A draft moves `queued` → `placed` → `sent`, `sent_edited`, `cleared` or `expired`. It can also end `canceled` (by `cancel_draft`) or `failed`. `update_draft` on a placed draft puts it back to `queued` until its new text is placed, or straight back to `placed` with the new text when that can happen at once; [the safety model](safety.md#changing-a-placed-draft) gives the rules for changing or emptying a box the server wrote to.

When it places a draft, the server records the chat's highest message id (`ZWAMESSAGE.Z_PK`). After that, each pass:

- **`sent`**: a message you sent in that chat (`ZISFROMME`), with an id above the recorded one, has the text the server last placed, ignoring surrounding spaces and line-ending style.
- Otherwise it reads the chat's message box: the live box through Accessibility when that chat is the one open in WhatsApp, else the draft WhatsApp saved for the chat (`ZSAVEDINPUT`). When the box has read empty for 15 seconds in a row (WhatsApp may save a chat's draft a moment after you leave it):
  - **`sent_edited`**: you sent at least one message in the chat since the draft was placed, with other text, most likely the draft after you edited it;
  - **`cleared`**: you sent nothing.

What this cannot tell apart, or has not been measured:

- Clearing the draft and sending something unrelated reads as `sent_edited`.
- Sending the draft's text from your phone reads as `sent` once the message reaches the Mac's database, even if the Mac's box still holds the text.
- Whether WhatsApp keeps a draft placed through Accessibility as a saved draft when you leave the chat has not been measured by this project. If it does not, the draft is gone from the box, and it reads as `cleared`, which is what happened to it.
- Whether a sent message's text in the database always equals the box's text has not been measured. If WhatsApp changes the text on sending, a sent draft reads as `sent_edited`.
- An unreadable saved draft is not an empty box, so such a draft stays `placed` until it expires.

Each placement and outcome is logged with the draft id, the chat id and how long the draft waited (never the text or the chat's name).

### The check-back hint

`draft_message`, `draft_status`, `list_drafts`, `update_draft` and `cancel_draft` return, for a draft still queued or placed, `whatsapp_active_for_s` and `retry_after_s`:

- `whatsapp_active_for_s` is how long WhatsApp has been continuously in use (frontmost, with the Mac used in the last 3 minutes), as this server process has seen it. The worker samples it every 5 seconds while any draft is queued or placed, and every 30 seconds otherwise. It is 0 when WhatsApp is not in use.
- `retry_after_s` follows the Copernican (Lindy) rule: a wait is likely to last about as long again as it already has. For a queued draft it is the longer of `whatsapp_active_for_s` and the time the draft has waited; for a placed draft, the time since it was placed. Either way it is kept between 60 and 1,800 seconds.

The server's instructions tell the assistant that `queued` is normal, not to retry or poll, and to check back with `draft_status` no sooner than `retry_after_s` if it needs the outcome.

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
5. After the copy commits, if the `backup-photos` file exists, it copies each downloaded photo not yet copied into the photos folder it names, one folder per chat, creating that folder only if the folder it goes in exists (setup creates it too), recording each in `messages.photo_copy_path`. A photo that fails is logged and retried next run; copying never fails the run. See [the backup guide](backup.md#photos).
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
| `draft-queue.lock` | The draft queue's lock, held by whichever process is placing a draft. Holds no data. |
| `drafts.sqlite` | The draft queue, mode 0600: each draft's text, chat and state. Finished drafts are deleted after 7 days. |
| `backup.sqlite` | The backup, mode 0600. |
| `backup-snapshot.sqlite` | A complete copy of the backup, mode 0600, replaced after each run that worked. |
| `backup-photos` | Present only while photo copying is on; holds the absolute path of the photos folder. |
| `backup.log` | Output of the hourly backup job. |
| `http-token` | The local server's bearer token, mode 0600. |
| `server.log` | Output of the local server. |
| `whatsapp-mcp-server` | The launcher the server job runs. Its Full Disk Access and drafting permission are tied to this exact file. |
| `whatsapp-mcp-backup` | The launcher the backup job runs. Its Full Disk Access grant is tied to this exact file. |

**The photos folder, only if you turn on photo copying:** `~/Pictures/WhatsApp` unless you chose another with `--photos-dir`. It is outside the state directory. Folders are mode 0700 and photos mode 0600. See [the backup guide](backup.md#photos).

**The launchd jobs:** `~/Library/LaunchAgents/com.swade1987.whatsapp-mcp.server.plist` (the local server: started at login, restarted whenever it exits) and `~/Library/LaunchAgents/com.swade1987.whatsapp-mcp.backup.plist` (the hourly backup).

**Temporary files:** each transcription writes a WAV file to a fresh directory under the system temporary directory and removes it when done.

Logs from `serve` go to stderr. The local server's stderr goes to `server.log`. With `--stdio`, stdout carries the MCP protocol, and your MCP client decides where stderr ends up.
