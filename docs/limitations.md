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

Reading needs Full Disk Access and sending needs Accessibility, both granted to the app that runs your MCP client, because macOS protects WhatsApp's data and other apps' windows. See [the configuration guide](configuration.md).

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

WhatsApp titles this chat with the name you saved your own number under, then "(You)", and the server expects exactly that. If your number is saved under two different names, the server cannot tell which one shows, so it expects a plain "You" and the message fails with "WhatsApp did not open chat". The server recognises the chat by the name "You", so this works with WhatsApp in English only. While that chat is the open one in front of you, messages to other chats wait until you open another chat or leave WhatsApp.

### Chats with no name are refused

Without a name there is no title to confirm, so sending to an unnamed chat is left to you.

### Status updates and broadcast lists

These are hidden from `list_chats` and `find_contact` and cannot be sent to, because WhatsApp's own chat list does not show them.

### Queued messages are sent only while a server runs

The server process sends queued messages. If you serve over stdio, the queue is worked only while an MCP client session has a server running; [serving over HTTP](configuration.md#serving-over-http-from-a-launchagent) keeps one running. A message not sent within 24 hours expires.

Reading
-------

### Long messages are truncated

Message text and transcripts are capped at 4,000 characters in tool output, to bound what one message can put in front of the assistant; the [backup](backup.md) keeps the full text.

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

A transcript is cached and reused for as long as the note's audio file is unchanged. To have every note transcribed again on its next read, quit the MCP server and delete `transcripts.sqlite` from the [state directory](configuration.md#where-state-lives); it is recreated empty. The [backup](backup.md) never replaces a transcript it already stored.

### ffmpeg and whisper-cli must be on your PATH

The server looks for `ffmpeg` and `whisper-cli` on the PATH it was started with; if either is missing, voice notes come back as `unavailable` with the reason.

Backup
------

### Media files other than photos are not copied

The backup records where each media file is and what kind it is. It copies the file itself only for photos, and only when you turn that on; see [the backup guide](backup.md#photos). A video, document, sticker or other media file that WhatsApp later deletes is gone, and so is a photo if copying was off or the photo had not been downloaded to the Mac when it was deleted. Voice note transcripts are kept. Copying is also limited to photos WhatsApp has downloaded to this Mac, and a photo you delete from the photos folder is not copied again.

### The launcher's permission is tied to one file

macOS ties the Full Disk Access grant to the exact launcher file, so if it is rebuilt, moved or replaced, you need to grant it again. See [the backup guide](backup.md#the-launcher-and-full-disk-access).
