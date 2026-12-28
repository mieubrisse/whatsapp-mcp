Limitations
===========

What whatsapp-mcp cannot do today, and why. If you hit something that is not on this list, check [the FAQ](faq.md) and [the troubleshooting guide](troubleshooting.md), then open an issue.

Platform
--------

### macOS only

whatsapp-mcp reads the database of the WhatsApp app for Mac and drives it through the macOS Accessibility API, neither of which exists elsewhere. See the [roadmap](roadmap.md) for other platforms.

### Only the WhatsApp app for Mac, not WhatsApp Web

It needs the native WhatsApp app for Mac (bundle identifier `net.whatsapp.WhatsApp`), because whatsapp-mcp reads the database that app keeps on disk and sends through its window; WhatsApp Web runs in a browser and offers neither.

### A WhatsApp update can break reading

WhatsApp's database layout is undocumented and can change in any update; when a table or column moves, the affected tool usually fails with an error naming it, and nothing is written.

### A WhatsApp update can break sending

Sending finds WhatsApp's chat title, message box, send button and chat list by their Accessibility identifiers; if an update renames one, messages fail with "an element WhatsApp normally shows is missing" or "WhatsApp's send button was not found" rather than guessing, and nothing is pressed. Reading is unaffected.

Setup
-----

### The first setup downloads about 1.6 GB

Voice note transcription uses Whisper's multilingual `large-v3-turbo` model (`ggml-large-v3-turbo.bin`, about 1.6 GB), so the first setup needs the disk space and a download of that size.

### Two macOS permissions are needed

