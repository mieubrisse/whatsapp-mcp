Design decisions
================

This page records the main decisions behind whatsapp-mcp, the alternatives that were considered, and why each was turned down. It is for contributors who want to change how the project works and need to know what a change would put at risk. For how the pieces fit, see [the architecture overview](architecture.md); for the guarantees, see [the safety model](safety.md).

Observations marked *measured* were made against the WhatsApp app for Mac, version 26.x, on macOS 27. A later WhatsApp release can change any of them.

The goals that shaped everything
--------------------------------

whatsapp-mcp exists so an AI assistant can read your WhatsApp chats and send the replies you agree with it. Five outcomes count as failures even if every feature works:

- a message sent twice, or one you did not ask your assistant to send;
- a message sent to the wrong chat;
- text or clicks landing in an app other than WhatsApp;
- text you had typed sent, overwritten or erased;
- any write to WhatsApp's own data.

Another constraint came from how people use it: sending must not interrupt whatever you are doing on the Mac, because the assistant often works while you do.

At first whatsapp-mcp only placed drafts in WhatsApp's message box for you to read and send yourself, and it could not press send at all. In December 2026 that changed: the drafting now happens in your conversation with the assistant, and the server sends the text you agreed (see [Send from a queue, not drafts in the box](#send-from-a-queue-not-drafts-in-the-box)).

Read the local database, not the WhatsApp protocol
--------------------------------------------------

**Decision:** read the database the WhatsApp app for Mac already keeps on disk (`ChatStorage.sqlite` and `ContactsV2.sqlite` in its group container), opened read-only.

**Alternatives considered:**

| Option | Why not |
|---|---|
| An unofficial protocol client, such as one built on whatsmeow or Baileys, registered as a linked device | It opens a second connection to WhatsApp's servers that WhatsApp did not authorise. WhatsApp's terms bar using the service through unauthorized or automated means, and WhatsApp can disable or suspend accounts that break them. It would also hold credentials able to send anything, outside the checks the app's own window allows. |
| The WhatsApp Business Platform (Cloud API) | It serves business phone numbers, not your personal chats. |
| Exporting chats by hand | Manual, one chat at a time, and stale the moment it finishes. |

The desktop app already keeps a full copy of your chats, so reading it adds no connection and no credentials. The cost is that the database layout is undocumented and can change in any WhatsApp update. whatsapp-mcp accepts that: a changed layout makes a read fail with an error naming the missing table or column, and nothing is ever written.

*Measured:* the database opens with SQLite's `mode=ro` while WhatsApp is running, and its own chat list hides status sessions and broadcasts, so whatsapp-mcp hides them too. Otherwise a person's status updates, which carry their name, would look like a second chat with the same name.

Chats are identified by their database key in every tool. Names are for display and lookup only, because two chats can share one.

Drive WhatsApp through Accessibility, not keystrokes or scripts
---------------------------------------------------------------

**Decision:** navigate, set the message box and press its send button through the macOS Accessibility API, called natively from Go through cgo. One-to-one chats with a known phone number are opened with `open -g whatsapp://send?phone=...`; everything else is opened by pressing its row in the chat list.

**Alternatives considered:**

| Option | Reaches every chat | Doesn't interrupt you | Leaves WhatsApp's data alone | Text can be verified before sending | No synthetic input |
|---|---|---|---|---|---|
| **Accessibility: background navigation, set the box's value, press the send button** (chosen) | Mostly (see below) | Yes | Yes | Yes: title check and read-back | Yes |
| Write the text into WhatsApp's database (`ZSAVEDINPUT`) | Yes | Yes | No | No: the running app likely ignores it | Yes |
| Copy to the clipboard for you to paste | No: you find the chat | Yes | Yes | No | Yes |
| Simulated typing and clicking (AppleScript `keystroke`, `CGEventPost`) | Yes | No | Yes | Yes | No |

