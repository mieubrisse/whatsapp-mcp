Design decisions
================

This page records the main decisions behind whatsapp-mcp, the alternatives that were considered, and why each was turned down. It is for contributors who want to change how the project works and need to know what a change would put at risk. For how the pieces fit, see [the architecture overview](architecture.md); for the guarantees, see [the safety model](safety.md).

Observations marked *measured* were made against the WhatsApp app for Mac, version 26.x, on macOS 27. A later WhatsApp release can change any of them.

The goals that shaped everything
--------------------------------

whatsapp-mcp exists so an AI assistant can read your WhatsApp chats and prepare replies that you send yourself. Four outcomes count as failures even if every feature works:

- a message sent that you did not press send on;
- text or clicks landing in an app other than WhatsApp;
- a draft placed in the wrong chat, or over text you had typed;
- any write to WhatsApp's own data.

A fifth constraint came from how people use it: drafting must not interrupt whatever you are doing on the Mac, because the assistant often works while you do.

Read the local database, not the WhatsApp protocol
--------------------------------------------------

**Decision:** read the database the WhatsApp app for Mac already keeps on disk (`ChatStorage.sqlite` and `ContactsV2.sqlite` in its group container), opened read-only.

**Alternatives considered:**

| Option | Why not |
|---|---|
| An unofficial protocol client, such as one built on whatsmeow or Baileys, registered as a linked device | It opens a second connection to WhatsApp's servers that WhatsApp did not authorise. WhatsApp's terms bar using the service through unauthorized or automated means, and WhatsApp can disable or suspend accounts that break them. It would also hold credentials able to send, which is exactly the capability this project refuses to have. |
| The WhatsApp Business Platform (Cloud API) | It serves business phone numbers, not your personal chats. |
| Exporting chats by hand | Manual, one chat at a time, and stale the moment it finishes. |

The desktop app already keeps a full copy of your chats, so reading it adds no connection, no credentials and no new way to send. The cost is that the database layout is undocumented and can change in any WhatsApp update. whatsapp-mcp accepts that: a changed layout makes a read fail with an error naming the missing table or column, and nothing is ever written.

*Measured:* the database opens with SQLite's `mode=ro` while WhatsApp is running, and its own chat list hides status sessions and broadcasts, so whatsapp-mcp hides them too. Otherwise a person's status updates, which carry their name, would look like a second chat with the same name.

Chats are identified by their database key in every tool. Names are for display and lookup only, because two chats can share one.

Place drafts through Accessibility, not keystrokes or scripts
-------------------------------------------------------------

**Decision:** navigate and set the message box through the macOS Accessibility API, called natively from Go through cgo. One-to-one chats with a known phone number are opened with `open -g whatsapp://send?phone=...`; everything else is opened by pressing its row in the chat list.

**Alternatives considered:**

| Option | Reaches every chat | Doesn't interrupt you | Leaves WhatsApp's data alone | Draft can be verified | No synthetic input |
|---|---|---|---|---|---|
| **Accessibility: background navigation, set the box's value** (chosen) | Mostly (see below) | Yes | Yes | Yes: title check and read-back | Yes |
| Write the draft into WhatsApp's database (`ZSAVEDINPUT`) | Yes | Yes | No | No: the running app likely ignores it | Yes |
| Copy to the clipboard for you to paste | No: you find the chat | Yes | Yes | No | Yes |
| Simulated typing and clicking (AppleScript `keystroke`, `CGEventPost`) | Yes | No | Yes | Yes | No |