Reading needs Full Disk Access and sending needs System & App Protection Override (Accessibility before macOS 27.3), because macOS protects WhatsApp's data and other apps' windows. By default both go to the server launcher; with `--stdio`, to the app that runs your MCP client. Setup cannot see what macOS has granted, so it lists the grants for you to check. See [the configuration guide](configuration.md#macos-permissions).

### The local server is new

*Measured* on macOS 27.3 or later, December 2026: after setup, the server launcher was added under Full Disk Access and System & App Protection Override with the **+** button, and Claude Code then listed chats and placed a draft through the installed server (upstream's release, which drafts; sending through it has not been checked), with no restart of the server. Not yet checked: older macOS versions, and a grant given after a request has already failed, which the server is built to pick up on the next request. If the local server does not work for you, `whatsapp-mcp setup --stdio` returns to the earlier arrangement; please also open an issue.

### The local server uses a fixed port

The server always listens on `127.0.0.1:47613`. If another program takes that port first, the server cannot start, and while it is not running, that program receives the token your clients send. See [the troubleshooting guide](troubleshooting.md#the-port-is-already-in-use) and [the safety model](safety.md#the-local-server).

### One user at a time on a shared Mac

The port is shared by every user account on the Mac, so when two users who both use the local server are logged in at once, only the first one's server gets it. The second user's server cannot start, and their clients reach the first user's server instead, which refuses their token: they see that the server `refused this app's token`. Their clients also send their token to a process that is not theirs, as [the safety model](safety.md#the-local-server) describes. On a Mac where two people use whatsapp-mcp at the same time, the second should run `whatsapp-mcp setup --stdio`.

### A tool call in progress cannot be canceled through the local server

The local server keeps no session between requests, so when your client cancels a tool call it is still waiting on, such as a long transcription, the cancel arrives as a separate request that cannot reach the call. The call runs to the end, and the client ignores its result. This follows from the design and has not been measured with each client. With `--stdio`, a cancel stops the call.

### Any program running as you can use the local server

The token is in a file your user can read, so any program running as you can read it and use the server to read your chats and send messages, without macOS permissions of its own. The send queue's checks and its hourly cap still apply. See [the safety model](safety.md#the-local-server).

Sending
-------

### The send button is not always found

The server presses WhatsApp's send button found by its Accessibility identifier, `ChatBar_SendButton`, which comes from another project. Of the first two live sends, one found the button and sent, and one did not find it. Why is not yet known. The server now waits up to 5 seconds for the button to show after setting the text (1 second with WhatsApp in front, and then again once it is in the background), and tries a message whose button never showed up to three times. Each time nothing is pressed and the text is taken back out of the box, and the reason says what was found instead of the button. The server's log says more, on a line `send button not found`: the state of WhatsApp's window and what stood around the message box. See [the safety model](safety.md#the-send-button).

### No approval step in the server

A queued message is sent when its turn comes, with no further question to you. Approval happens in your conversation with the assistant, and your client's per-tool approval prompt is where you see the exact text. A gate in the server is tracked as KEV-1554. See [the safety model](safety.md#approval).

### WhatsApp needs a window open

Messages wait while WhatsApp has no window, because opening a chat would bring a windowless WhatsApp to the front; they also wait while WhatsApp is locked or not running.

### Not while you are typing in WhatsApp

While WhatsApp is the frontmost app, a message goes out only when the open chat's message box is empty and you have not used the keyboard or mouse for 3 seconds, or 10 seconds for a message to another chat. For another chat, WhatsApp switches to it for a moment and then back to yours. Nothing is sent in front while an app is using a microphone, since you may be dictating or recording a voice note, nor on macOS before 14.2, which does not say whether one is. A chat that is not on screen in the chat list waits until it is, or until you leave WhatsApp. If you have tapped Reply on a message and not typed yet, the box is empty, and a message to that chat may go out as that reply. After WhatsApp leaves the front, nothing is sent for 10 seconds, while it may still be saving what you left in a chat. The wait can take seconds or many minutes; you do not have to leave WhatsApp to end it. See [When a message waits](safety.md#when-a-message-waits).

### One message at a time, at a human pace

The server sends one message at a time, at least 5 seconds apart and at most 30 an hour, and waits for each to be confirmed (up to 60 seconds) before the next. A long queue takes a while to drain; messages over the hourly cap wait rather than fail.

### Whether a message went out is inferred

After pressing send, the server looks for a message from you with the same text in WhatsApp's database. It does the same when its text leaves the box before it presses send, since you may have sent it by hand. One not seen within 60 seconds is reported `unconfirmed`: it may or may not have gone out, and you need to check the chat. How long WhatsApp takes to write a sent message to its database, and whether it stores exactly the text that was set, have not been measured.

### Messages cannot be changed once sending starts

`update_message` and `cancel_message` work only while a message is `queued`. Once it is `sending`, a message is sent or failed; there is no unsend.

### Chats far down the chat list

Groups, and one-to-one chats whose phone number WhatsApp does not store, can only be opened by pressing their row in the chat list, and WhatsApp exposes only the rows on screen. The server scrolls the list to find the row, then scrolls it back. The list moves about two rows per scroll (measured), so a chat far down takes a while: hundreds of scrolls down and as many back. Whether scrolling can raise WhatsApp's window has not been measured. It gives up at the end of the list or after 1,500 scrolls, about 3,000 rows, and stops if you start using WhatsApp while it scrolls. A message to a chat further down than that fails; open or pin the chat, then queue it again.

An archived chat is looked for the same way in the Archived list, which the server opens first. Scrolling the Archived list has not been measured on real WhatsApp either.

### Going back from the Archived list is best effort

To reach an archived chat without a phone number, the server opens the Archived list, presses the chat's row, then presses the list's Back button to return to the main chat list. If the Archived list was scrolled to find the row, it is scrolled back first. Back is not pressed if you start using WhatsApp meanwhile, which leaves the Archived list showing. If Back cannot be found or pressed, the send goes ahead, and WhatsApp is left on the Archived list; press Back yourself. Going back has been checked in two runs in one test chat on one WhatsApp version, both reaching a row already on screen in the Archived list.

### Archived chats need WhatsApp in English

The "Archived" entry is found by its English label, so with WhatsApp in another language, archived chats without a phone number cannot be reached.

### Chats with text in the message box wait

If a chat has an unsent draft or text in its message box, other than exactly the message's text, its messages wait until you send or clear that text, because opening the chat could erase or overwrite text that may be yours. Messages to other chats go ahead.

Text in the box of whichever chat is open in WhatsApp holds up every message until WhatsApp has saved it as that chat's draft. Once it has, the server switches away from that chat, leaving the text where it is. Whether WhatsApp saves the draft of a chat that is still open has not been measured; if it saves only when you leave the chat, the open chat's text still holds up every message. See [the safety model](safety.md#leaving-text-in-another-chat).

### Chats that share a name are refused

WhatsApp's title is the only way to confirm the right chat is open, so when two chats have the same name, `send_message` refuses rather than guess; rename one in WhatsApp to send to it.

### Your chat with yourself

WhatsApp stores this chat as "You" and titles it "My notes (You)" (read from WhatsApp 26.49.75), and the server expects exactly those two texts. So it can only work with WhatsApp in English, and if a WhatsApp update changes the title, a message there fails with "WhatsApp did not open chat" and nothing is sent. While that chat is the open one in front of you, messages to other chats wait until you open another chat or leave WhatsApp. **Not yet verified on real WhatsApp:** that a message to this chat goes out, and that its row in the chat list reads the same as its title.

### Chats with no name are refused

Without a name there is no title to confirm, so sending to an unnamed chat is left to you.

### Status updates and broadcast lists

These are hidden from `list_chats` and `find_contact` and cannot be sent to, because WhatsApp's own chat list does not show them.

### Queued messages are sent only while a server runs

The queue is worked by a `whatsapp-mcp serve` process. By default that is the local server, which launchd runs while you are logged in, so queued messages keep moving with every client closed, but not while you are logged out.

With `--stdio`, your MCP client starts the server and stops it when it closes, so a queued message is sent only while some MCP client that runs whatsapp-mcp is open. It does not matter which, because every server using the same [state directory](configuration.md#where-state-lives) shares the queue.

A message not sent within 24 hours expires, counted from when it was queued, including time with no server running.

Reading
-------

### Nothing new arrives while WhatsApp is closed

whatsapp-mcp reads the copy of your chats that the WhatsApp app keeps on your Mac, and only the running app adds to it. While WhatsApp is closed, `list_chats`, `read_chat` and `search_messages` still answer, from the copy as it was, and put a `warning` in the result that WhatsApp is not running, with the time of the newest message in any chat. Open WhatsApp to bring the copy up to date.

No warning means only that WhatsApp is running. The server does not check that WhatsApp is online or has finished fetching messages, so just after you open it, or with no internet connection, the copy can still be behind.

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
