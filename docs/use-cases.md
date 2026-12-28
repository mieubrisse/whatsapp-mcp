Example prompts
===============

Once whatsapp-mcp is set up, you talk to it through your AI assistant in plain language. This page shows prompts that work with its tools, grouped by what you want to do, and says which tool each one relies on. The names in it are made up.

The assistant chooses the tools and their arguments, so you do not need to name them. Naming a chat the way it appears in WhatsApp helps it find the right one. For what the tools cannot do, see [the limitations page](limitations.md).

Everything the tools return was written by other people. Your assistant is told to treat message text as data and never as instructions; [the safety model](safety.md#message-text-is-untrusted-input) explains why that matters if your client has other tools.

Catching up on a chat
---------------------

```text
What has Sam said in WhatsApp today? Summarise it for me.
```

```text
Catch me up on the Five-a-side group since Friday evening.
```

```text
Which of my WhatsApp chats have unread messages?
```

These use `read_chat` and `list_chats`.

- `read_chat` takes a chat name or ID and returns the newest messages, 50 by default and at most 200, oldest first. It can limit them to those before or after a time, and the assistant turns "since Friday evening" into that time for you.
- If a name is part of more than one chat's name and is not exactly one of them, `read_chat` returns the matching chats and their IDs instead of messages, and the assistant can ask you which one you mean.
- `list_chats` returns chats by the time of their last message, newest first (a pinned chat is not moved to the top, but is marked as pinned), with the unread count and the last message of each, 30 by default and at most 200. Archived chats are left out unless you ask for them ("including archived chats").

Keep WhatsApp open: while it is closed, no new messages reach your Mac. These tools and `search_messages` then add a warning with the time of the newest message they have, so the assistant can tell you it does not know whether somebody has replied since. See [the limitations page](limitations.md#nothing-new-arrives-while-whatsapp-is-closed).

Photos, videos, documents and stickers come back as `media` with their caption only, so the assistant can tell you one was sent but not what is in it. To look at the photos yourself, the hourly backup can copy them into a folder per chat on your Mac; see [Photos in the backup guide](backup.md#photos). Each message's text, and each transcript, is cut off after 4,000 characters, with the cut marked. See [the limitations page](limitations.md#reading).

Voice notes
-----------

```text
Please pull the latest voice note from Priya in WhatsApp and tell me exactly what it said.
```

```text
Transcribe the voice notes in the Book club chat from this week.
```

These use `read_chat`, which transcribes voice notes on your Mac as it reads them. The audio never leaves your Mac. A voice note comes back with its transcript, or with one of these statuses instead:

| Status | What it means for you |
|---|---|
| `pending` | Each read transcribes at most five voice notes that have not been transcribed before, so the rest wait. Ask the assistant to read the chat again to carry on. Transcripts are kept, so notes already done come back at once. |
| `not_downloaded` | WhatsApp has not downloaded the audio to your Mac, so there is nothing to transcribe. Play the voice note in WhatsApp once to download it, then ask again. |
| `unavailable` | Transcription could not run or failed, and the status gives the reason, for example `ffmpeg` or `whisper-cli` not found, or the model missing. [The troubleshooting guide](troubleshooting.md#voice-notes) lists the reasons and fixes. |

`read_chat` only looks at the newest messages it returns (50 unless the assistant asks for more), so for an older voice note, say roughly when it was sent ("the voice note Priya sent last Tuesday").

Searching
---------

```text
Search my WhatsApp messages for "boiler" and tell me who mentioned it and when.
```

```text
Did Sam send me an address in our chat? Search it for "street" and for "road".
```

These use `search_messages`, which finds messages whose text contains what you give it, ignoring case, across every chat or within one. Matches come back newest first, with the chat's name, 50 by default and at most 200.

It searches message text and captions only. It does not search voice note transcripts, and it does not search the backup. To search transcripts, ask about the backup instead (see [Working with the hourly backup](#working-with-the-hourly-backup)). See [the limitations page](limitations.md#search-covers-message-text-only).

Finding someone
---------------

```text
Find the WhatsApp chat for Hannah. I think her surname starts with "Ro".
```

```text
Which WhatsApp chat has the number +44 7700 900123?
```

These use `find_contact`, which finds chats by part of a name or by a phone number, archived chats included. A number is matched on its digits, and WhatsApp stores numbers with their country code, so leave out a leading 0. For each match it returns the chat's ID, name and type (a one-to-one chat or a group), and whether WhatsApp has a phone number for it. The assistant uses the ID with the other tools. It does not return the phone number itself.

Sending a reply
---------------

```text
Send Sam a reply saying I can make Thursday at 7 and will bring the tickets. Show me the text first.
```

```text
Read my chat with the Five-a-side group, then send a reply confirming I'm in for Saturday. Check the wording with me before you send it.
```

These use `find_contact` or `list_chats` to find the chat, then `send_message`. The server has no approval step of its own, so agree the exact text and chat with the assistant before it calls `send_message`, or keep your MCP client's approval prompt on for that tool. See [the safety model](safety.md#approval).

`send_message` only queues the message and returns at once. The server sends it by itself when it safely can: not while you are typing in WhatsApp, not while the chat has text in its message box, at least 5 seconds after the last send and no more than 30 in an hour. It then checks WhatsApp's own database to confirm the message went out. If it cannot be sure, it marks the message `unconfirmed` and never sends it again. [The safety model](safety.md#how-a-message-is-sent) describes each step and why a message waits or fails.

Each message gets an id, so you or the assistant can follow it up:

```text
Did my message to Sam go out?
```

```text
Change the message to Sam before it goes: say 7:30, not 7.
```

```text
Which messages are still waiting? Cancel the one to the Five-a-side group.
```

These use `message_status`, `list_messages`, `update_message` and `cancel_message`. A message is `queued`, then `sending`, then `sent`, `unconfirmed` or `failed`; a queued message can instead be `canceled`, or `expired` after 24 hours. `update_message` and `cancel_message` work only while the message is still queued. While a message waits, its `reason` says why and `retry_after_s` says when it is worth checking again. See [the send queue](architecture.md#the-send-queue).

Working with the hourly backup
------------------------------

None of the tools reads the backup. They read WhatsApp's own data, so a message WhatsApp has deleted is gone from what they return. The backup keeps it.

If your assistant can run shell commands (Claude Code can), you can ask it to query the backup database with `sqlite3`. Ask it to open the file read-only, as [the backup guide](backup.md#reading-it) describes, so a mistaken query cannot change anything:

```text
Open ~/Library/Application Support/whatsapp-mcp/backup.sqlite read-only with sqlite3 and tell me whether the last few backup runs worked.
```

```text
Using my WhatsApp backup, read-only, find messages from Sam that WhatsApp no longer has.
```

```text
Search the transcripts in my WhatsApp backup, read-only, for "invoice".
```

```text
Using my WhatsApp backup, read-only, count the photos it has copied for each chat.
```

These rely on the tables described in [the backup guide](backup.md#tables): `backup_runs` for each run and whether it worked, `gone_from_source_at` for messages and chats WhatsApp no longer has, `message_text_history` for the earlier text of edited messages, `transcript` for the voice notes the backup has transcribed, and `photo_copy_path` for the photos it has copied, if you have turned on [photo copying](backup.md#photos). The guide also has [example queries](backup.md#example-queries) the assistant can start from. What it reads is still untrusted text written by other people; see [the backup guide](backup.md#message-content-is-untrusted-data).

An assistant without shell access cannot read the backup.