Synthetic keystrokes go to whichever app has keyboard focus, not to WhatsApp. During early prototyping that is what happened: text meant for WhatsApp was typed into the app in front. That ruled out every approach built on simulated input, and it is why a test now scans the source for those APIs (see [the safety model](safety.md#what-it-can-do-to-whatsapp)).

Accessibility can do the job in the background. *Measured:* WhatsApp's chat title, message box and chat list each carry a stable Accessibility identifier; the message box's value can be set and read back; pressing a chat-list row opens that chat without bringing WhatsApp forward; and `open -g` with a phone link does the same for one-to-one chats.

The send button is pressed the same way, by `AXPress` on the one element with the identifier `ChatBar_SendButton`. Unlike the findings above, that identifier is only partly measured: it comes from another project that drives WhatsApp for Mac ([arraypress/swift-whatsapp-messages](https://github.com/arraypress/swift-whatsapp-messages)), which marks it unverified. Of the first two live sends, one found it and sent, and one did not find it; so the server now waits for the button to show before recording the press, says what it found when it does not, and tries the message again, at most three tries in all. Later sends kept failing that way, with the text in the box and no button, on all three tries of the same message. The likeliest reason is that WhatsApp does not always notice text set through Accessibility, so each later try puts the text in another way: inserted, then, for one-to-one chats, by a link that carries it. The link comes last because it alone cannot check the box in the same call, and its text can arrive late ([the safety model](safety.md#getting-the-button-to-show)). Neither later way has been measured on real WhatsApp yet. Pressing Return in the box was not considered: it is synthetic input. If the button is not found as exactly one pressable button, nothing is pressed and the message fails; there is no fallback. See [the safety model](safety.md#the-send-button).

Two further findings shaped the implementation:

- **Native calls, not scripting.** Looking elements up through JavaScript for Automation took up to tens of seconds and sometimes returned nothing; the same lookups through the C Accessibility API took about a tenth of a second (*measured*). The tree search also skips the message list, which is by far the largest subtree.
- **AppKit is not used to find the frontmost app.** Its view of running apps is refreshed by the main run loop, which a Go process does not run, so it goes stale. The server asks LaunchServices (`lsappinfo`) in a fresh process each time instead.

The cost is reach. *Measured:* WhatsApp's chat list exposes only the rows on screen, offers no scroll action of its own, and its search box cannot be filled without typing. A group, which has no phone link, can only be opened by pressing its row, so the row has to be on screen. *Measured:* each row on screen offers `AXScrollToVisible`, which asks the app to scroll that element fully into view. The server asks this of the last row on screen, which should move the list on by about a row, and repeats until the chat's row shows, then scrolls back the same way from the first row. This adds a second action besides pressing, chosen because it opens nothing and can be asked only of an element that is already on screen. *Measured* (December 2026): the list moves about two rows per request. With a limit of 100 requests a chat about 25 rows down was reached and one about 200 down was not, so the limit is now 1,500, about 3,000 rows. It costs time, not safety: every request is the same action on an on-screen row, and the in-use check runs before each one. There is no time limit on top of it: reaching a chat below about position 200 took 26 seconds when measured, and a send happens in the background, so nothing waits on it but the queue. If the list does not move at all, the rows never change, the search stops after one try, and the message fails as it would without scrolling.

Two faster ways to reach a chat far down were considered and not taken. WhatsApp's own search needs text typed into its search box, which cannot be set without synthetic input (above), and synthetic input is what the safety model rules out. A deep link that opens a chat by its JID would reach groups the way `send?phone=` reaches one-to-one chats; the app registers an `openchat` link handler, but its parameters, and whether it clears a saved draft as `send?phone=` does, are unmeasured, so it is not used. WhatsApp updates can also rename identifiers, in which case sending fails loudly rather than sending to the wrong place.

Archived chats are a separate screen. *Measured:* pressing the Archived entry replaces the chat list with a different container (`WAArchivedChatsViewController`), whose rows are found the same way, and its navigation bar has a Back button (`BackButton`) beside an "Archived" heading. In two runs in one test chat on one WhatsApp version, both reaching a row already on screen in the Archived list, pressing the Archived entry, the chat's row and then Back kept WhatsApp's one window open, unminimised and in the background at every step, and the chat stayed open on the main chat list ([#39](https://github.com/swade1987/whatsapp-mcp/issues/39)). Two runs on one version are all the evidence there is, so going back is best effort, it is skipped if you start using WhatsApp meanwhile, and the title check after it still decides.

Check first, send second
------------------------

**Decision:** each send attempt stops at the first doubt, rather than trying to recover, and the queue decides whether the message waits, is tried again or fails. Every check is listed in [the safety model](safety.md#how-a-message-is-sent).

A message that waits costs you some minutes. A wrong one costs much more: a reply in the wrong conversation, a message sent twice, or your own half-written message sent or overwritten. So the design trades speed for certainty, and each rule traces to a specific hazard:

- **The link erases saved drafts.** *Measured:* opening a chat with `whatsapp://send?phone=` clears any unsent draft WhatsApp saved for that chat. So no chat is opened while its saved draft holds text other than the message's own.
- **Text left in the open chat is kept as its draft, but only once saved.** WhatsApp keeps text left in a chat's box as that chat's saved draft, so leaving a chat need not lose it. At first any text in the open chat's box held up every message; that let one half-written reply stop messages to every other chat. Now the server leaves such a chat only when the text already reads, twice, as that chat's saved draft, and opens the next chat by its row, never by link, whose effect on the chat left behind is unmeasured. It checks the saved draft again afterwards and stops switching for good if it changed. The rule that matters is the user's: never overwrite or clear their text, rather than never leave it ([the safety model](safety.md#leaving-text-in-another-chat)).
- **WhatsApp restores saved drafts late.** A saved draft can appear in the message box a moment after the chat opens, possibly after the title has already changed. So the box must read empty, or exactly the message's text, on every poll for a settle window before anything is set.
- **The link brings a windowless WhatsApp to the front.** *Measured.* So a missing window makes every message wait.
- **You might be using WhatsApp.** The first sending build sent nothing while WhatsApp was frontmost, however idle the Mac, because a message sent in the chat you are reading may surprise you and your next keystrokes land after it. In use, that rule had its own cost: every message waited for as long as WhatsApp was open in front, and it made opening WhatsApp feel like getting in the way of your assistant. What needs protecting is what you type, so the rule is now about that. With WhatsApp in front, a message goes out only when the open chat's box is empty and you have not touched the keyboard or mouse for 3 seconds; for another chat, 10 seconds, the same margin a chat's draft gets to be saved in the background, and afterwards your chat is opened again. The server does less in front than behind: it never scrolls the list, opens Archived or uses the link. Typing that starts mid-send stops it and is left in the box. Dictation is no input until its words land, so no other chat is opened while an app is recording; CoreAudio says so per process and needs no permission, where `pmset -g assertions` names devices in an undocumented format. See [the safety model](safety.md#while-whatsapp-is-in-front-of-you).
- **Several assistants may send at once.** There is one WhatsApp window, and with `--stdio` each MCP client session usually starts its own server process, so file locks serialise the window and the queue across processes. The local server's sessions share one process, and the same locks apply.
- **The title is the only proof of which chat is open.** So chats with no name, or a name another chat shares, are refused rather than guessed at.

The text is set once, read back for an exact match, and the title is checked again before the press. If a check fails after the text is set, the server takes the text back out of the box, but only while it holds exactly that text.

Send from a queue, not drafts in the box
----------------------------------------

**Decision** (December 2026): replace placing drafts with a queue of messages the server sends. `send_message` queues a message and returns at once; a worker sends one at a time, when you are not typing in WhatsApp; `update_message` and `cancel_message` work until sending starts. The drafting builds' `draft_message`, `update_draft` and `cancel_draft` are gone, and their queue is never read.

Placing drafts kept you as the one who pressed send, but cost you a trip to WhatsApp for every reply, and the server could only guess, from the database and the box, whether a draft had gone out. You and the assistant already agree the text in your conversation, so the box added a second review of text you had approved. Sending removes that step, and with it the guessing: the server knows when it pressed, and confirms the result.

What it adds is the risk the old design ruled out: a message sent that should not have been. The design answers that in three ways:

- **Approval stays with you, in the conversation.** The server's instructions and tool descriptions tell the assistant to send only text you approved word for word. That is not a control the server enforces; a gate in the server is tracked as KEV-1554. See [the safety model](safety.md#approval).
- **At most once.** The press is recorded in the queue database before it happens. The record is taken back only when the checks made after it, or the search for the send button, stop the send before the press action runs; once the press action may have run, the message is never pressed again, whatever follows. A press that returns an error may have sent, so it is confirmed, not retried. One attempt runs at a time across every process.
- **No new way to act.** The only new action is `AXPress` on the send button, found by identifier only and pinned by the same source and symbol tests as the other presses.

Other choices in the queue:

- **Queueing, not waiting.** A user can be in WhatsApp for long stretches, and an assistant retrying a refusal either holds its session open for an unknown time or gives up too early. Pushing back to the assistant's session when a message goes needs a channel MCP clients do not offer generally (Claude Code's channels, checked December 2026, are a research preview for stdio plugin servers, unavailable over HTTP). So the tools return at once, with a check-back hint (the Copernican rule: a wait is likely to last about as long again as it already has), so assistants check back at sensible times rather than polling.
- **Strict order within a chat, a head-of-line rule across chats.** Messages to one chat must arrive in the order they were written. A head waiting only on text in its own chat's box holds up only that chat; any other wait holds up everything, so no message overtakes another for a reason that might affect both.
- **Pacing.** At least 5 seconds between sends and at most 30 an hour, so a burst goes out at a human pace and the account is not flagged as automated. Messages over the cap wait.
- **Confirmation from the database.** The chat's newest message id is recorded before each attempt, and the message counts as `sent` when a message from you with its text appears after it. Not seen within 60 seconds, it is `unconfirmed`, never resent. Text that leaves the box before the press is treated the same way, since the user may have sent it.

- **The queue lives in the server.** It moves only while a server runs. By default that is the local server, which runs while you are logged in; with `--stdio`, a server runs only while a client that started it is open. A queued message expires after 24 hours rather than going out long after the conversation has moved on.

See [the send queue](architecture.md#the-send-queue).

Transcribe voice notes locally
------------------------------

**Decision:** transcribe voice notes on your Mac with ffmpeg and whisper.cpp, using Whisper's multilingual `large-v3-turbo` model, and cache each transcript.

**Alternatives considered:**

| Option | Why not |
|---|---|
| A cloud speech-to-text API | Your voice notes would leave your Mac and go to a third party, which breaks the local-only promise. It would also need an account and an API key. |
| No transcription | Voice notes are a large part of many chats, and the assistant would miss them entirely. |
| An English-only model | Many people send and receive voice notes in more than one language. |

The model is about 1.6 GB, which is the main cost of this choice. Transcription is also slow enough that one `read_chat` call could run for minutes on a backlog, so each call transcribes at most five new notes and marks the rest `pending`. The cache is keyed by the message, the audio file's path and its size, so a note is transcribed again only if its audio file's path or size changes. There is no cut-off date: any voice note whose audio is on disk is transcribed when it is read.

One local server behind a stable launcher
-----------------------------------------

**Decision:** by default, run one long-lived MCP server over HTTP on a loopback address, started by a LaunchAgent through a copy of the backup launcher named `whatsapp-mcp-server`, and give the macOS permissions to that launcher alone. Claude Code connects over HTTP; other clients run `whatsapp-mcp connect`, a stdio bridge to the server. `whatsapp-mcp setup --stdio` keeps the earlier arrangement, where each client starts its own server. Issue [#153](https://github.com/swade1987/whatsapp-mcp/issues/153) has the discussion.

Before this, every client started `whatsapp-mcp serve` itself, so macOS held the app running the client responsible for it, and that app needed Full Disk Access and the permission to send. That had three costs:

- **Grants went to apps far broader than whatsapp-mcp.** A terminal with Full Disk Access gives it to everything run in it, and you needed it in every terminal and editor you ran Claude Code from.
- **Grants did not survive change.** macOS ties a grant to the exact program file and path, so a new terminal, an editor update that replaced its binary, or a move between install methods meant granting again.
- **Queued messages moved only while a client was open**, because the queue's worker runs inside the server.

A server started by launchd fixes all three, if the grant can live on a program that never changes. That is what the backup launcher already does for Full Disk Access ([the next section](#the-backup-launcher-and-full-disk-access)), so the question was whether it also works for the permission to send, and for a child that is replaced on every upgrade. *Measured* on macOS 27.3, with a launcher that starts a child process (not by `exec`), as `whatsapp-mcp-backup` does, and a child that reports `AXIsProcessTrusted()` and whether it can read the start of WhatsApp's `ChatStorage.sqlite`:

| Run | Accessibility (`AXIsProcessTrusted`) | Full Disk Access |
|---|---|---|
| launchd starts the launcher, nothing granted (control) | false | denied |
| launcher granted both, in a folder with no other path to it | true | read |
| the child replaced with a different build, launcher unchanged | true | read |
| launchd starts the child directly, child granted Accessibility only | true | denied |

So macOS holds the program launchd started responsible for both permissions, not the child it starts, and a new build of the child needs no new grant. A grant to a program under `/tmp`, a symlink to `/private/tmp`, did not apply: macOS stored it under the `/tmp` path while the program ran from `/private/tmp`. So the launcher lives in the state directory, which has no second path. On macOS 27.3 the permission to send for programs like this is granted under System & App Protection Override ([#159](https://github.com/swade1987/whatsapp-mcp/issues/159)).

The same launcher binary serves both jobs and picks what to run from its own file name: `whatsapp-mcp-server` runs `whatsapp-mcp serve --http 127.0.0.1:47613`, and any other name runs `whatsapp-mcp backup`. It still takes no flags and reads no environment, so nothing can point it at another command, and the two copies hold separate grants: the backup launcher never gets the permission to send.

**Why HTTP, and why a bridge.** A long-lived server cannot use stdio, which ties the server to the client that started it. MCP's streamable HTTP transport lets any number of clients reach one server, and the server is stateless, so a client keeps working across a server restart. Claude Code supports HTTP servers, and gets the token by running `whatsapp-mcp headers` (its `headersHelper`), so the token is never copied into its configuration. Claude Desktop's configuration file does not reliably accept HTTP servers, according to community reports that this project has not checked. So Claude Desktop, Cursor and any client that can start a program run `whatsapp-mcp connect`, which reads the token from its file for each request and forwards each message to the server. The bridge never opens WhatsApp's data or touches its window, and a test checks it does not import the packages that do, so the app running it needs no permission.

**Why a token, on a loopback address.** Any program on the Mac can connect to a loopback port, and so can a web page, through the browser. The server binds only a loopback IP address, never a name a resolver could redirect; requires a 256-bit token from a file only your user can read; and refuses requests with browser headers or an unexpected `Host`. [The safety model](safety.md#the-local-server) lists these and their limits, including that any program running as you can read the token.

**Alternatives considered:**

| Option | Why not |
|---|---|
| Keep stdio, granting each client app | The three costs above. It remains available as `--stdio`. |
| Grant `whatsapp-mcp` itself and run it from launchd | Every install or upgrade replaces the file and voids the grant. |
| No token, relying on the loopback address | Any web page could reach the server through the browser, and any program on the Mac, under any user account, could use it without a credential. |

The cost is a process that runs all the time while you are logged in, a port that another program could take first ([the safety model](safety.md#the-local-server) says what that exposes), and one more launcher to grant.

The backup launcher and Full Disk Access
----------------------------------------

The hourly backup reads WhatsApp's data from a launchd job. Two macOS behaviours make that harder than it sounds:

- A launchd job is its own "responsible process", so it does not inherit the Full Disk Access grant of your terminal or MCP client app. *Measured:* the same binary that could read the database from a terminal with the grant got "operation not permitted" when run as a LaunchAgent.
- A grant on an ad hoc signed binary is tied to that exact build. On Apple silicon, Go signs binaries ad hoc, so every rebuild of `whatsapp-mcp` silently voids a grant given to it.

**Decision:** a tiny, separate launcher, `whatsapp-mcp-backup`, holds the grant. It is built once and never rebuilt by a normal install. launchd runs it, and it starts `whatsapp-mcp backup` as a child process, which inherits the launcher's grant. The local server uses a second copy of the same launcher, as [the section above](#one-local-server-behind-a-stable-launcher) describes.

**Alternatives considered:**

| Option | Survives reinstalling whatsapp-mcp | Why not |
|---|---|---|
| Grant Full Disk Access to `whatsapp-mcp` itself | No | Every install voids the grant. |
| A self-signed code-signing identity, re-signing on every install | Yes | Needs a keychain identity and signing in every build path; a plain `go install` or a downloaded binary would be unsigned and lose the grant anyway. |
| Run the job from inside the app that already has the grant | Yes | Ties the backup to that app's process tree, which is hard to see and easy to break. |
| **A stable launcher that spawns `whatsapp-mcp backup`** (chosen) | Yes | One small extra binary. |

The launcher spawns rather than `exec`s, because `exec` would replace the launcher with `whatsapp-mcp` and make the ungranted binary the responsible process. It takes no arguments and reads no environment: the target path is fixed when it is built, so nothing can point it at another program.

The trade-off is that whatever sits at that fixed path gets Full Disk Access on the next hourly run, and, through the server launcher, Full Disk Access and the permission to send the next time the server starts. The same goes for the transcription tools: `whatsapp-mcp backup` runs `ffmpeg` and `whisper-cli` as found on the `PATH` in the job's plist (`/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin`), and they inherit the grant too. Replacing any of these files needs write access to those locations, which means already running as your user (or as an administrator), so this adds no new attacker. It is still the reason the path is fixed and the launcher accepts no input.

The launcher always runs `whatsapp-mcp backup` with its defaults, so the hourly job cannot be given `--max-transcriptions 0`. To keep it from running ffmpeg and whisper-cli at all, run `whatsapp-mcp setup --skip-model --skip-clients --skip-backup --no-backup-transcription` (which, because of `--skip-clients`, does not install the local server), which creates a file named `no-backup-transcription` in the state directory: a backup run without `--max-transcriptions` then transcribes nothing. The setting lives in a file rather than in the job's arguments so the launcher can go on accepting no input. See [the backup guide](backup.md#voice-note-transcription).

The backup's other choices follow from its purpose, which is to keep what WhatsApp might lose:

- **Append-only.** Rows are never deleted, and triggers abort any `DELETE` on the `chats` and `messages` tables. A message WhatsApp loses is kept and marked with when it went missing; an edited message keeps its earlier text.
- **One transaction per run.** A run that fails part-way writes nothing, so a failure never marks messages as gone.
- **A local file, not a cloud service.** No chat content leaves the Mac.
- **No query tool.** The backup is a plain SQLite file with a documented schema ([the backup guide](backup.md)), which any SQLite client, or an AI assistant with shell access, can query directly.
- **Media is referenced, not copied, except photos you opt into.** The backup records each media file's path and type. Copying every photo and video would multiply its size, so only photos can be copied, only when you turn that on, and as APFS clones that share the original's storage. Photos are small next to video, and they are what people most often want to browse. The copies go in a plain folder per chat, not into `backup.sqlite`, so the database stays small and Finder can open them. See [the backup guide](backup.md#photos).
- **A LaunchAgent, not a daemon.** WhatsApp's data belongs to your login session, so the job runs in it.

Serving over HTTP from a LaunchAgent
------------------------------------

Over stdio the server inherits its client app's permissions, so that app (a terminal, an editor, Claude Desktop) needs Full Disk Access and Accessibility, and so does every other program it runs, such as each agent session in a terminal.

**Decision:** offer `serve --http`, run by a LaunchAgent from a copy of the binary kept in the state directory. *Measured:* run this way, the first open of WhatsApp's data brought up a macOS prompt naming `whatsapp-mcp` itself, not any parent app, so the grant lands on that binary alone. Clients connect over loopback HTTP and present a bearer token.

| Option | Why not |
|---|---|
| Keep granting the client app | Every program the app runs gets the permissions too. |
| The backup launcher's pattern: a stable launcher that spawns `serve` | It would keep the grant across rebuilds, but the launcher takes no input by design, and serving needs an address and options. It is worth revisiting if re-granting after each upgrade becomes a burden. |
| **Copy the binary to the state directory and run it as a LaunchAgent** (chosen) | Each new build must be granted again, because the binary is signed ad hoc ([see the backup launcher](#the-backup-launcher-and-full-disk-access)). A Homebrew upgrade does not touch the copy, so this happens only when you reinstall on purpose. |

The job is a LaunchAgent limited to the Aqua session, because Accessibility works only in a login session with a window server. The MCP session is stateless, so clients survive the job restarting. The server opens WhatsApp's data at the first tool call rather than at startup, because macOS can hold that open while it asks the user, and nothing would be served meanwhile.

A server on 127.0.0.1 is reachable by every local program and, through DNS rebinding or a cross-site request, by web pages. So the server refuses requests that carry browser headers (`Origin`, `Sec-Fetch-Site`) or a foreign `Host`, and requires a bearer token stored mode 0600. The token cannot stop a program running as you, which can read the file; such a program could not read WhatsApp's data directly without Full Disk Access. Keeping the token where only the server can read it, such as the Keychain with an access list, is possible future work.

To reach the server from another machine, the server still binds only loopback, and a proxy on the Mac, such as `tailscale serve`, carries the traffic; binding another address would put the listener's reach in the server's hands rather than the proxy's. Each other machine gets its own token, of which the server keeps only the SHA-256, so the Mac holds no copy of it. The proxy forwards to a second loopback listener (`--proxy-http`) that admits only client tokens, while the main listener admits only the server's token, so the server's token, readable by any local program, is useless from the network. The split is by listener, not by `Host`: `tailscale serve` picks its route from the TLS server name and forwards whatever `Host` the client sent, so a client could name a loopback `Host` and would pass a `Host`-based rule. In case a proxy is pointed at the main listener anyway, that listener refuses any request carrying a proxy's forwarding headers (`X-Forwarded-*`, `Forwarded`, `Tailscale-*`), which `tailscale serve` always adds and local clients never send. The proxy listener still admits only the names `--allow-host` gives, as the main one admits only loopback names, against DNS rebinding.
