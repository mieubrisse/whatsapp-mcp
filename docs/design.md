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

The cost is reach. *Measured:* WhatsApp's chat list exposes only the rows on screen, offers no scroll action of its own, and its search box cannot be filled without typing. A group, which has no phone link, can only be opened by pressing its row, so the row has to be on screen. *Measured:* each row on screen offers `AXScrollToVisible`, which asks the app to scroll that element fully into view. Drafting asks this of the last row on screen, which should move the list on by about a row, and repeats until the chat's row shows, then scrolls back the same way from the first row. This adds a second action besides pressing, chosen because it opens nothing and can be asked only of an element that is already on screen. *Measured* (WhatsApp 26.49, December 2026, reported by a community fork and not yet repeated by this project): the list moves about two rows per request. With the earlier limit of 100 requests, a chat about 25 rows down was reached and one about 200 down was not, so the limit is now 1,500, about 3,000 rows. Every request is the same action on an on-screen row, with the in-use check before each one, so a higher limit costs time, not safety. Time matters because a draft holds the drafting lock while it scrolls, and another draft stops waiting for it after 30 seconds and is queued. So the search down and the scroll back are each also limited to 15 seconds. *Unmeasured:* how long one request takes, and so how far down 15 seconds reaches. If the list does not move at all, the rows never change, the search stops after one try, and drafting refuses as it did before.

Two faster ways to reach a chat far down were considered and not taken. WhatsApp's own search needs text typed into its search box, which cannot be set without synthetic input, and synthetic input is what the safety model rules out. A deep link that opens a chat by its JID would reach groups the way `send?phone=` reaches one-to-one chats. WhatsApp registers an `openchat` link handler, but its parameters, and whether it clears a saved draft as `send?phone=` does, are unmeasured, so it is not used.

WhatsApp updates can also rename identifiers, in which case drafting fails loudly rather than drafting into the wrong place.

