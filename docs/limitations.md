Limitations
===========

What whatsapp-mcp cannot do today, and why. If you hit something that is not on this list, check [the FAQ](faq.md) and [the troubleshooting guide](troubleshooting.md), then open an issue.

Platform
--------

### macOS only

whatsapp-mcp reads the database of the WhatsApp app for Mac and drives it through the macOS Accessibility API, neither of which exists elsewhere. See the [roadmap](roadmap.md) for other platforms.

### Only the WhatsApp app for Mac, not WhatsApp Web

It needs the native WhatsApp app for Mac (bundle identifier `net.whatsapp.WhatsApp`), because whatsapp-mcp reads the database that app keeps on disk and drafts through its window; WhatsApp Web runs in a browser and offers neither.

### A WhatsApp update can break reading

WhatsApp's database layout is undocumented and can change in any update; when a table or column moves, the affected tool usually fails with an error naming it, and nothing is written.

### A WhatsApp update can break drafting

Drafting finds WhatsApp's chat title, message box and chat list by their Accessibility identifiers; if an update renames one, drafting fails with "an element WhatsApp normally shows is missing" rather than guessing. Reading is unaffected.

Setup
-----

### The first setup downloads about 1.6 GB

Voice note transcription uses Whisper's multilingual `large-v3-turbo` model (`ggml-large-v3-turbo.bin`, about 1.6 GB), so the first setup needs the disk space and a download of that size.

### Two macOS permissions are needed