Synthetic keystrokes go to whichever app has keyboard focus, not to WhatsApp. During early prototyping that is what happened: text meant for WhatsApp was typed into the app in front. That ruled out every approach built on simulated input, and it is why a test now scans the source for those APIs (see [the safety model](safety.md#it-never-sends)).

Accessibility can do the job in the background. *Measured:* WhatsApp's chat title, message box and chat list each carry a stable Accessibility identifier; the message box's value can be set and read back; pressing a chat-list row opens that chat without bringing WhatsApp forward; and `open -g` with a phone link does the same for one-to-one chats.

Two further findings shaped the implementation:

- **Native calls, not scripting.** Looking elements up through JavaScript for Automation took up to tens of seconds and sometimes returned nothing; the same lookups through the C Accessibility API took about a tenth of a second (*measured*). The tree search also skips the message list, which is by far the largest subtree.
- **AppKit is not used to find the frontmost app.** Its view of running apps is refreshed by the main run loop, which a Go process does not run, so it goes stale. The server asks LaunchServices (`lsappinfo`) in a fresh process each time instead.

The cost is reach. *Measured:* WhatsApp's chat list exposes only the rows on screen, offers no scroll action of its own, and its search box cannot be filled without typing. A group, which has no phone link, can only be opened by pressing its row, so the row has to be on screen. *Measured:* each row on screen offers `AXScrollToVisible`, which asks the app to scroll that element fully into view. Drafting asks this of the last row on screen, which should move the list on by about a row, and repeats until the chat's row shows, then scrolls back the same way from the first row. This adds a second action besides pressing, chosen because it opens nothing and can be asked only of an element that is already on screen. *Measured* (December 2026): the list moves about two rows per request. With a limit of 100 requests a chat about 25 rows down was reached and one about 200 down was not, so the limit is now 1,500, about 3,000 rows. It costs time, not safety: every request is the same action on an on-screen row, and the in-use check runs before each one. If the list does not move at all, the rows never change, the search stops after one try, and drafting refuses as it did before.

Two faster ways to reach a chat far down were considered and not taken. WhatsApp's own search needs text typed into its search box, which cannot be set without synthetic input (above), and synthetic input is what the safety model rules out. A deep link that opens a chat by its JID would reach groups the way `send?phone=` reaches one-to-one chats; the app registers an `openchat` link handler, but its parameters, and whether it clears a saved draft as `send?phone=` does, are unmeasured, so it is not used. WhatsApp updates can also rename identifiers, in which case drafting fails loudly rather than drafting into the wrong place.

Archived chats are a separate screen. *Measured:* pressing the Archived entry replaces the chat list with a different container (`WAArchivedChatsViewController`), whose rows are found the same way, and its navigation bar has a Back button (`BackButton`) beside an "Archived" heading. In two runs in one test chat on one WhatsApp version, both reaching a row already on screen in the Archived list, pressing the Archived entry, the chat's row and then Back kept WhatsApp's one window open, unminimised and in the background at every step, and the chat stayed open on the main chat list ([#39](https://github.com/swade1987/whatsapp-mcp/issues/39)). Two runs on one version are all the evidence there is, so going back is best effort, it is skipped if you start using WhatsApp meanwhile, and the title check after it still decides.

Refuse first, draft second
--------------------------

**Decision:** `draft_message` refuses at the first doubt and explains why, rather than trying to recover. Every check is listed in [the safety model](safety.md#when-drafting-refuses).

A refused draft costs you a few seconds: you draft it yourself, or ask again later. A wrong draft costs much more: a reply in the wrong conversation, or your own half-written message overwritten. So the design trades availability for certainty, and each rule traces to a specific hazard:

- **The link erases saved drafts.** *Measured:* opening a chat with `whatsapp://send?phone=` clears any unsent draft WhatsApp saved for that chat. So the link is used only on a chat with no saved draft, and only when the chat open in WhatsApp has an empty message box.
- **WhatsApp restores saved drafts late.** A saved draft can appear in the message box a moment after the chat opens, possibly after the title has already changed. So the box must read empty on every poll for a settle window before anything is set.
- **The link brings a windowless WhatsApp to the front.** *Measured.* So a missing window is refused before any navigation.
- **You might be using WhatsApp.** Three options were weighed: always refuse while WhatsApp is frontmost, never refuse, or refuse only when WhatsApp is frontmost *and* the Mac has had keyboard or mouse input recently. The last was chosen. The threshold was first 3 minutes, never measured; it is now 20 seconds, because a draft that must wait is queued rather than refused (below), so a longer window bought only delay. 20 seconds still covers a pause to read or think mid-conversation. The idle window only decides whether the open chat's box may be written: no other chat is opened while WhatsApp is frontmost at all, however idle the Mac, because a chat switched under someone reading or watching something in WhatsApp sends their next typing to the wrong chat, nor for 10 seconds after, while WhatsApp may still be saving a chat's draft (see [the safety model](safety.md#when-drafting-refuses)).
- **Several assistants may draft at once.** Each MCP client session usually starts its own server process, and there is one WhatsApp window, so a file lock serialises drafts across processes.
- **The title is the only proof of which chat is open.** So chats with no name, or a name another chat shares, are refused rather than guessed at.

The text is set once, read back for an exact match, and the title is checked again afterwards. There is no retry loop, because a retry that went wrong could make things worse.

Queue a draft that only has to wait
-----------------------------------

**Decision:** when the only reason to refuse is one that waiting fixes (you are using WhatsApp, a message box holds text, another draft is in progress), `draft_message` queues the draft and returns at once with an id, and the server places it itself through the same checks. Every other refusal still fails at once.

A user can be in WhatsApp for long stretches, and an assistant retrying a refusal either holds its session open for an unknown time or gives up too early. Three options were weighed: the assistant retries or polls; the server pushes back to the assistant's session when the draft lands; or the server queues the draft. Pushing needs a channel MCP clients do not offer generally (Claude Code's channels, checked December 2026, are a research preview for stdio plugin servers, unavailable over HTTP). Queueing costs nothing in safety, because the draft still passes every check when it is placed, and little in usefulness, because a draft is never sent without you: a draft that lands later is reviewed just the same.

Two consequences shape the queue. Drafts for one chat are placed strictly in order, each only once the one before has been sent or cleared, which falls out of the rule that a box holding text waits. And since an assistant may want to know whether a draft went out, each draft keeps a state, decided by watching WhatsApp's database and the message box, with a check-back hint (the Copernican rule: a wait is likely to last about as long again as it already has) so assistants check back at sensible times rather than polling. See [the draft queue](architecture.md#the-draft-queue).

An assistant may also need to revise a draft the user has not sent yet, or withdraw it. Drafting a second time would leave two versions, and the second would wait behind the first. So `update_draft` and `cancel_draft` may replace or empty a box the server itself wrote to, as one narrow exception to "never write over text in a box": only while the box holds exactly the text the server placed, compared exactly, and through every other drafting check. Anything else in the box is taken to be the user's, and left alone. See [the safety model](safety.md#changing-a-placed-draft).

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

The backup launcher and Full Disk Access
----------------------------------------

The hourly backup reads WhatsApp's data from a launchd job. Two macOS behaviours make that harder than it sounds:

- A launchd job is its own "responsible process", so it does not inherit the Full Disk Access grant of your terminal or MCP client app. *Measured:* the same binary that could read the database from a terminal with the grant got "operation not permitted" when run as a LaunchAgent.
- A grant on an ad hoc signed binary is tied to that exact build. On Apple silicon, Go signs binaries ad hoc, so every rebuild of `whatsapp-mcp` silently voids a grant given to it.

**Decision:** a tiny, separate launcher, `whatsapp-mcp-backup`, holds the grant. It is built once and never rebuilt by a normal install. launchd runs it, and it starts `whatsapp-mcp backup` as a child process, which inherits the launcher's grant.

**Alternatives considered:**

| Option | Survives reinstalling whatsapp-mcp | Why not |
|---|---|---|
| Grant Full Disk Access to `whatsapp-mcp` itself | No | Every install voids the grant. |
| A self-signed code-signing identity, re-signing on every install | Yes | Needs a keychain identity and signing in every build path; a plain `go install` or a downloaded binary would be unsigned and lose the grant anyway. |
| Run the job from inside the app that already has the grant | Yes | Ties the backup to that app's process tree, which is hard to see and easy to break. |
| **A stable launcher that spawns `whatsapp-mcp backup`** (chosen) | Yes | One small extra binary. |

The launcher spawns rather than `exec`s, because `exec` would replace the launcher with `whatsapp-mcp` and make the ungranted binary the responsible process. It takes no arguments and reads no environment: the target path is fixed when it is built, so nothing can point it at another program.

The trade-off is that whatever sits at that fixed path gets Full Disk Access on the next hourly run. The same goes for the transcription tools: `whatsapp-mcp backup` runs `ffmpeg` and `whisper-cli` as found on the `PATH` in the job's plist (`/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin`), and they inherit the grant too. Replacing any of these files needs write access to those locations, which means already running as your user (or as an administrator), so this adds no new attacker. It is still the reason the path is fixed and the launcher accepts no input.

The launcher always runs `whatsapp-mcp backup` with its defaults, so the hourly job cannot be given `--max-transcriptions 0`. To keep it from running ffmpeg and whisper-cli at all, run `whatsapp-mcp setup --skip-model --skip-clients --skip-backup --no-backup-transcription`, which creates a file named `no-backup-transcription` in the state directory: a backup run without `--max-transcriptions` then transcribes nothing. The setting lives in a file rather than in the job's arguments so the launcher can go on accepting no input. See [the backup guide](backup.md#voice-note-transcription).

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