Archived chats are a separate screen. *Measured:* pressing the Archived entry replaces the chat list with a different container (`WAArchivedChatsViewController`), whose rows are found the same way, and its navigation bar has a Back button (`BackButton`) beside an "Archived" heading. In two runs in one test chat on one WhatsApp version, both reaching a row already on screen in the Archived list, pressing the Archived entry, the chat's row and then Back kept WhatsApp's one window open, unminimised and in the background at every step, and the chat stayed open on the main chat list ([#39](https://github.com/swade1987/whatsapp-mcp/issues/39)). Two runs on one version are all the evidence there is, so going back is best effort, it is skipped if you start using WhatsApp meanwhile, and the title check after it still decides.

Refuse first, draft second
--------------------------

**Decision:** drafting stops at the first doubt and explains why, rather than trying to recover. A doubt that waiting can fix queues the draft instead (see [the next section](#queue-a-draft-that-only-has-to-wait)); any other refuses. Every check is listed in [the safety model](safety.md#when-drafting-refuses).

A refused draft costs you a few seconds: you draft it yourself, or ask again later. A wrong draft costs much more: a reply in the wrong conversation, or your own half-written message overwritten. So the design trades availability for certainty, and each rule traces to a specific hazard:

- **The link erases saved drafts.** *Measured:* opening a chat with `whatsapp://send?phone=` clears any unsent draft WhatsApp saved for that chat. So the link is used only on a chat with no saved draft, and only when the chat open in WhatsApp has an empty message box.
- **WhatsApp restores saved drafts late.** A saved draft can appear in the message box a moment after the chat opens, possibly after the title has already changed. So the box must read empty on every poll for a settle window before anything is set.
- **The link brings a windowless WhatsApp to the front.** *Measured.* So a missing window is refused before any navigation.
- **You might be using WhatsApp.** Three options were weighed: always refuse while WhatsApp is frontmost, never refuse, or refuse only when WhatsApp is frontmost *and* the Mac has had keyboard or mouse input recently. The last was chosen, with a 3-minute threshold: it protects you while you are typing in WhatsApp, and still drafts when you have walked away with WhatsApp in front. The threshold is unmeasured and generous on purpose, since a draft that meets it is queued, not lost. It only decides whether the open chat's box may be written. No other chat is opened while WhatsApp is frontmost at all, however idle the Mac, because switching chats under someone reading a chat or watching a video in WhatsApp sends their next typing to the wrong chat.
- **WhatsApp saves a chat's draft late.** WhatsApp may write the text you left in a chat as its saved draft some time after you leave the chat, and the link erases a saved draft. So no other chat is opened until WhatsApp has been in the background for 10 seconds, and a chat's saved draft is read twice, 2 seconds apart, and trusted only when the two reads agree. Both figures are margins, not measured save times; [the safety model](safety.md#what-the-saved-draft-checks-cannot-promise) says what they cannot promise.
- **Several assistants may draft at once.** There is one WhatsApp window, and with `--stdio` each MCP client session usually starts its own server process, so file locks serialise drafts across processes, and drafts that must wait share one queue. The local server's sessions share one process, and the same locks apply.
- **The title is the only proof of which chat is open.** So chats with no name, or a name another chat shares, are refused rather than guessed at.

The text is set once, read back for an exact match, and the title is checked again afterwards. A draft whose text may have been set is never set again, because a retry that went wrong could make things worse. The queue tries a draft again only after a failure that came before anything was set, three tries in all.

Queue a draft that only has to wait
-----------------------------------

**Decision:** when the only reason to stop is one that waiting fixes (you are using WhatsApp, a message box holds text, another draft is in progress), `draft_message` queues the draft and returns at once with an id, and the server places it itself, later, through the same checks. Every other refusal still fails at once.

People run several assistant sessions at a time, and each may draft. Before the queue, their drafts met each other's text in the message box and were refused, and any draft was refused while you were in WhatsApp, so the assistant had to try again. Retrying either holds the assistant's session open for an unknown time or gives up too early, and you may be in WhatsApp for long stretches. Queueing costs nothing in safety, because the draft still passes every check when it is placed, and little in usefulness, because a draft is never sent without you: a draft that lands later is reviewed just the same.

Three consequences shape the queue:

- **Drafts for one chat are placed strictly in order**, each only once the one before has been sent or cleared. This falls out of the rule that a box holding text waits: a second draft never lands on the first.
- **An assistant can learn what became of a draft.** Each draft keeps a state, decided by watching WhatsApp's database (read-only) and the message box, with a check-back hint so assistants check back at sensible times rather than polling. The hint follows the Copernican rule: a wait is likely to last about as long again as it already has. See [the draft queue](architecture.md#the-draft-queue).
- **The queue lives in the server.** It moves only while a server runs. By default that is the local server, which runs while you are logged in; with `--stdio`, a server runs only while a client that started it is open. A queued draft expires after 24 hours rather than landing long after the conversation has moved on. See [the limitations page](limitations.md#queued-drafts-move-only-while-a-server-runs).

Change only the text the server placed
--------------------------------------

**Decision:** `update_draft` may replace, and `cancel_draft` may empty, a message box the server itself wrote to, only while the box holds exactly the text it placed for that draft, compared character for character, and through every other drafting check. This is the one exception to "never write over text in a message box".

An assistant often needs to revise a draft you have not sent, or withdraw one. Drafting again would leave two versions, and the second would wait behind the first until you cleared it by hand. The exception is narrow because the hazard it guards is the same one the rest of drafting guards: text you wrote. The server records the text it placed, and anything else in the box, even one extra space, is taken to be yours and left alone. Before changing a placed draft, the server also checks WhatsApp's database for a message you already sent with that text. The rules are in [the safety model](safety.md#changing-a-placed-draft).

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

Before this, every client started `whatsapp-mcp serve` itself, so macOS held the app running the client responsible for it, and that app needed Full Disk Access and the drafting permission. That had three costs:

- **Grants went to apps far broader than whatsapp-mcp.** A terminal with Full Disk Access gives it to everything run in it, and you needed it in every terminal and editor you ran Claude Code from.
- **Grants did not survive change.** macOS ties a grant to the exact program file and path, so a new terminal, an editor update that replaced its binary, or a move between install methods meant granting again.
- **Queued drafts moved only while a client was open**, because the queue's worker runs inside the server.

A server started by launchd fixes all three, if the grant can live on a program that never changes. That is what the backup launcher already does for Full Disk Access ([the next section](#the-backup-launcher-and-full-disk-access)), so the question was whether it also works for the drafting permission, and for a child that is replaced on every upgrade. *Measured* on macOS 27.3, with a launcher that starts a child process (not by `exec`), as `whatsapp-mcp-backup` does, and a child that reports `AXIsProcessTrusted()` and whether it can read the start of WhatsApp's `ChatStorage.sqlite`:

| Run | Accessibility (`AXIsProcessTrusted`) | Full Disk Access |
|---|---|---|
| launchd starts the launcher, nothing granted (control) | false | denied |
| launcher granted both, in a folder with no other path to it | true | read |
| the child replaced with a different build, launcher unchanged | true | read |
| launchd starts the child directly, child granted Accessibility only | true | denied |

So macOS holds the program launchd started responsible for both permissions, not the child it starts, and a new build of the child needs no new grant. A grant to a program under `/tmp`, a symlink to `/private/tmp`, did not apply: macOS stored it under the `/tmp` path while the program ran from `/private/tmp`. So the launcher lives in the state directory, which has no second path. On macOS 27.3 the drafting permission for programs like this is granted under System & App Protection Override ([#159](https://github.com/swade1987/whatsapp-mcp/issues/159)).

The same launcher binary serves both jobs and picks what to run from its own file name: `whatsapp-mcp-server` runs `whatsapp-mcp serve --http 127.0.0.1:47613`, and any other name runs `whatsapp-mcp backup`. It still takes no flags and reads no environment, so nothing can point it at another command, and the two copies hold separate grants: the backup launcher never gets the drafting permission.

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

The trade-off is that whatever sits at that fixed path gets Full Disk Access on the next hourly run, and, through the server launcher, Full Disk Access and the drafting permission the next time the server starts. The same goes for the transcription tools: `whatsapp-mcp backup` runs `ffmpeg` and `whisper-cli` as found on the `PATH` in the job's plist (`/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin`), and they inherit the grant too. Replacing any of these files needs write access to those locations, which means already running as your user (or as an administrator), so this adds no new attacker. It is still the reason the path is fixed and the launcher accepts no input.

The launcher always runs `whatsapp-mcp backup` with its defaults, so the hourly job cannot be given `--max-transcriptions 0`. To keep it from running ffmpeg and whisper-cli at all, run `whatsapp-mcp setup --skip-model --skip-clients --skip-backup --no-backup-transcription` (which, because of `--skip-clients`, does not install the local server), which creates a file named `no-backup-transcription` in the state directory: a backup run without `--max-transcriptions` then transcribes nothing. The setting lives in a file rather than in the job's arguments so the launcher can go on accepting no input. See [the backup guide](backup.md#voice-note-transcription).

The backup's other choices follow from its purpose, which is to keep what WhatsApp might lose:

- **Append-only.** Rows are never deleted, and triggers abort any `DELETE` on the `chats` and `messages` tables. A message WhatsApp loses is kept and marked with when it went missing; an edited message keeps its earlier text.
- **One transaction per run.** A run that fails part-way writes nothing, so a failure never marks messages as gone.
- **A local file, not a cloud service.** No chat content leaves the Mac.
- **No query tool.** The backup is a plain SQLite file with a documented schema ([the backup guide](backup.md)), which any SQLite client, or an AI assistant with shell access, can query directly.
- **Media is referenced, not copied, except photos you opt into.** The backup records each media file's path and type. Copying every photo and video would multiply its size, so only photos can be copied, only when you turn that on, and as APFS clones that share the original's storage. Photos are small next to video, and they are what people most often want to browse. The copies go in a plain folder per chat, not into `backup.sqlite`, so the database stays small and Finder can open them. See [the backup guide](backup.md#photos).
- **A LaunchAgent, not a daemon.** WhatsApp's data belongs to your login session, so the job runs in it.