Reading needs Full Disk Access and drafting needs System & App Protection Override (Accessibility before macOS 27.3), because macOS protects WhatsApp's data and other apps' windows. By default both go to the server launcher; with `--stdio`, to the app that runs your MCP client. Setup cannot see what macOS has granted, so it lists the grants for you to check. See [the configuration guide](configuration.md#macos-permissions).

### The local server is new

*Measured* on macOS 27.3 or later, December 2026: after setup, the server launcher was added under Full Disk Access and System & App Protection Override with the **+** button, and Claude Code then listed chats and placed a draft through the installed server, with no restart of the server. Not yet checked: older macOS versions, and a grant given after a request has already failed, which the server is built to pick up on the next request. If the local server does not work for you, `whatsapp-mcp setup --stdio` returns to the earlier arrangement; please also open an issue.

### The local server uses a fixed port

The server always listens on `127.0.0.1:47613`. If another program takes that port first, the server cannot start, and while it is not running, that program receives the token your clients send. See [the troubleshooting guide](troubleshooting.md#the-port-is-already-in-use) and [the safety model](safety.md#the-local-server).

### One user at a time on a shared Mac

The port is shared by every user account on the Mac, so when two users who both use the local server are logged in at once, only the first one's server gets it. The second user's server cannot start, and their clients reach the first user's server instead, which refuses their token: they see that the server `refused this app's token`. Their clients also send their token to a process that is not theirs, as [the safety model](safety.md#the-local-server) describes. On a Mac where two people use whatsapp-mcp at the same time, the second should run `whatsapp-mcp setup --stdio`.

### A tool call in progress cannot be canceled through the local server

The local server keeps no session between requests, so when your client cancels a tool call it is still waiting on, such as a long transcription, the cancel arrives as a separate request that cannot reach the call. The call runs to the end, and the client ignores its result. This follows from the design and has not been measured with each client. With `--stdio`, a cancel stops the call.

### Any program running as you can use the local server

The token is in a file your user can read, so any program running as you can read it and use the server to read your chats and place drafts, without macOS permissions of its own. It cannot send. See [the safety model](safety.md#the-local-server).

Drafting
--------

### No sending, by design

whatsapp-mcp never sends a message; you read every draft and press send yourself. See [the safety model](safety.md).

### WhatsApp needs a window open

Drafting refuses when WhatsApp has no window, because opening a chat would bring a windowless WhatsApp to the front; it also refuses when WhatsApp is locked. A draft that was already queued waits instead, and is placed once a window is open.

### Not while you are using WhatsApp

While WhatsApp is the frontmost app, drafting never switches chats under you, however long you have been idle: a draft for another chat is queued and placed once WhatsApp has been in the background for 10 seconds, the margin for WhatsApp to save what you left in a chat. A draft for the chat already open is placed once you have not used the Mac for 3 minutes. Either wait can take seconds or many minutes. While you use other apps, drafting does not wait for you. See [Queued drafts](safety.md#queued-drafts).

### Queued drafts move only while a server runs

The queue is worked by a `whatsapp-mcp serve` process. By default that is the local server, which launchd runs while you are logged in, so queued drafts keep moving with every client closed, but not while you are logged out. The same goes for watching placed drafts and for emptying the box of a canceled one.

With `--stdio`, your MCP client starts the server and stops it when it closes. So a queued draft is placed only while some MCP client that runs whatsapp-mcp is open: a Claude Code session, Claude Desktop, Cursor, or any other. Close them all and the draft waits in `drafts.sqlite` until one is open again; it does not matter which, because every server using the same [state directory](configuration.md#where-state-lives) shares the queue.

A draft not placed within 24 hours expires, counted from when it was queued, including time with no server running. So a draft queued just before the server stops (you log out, or with `--stdio` close your client), and not placed before it runs again a day later, expires without ever being placed; the assistant can queue it again.

### Changing a draft after you touch it

`update_draft` and `cancel_draft` change or empty a placed draft's message box only while it holds exactly the text the server placed. Once you have touched it, even to add a space, they leave it alone, and you edit or clear it yourself. Changing a draft in a chat that is not open relies on WhatsApp's saved copy of it; whether WhatsApp saves a draft placed through Accessibility has not been measured by this project.

### A draft that did not verify can be placed twice

A draft whose text was set but did not verify is marked `failed`, and its text may still be in the chat's message box. If the assistant then drafts the same text again, the new draft waits behind the text in the box, and is placed as soon as you send or clear it, so the same message appears a second time. The `failed` reason tells the assistant not to draft the same text again until you have checked the chat. If it does anyway, check the chat before sending anything, and use `cancel_draft` on the second draft.

### Whether you sent a draft is a best guess

`draft_status` reports whether you sent a placed draft by watching WhatsApp's database and the chat's message box. Clearing a draft and sending something unrelated looks the same as sending an edited draft, and some cases have not been measured on real WhatsApp. See [lifecycle and outcomes](architecture.md#lifecycle-and-outcomes).

### Chats far down the chat list

Groups, and one-to-one chats whose phone number WhatsApp does not store, can only be opened by pressing their row in the chat list, and WhatsApp exposes only the rows on screen. Drafting scrolls the list to find the row, then scrolls it back. The list moves about two rows per scroll (WhatsApp 26.49, December 2026, reported by a community fork and not yet repeated by this project), so a chat far down takes a while to reach. Whether scrolling can raise WhatsApp's window has not been measured. It gives up at the end of the list, after 1,500 scrolls (about 3,000 rows), or after 15 seconds of scrolling, whichever comes first, and stops, queuing the draft, if WhatsApp comes to the front while it scrolls. How far down 15 seconds reaches has not been measured. Scrolling back is limited to 15 seconds too, so after a long search the list can be left part of the way down. For a chat further down than that, open or pin it, then ask again.

An archived chat is looked for the same way in the Archived list, which drafting opens first. Scrolling the Archived list has not been measured on real WhatsApp either.

### Going back from the Archived list is best effort

To reach an archived chat without a phone number, drafting opens the Archived list, presses the chat's row, then presses the list's Back button to return to the main chat list. If the Archived list was scrolled to find the row, it is scrolled back first. Back is not pressed if you start using WhatsApp meanwhile, which leaves the Archived list showing. If Back cannot be found or pressed, the draft is still placed and checked, and WhatsApp is left on the Archived list; press Back yourself. Going back has been checked in two runs in one test chat on one WhatsApp version, both reaching a row already on screen in the Archived list.

### Archived chats need WhatsApp in English

The "Archived" entry is found by its English label, so with WhatsApp in another language, archived chats without a phone number cannot be reached.

### Chats with text in the message box wait

If a chat already has an unsent draft or text in its message box, the draft is queued until you send or clear that text, because opening the chat could erase or overwrite text that may be yours. Drafts for one chat are placed one at a time, in order, each once you have sent or cleared the one before.

### Chats that share a name are refused

WhatsApp's title is the only way to confirm the right chat is open, so when two chats have the same name, drafting refuses rather than guess; rename one in WhatsApp to draft into it.

### Chats with no name are refused

Without a name there is no title to confirm, so drafting into an unnamed chat is left to you.

### Status updates and broadcast lists

These are hidden from `list_chats` and `find_contact` and cannot be drafted into, because WhatsApp's own chat list does not show them.

### One draft at a time

Drafts are placed one at a time across every whatsapp-mcp process on your Mac, because there is only one WhatsApp window; a draft that waits more than 30 seconds for another is queued.

Reading
-------

### Long messages are truncated

Message text and transcripts are capped at 4,000 characters in tool output, to bound what one message can put in front of the assistant; the [backup](backup.md) keeps the full text.

### Pinned chats are not listed first

WhatsApp shows pinned chats at the top of its own chat list. `list_chats` does not: it orders every chat by the time of its last message, newest first, so a small `limit` returns your most recent chats and a pinned chat whose last message is old can fall outside it. Each chat still carries `pinned`, so the assistant can tell which are pinned. A chat with no last-message time at all comes last. `find_contact` orders its matches the same way.

### Search covers message text only

`search_messages` matches message text and captions, not voice note transcripts, which live in a separate cache; the backup can search both.

### Media other than voice notes is not shown

Images, videos, documents and stickers come back with kind `media` and only their caption, if any, because whatsapp-mcp only interprets text and voice notes.

Voice notes
-----------

### Only voice notes downloaded to your Mac

A voice note whose audio WhatsApp has not downloaded comes back as `not_downloaded`, because there is nothing to transcribe.

### Five new transcriptions per read

`read_chat` transcribes at most five uncached voice notes per call and marks the rest `pending`, so one call cannot run for minutes; read the chat again to continue.

### Transcripts can be wrong, and are kept once made

A transcript is Whisper's best guess and can mishear names or words. Each 30-second window of a note is transcribed on its own, without the previous window's text as a prompt, because that prompt can make one repeated phrase loop to the end of the note. Earlier versions used that prompt, so a transcript one of them made can end in such a loop.

A transcript is cached and reused for as long as the note's audio file is unchanged. To have every note transcribed again on its next read, stop the MCP server, delete `transcripts.sqlite` from the [state directory](configuration.md#where-state-lives), and start the server again; the file is recreated empty. Stop the local server with `launchctl bootout gui/$(id -u)/com.swade1987.whatsapp-mcp.server` and start it again with `whatsapp-mcp setup`; with `--stdio`, quit your clients instead. The [backup](backup.md) never replaces a transcript it already stored.

### ffmpeg and whisper-cli must be on your PATH

The server looks for `ffmpeg` and `whisper-cli` on the PATH it was started with; if either is missing, voice notes come back as `unavailable` with the reason. The local server's PATH covers both Homebrew locations; with `--stdio`, it is whatever your client starts it with.

Backup
------

### Media files other than photos are not copied

The backup records where each media file is and what kind it is. It copies the file itself only for photos, and only when you turn that on; see [the backup guide](backup.md#photos). A video, document, sticker or other media file that WhatsApp later deletes is gone, and so is a photo if copying was off or the photo had not been downloaded to the Mac when it was deleted. Voice note transcripts are kept. Copying is also limited to photos WhatsApp has downloaded to this Mac, and a photo you delete from the photos folder is not copied again unless you [ask for that](backup.md#copy-photos-again).

### The launchers' permissions are tied to one file each

macOS ties a grant to the exact launcher file, so if `whatsapp-mcp-server` or `whatsapp-mcp-backup` is rebuilt, moved or replaced, you need to grant it again. See [the backup guide](backup.md#the-launcher-and-full-disk-access).
