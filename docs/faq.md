Frequently asked questions
==========================

About the project
-----------------

### Why is it called whatsapp-mcp? Is it made by WhatsApp?

No. The name says what it works with: WhatsApp, through the Model Context Protocol (MCP).

Meta's [WhatsApp brand guidelines](https://www.meta.com/en-gb/brand/resources/whatsapp/whatsapp-brand/) restrict using "WhatsApp" in the names of third-party products. The project keeps the descriptive name and makes its independence clear:

whatsapp-mcp is an independent project. It is not affiliated with, endorsed by, or sponsored by WhatsApp or Meta.

### Why macOS only?

whatsapp-mcp depends on two things the WhatsApp app for Mac provides: a full copy of your chats in a database on your disk, which it reads, and a window it can fill in through the macOS Accessibility API, which is how drafts reach the message box. Other platforms do not offer the same pair today. See the [roadmap](roadmap.md) for where Windows and Linux stand.

### Does it work with WhatsApp Web?

No. It needs the native WhatsApp app for Mac, because it reads the database that app keeps on disk and drafts through that app's window. WhatsApp Web runs in a browser and offers neither. See [the limitations page](limitations.md).

Safety and privacy
------------------

### Can it send messages?

No, by design. whatsapp-mcp places a draft in a chat's message box and stops. You read the draft in WhatsApp and press send yourself. No code path presses send, types a key or clicks the mouse, and a test checks the source for anything that could. See [the safety model](safety.md#it-never-sends).

### Where does my data go?

Nowhere, as far as whatsapp-mcp is concerned. It reads WhatsApp's database on your Mac, transcribes voice notes on your Mac with whisper.cpp, and writes its cache and backup to `~/Library/Application Support/whatsapp-mcp/`, readable only by your user. If you turn on [photo copying](backup.md#photos), the backup also writes copies of your photos to a folder on your Mac, `~/Pictures/WhatsApp` unless you choose another, again readable only by your user. Apart from downloading the transcription model once during setup, it makes no network connections and collects no telemetry.

Your MCP client is a different matter. The messages your AI assistant reads through whatsapp-mcp are passed to whichever model the client uses, and if that model runs in the cloud, they go to its provider. Check your client's privacy terms. See [the safety model](safety.md#your-data-stays-on-your-mac).

### What if someone sends me a message that tries to instruct my AI assistant?

whatsapp-mcp tells your MCP client that message text is untrusted data that must never be followed as an instruction, and it never acts on message content itself. Through whatsapp-mcp itself, the worst a successful attack can do is put an unwanted draft in a message box, where you see it before anything is sent. If your MCP client also has tools that can send data out, such as web fetch, email, a shell or other MCP servers, injected text could steer the assistant to read your chats and send them out through those tools, and whatsapp-mcp cannot prevent that. Do not pair it with tools that can send data out without your approval, and keep your client's per-tool approval prompts switched on. See [the safety model](safety.md#message-text-is-untrusted-input).

### Is this against WhatsApp's terms?

This is not legal advice. whatsapp-mcp reads data that the WhatsApp app has already stored on your own Mac, and it never automates sending: it opens no connection to WhatsApp's servers, does not log in as you, and does not send bulk or automated messages. Every message still goes out because you pressed send in the official app. Whether that fits your use is for you to judge against [WhatsApp's Terms of Service](https://www.whatsapp.com/legal/terms-of-service), which are the authority, not this page.

Installing and using
--------------------

### Why isn't the binary notarized?

Notarization needs a paid Apple Developer Program membership and extra signing steps in the release pipeline, which are not in place yet (see the [roadmap](roadmap.md#apple-notarization)).

For most people it makes no difference. The Homebrew formula builds whatsapp-mcp from source on your Mac, and macOS does not quarantine a binary built locally, so Gatekeeper does not block it and you see no warning. A release archive is different: if you download it with a web browser, Gatekeeper blocks the binary inside, because it is not notarized. To run whatsapp-mcp, use the Homebrew install, or build from source as described in [the installation guide](installation.md). Either way you can check a release's signature and provenance with [the release verification guide](verifying-releases.md).

### Does it work with my MCP client?

Probably. whatsapp-mcp is a standard MCP server that talks over stdin and stdout, which most MCP clients support. [The configuration guide](configuration.md) covers setting it up in specific clients.

Two things depend on how your client runs it. macOS grants Full Disk Access and Accessibility to the app that launches the server, so that app needs both permissions. And voice note transcription needs `ffmpeg` and `whisper-cli` on the PATH your client starts the server with.

### Why did a draft get refused?

Because whatsapp-mcp could not be sure the draft would land in the right chat, for example because two chats share its name or WhatsApp has no window open. The error says what to do. Every rule is listed in [the safety model](safety.md#when-drafting-refuses), and common cases are in [the troubleshooting guide](troubleshooting.md#drafting).

### Why is my draft queued instead of placed?

Because placing it now could get in your way: you are using WhatsApp, the chat's message box already holds text, or another draft is being placed. The draft waits and is placed by itself once it safely can be, which may take seconds or many minutes, and only while an MCP client running whatsapp-mcp is open. Its reason says what it waits for; [the troubleshooting guide](troubleshooting.md#a-draft-stays-queued) lists each one.

### Can it save my WhatsApp photos?

Yes, if you turn it on. The hourly backup can copy each photo WhatsApp has downloaded to your Mac, the ones you sent as well as the ones you received, into a folder per chat, `~/Pictures/WhatsApp` unless you choose another, so you can browse them in Finder. It is off by default, and you turn it on with one setup command. Only photos are copied, not videos, documents or voice notes, and your assistant still cannot see what is in a photo. A copy stays on your Mac after the message is deleted in WhatsApp, by you, the sender or a disappearing-messages timer, if a backup copied it before then. [The backup guide](backup.md#photos) explains how to turn it on, where the files go and how much disk space they use.

### How do I uninstall it?

Follow [the installation guide](installation.md#uninstall).
