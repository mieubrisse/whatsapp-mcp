Security policy
===============

whatsapp-mcp reads your private messages and can place text in WhatsApp's message box, so a security bug here can expose or misuse what is in your chats.

Supported versions
------------------

Security fixes go into the latest minor release of 1.x. Fixes are not backported to older minor releases, so upgrade to the latest release to get them.

| Version | Supported |
|---|---|
| Latest 1.x minor release | Yes |
| Older 1.x minor releases | No |
| Anything before 1.0.0 | No |

Before the first release, and for builds from `main`, report against the latest commit on `main`.

Reporting a vulnerability
-------------------------

Report vulnerabilities privately through GitHub's private vulnerability reporting: open the repository's **Security** tab and choose **Report a vulnerability**, or go straight to <https://github.com/swade1987/whatsapp-mcp/security/advisories/new>.

Never report a vulnerability in a public issue, pull request or discussion. A public report tells attackers about the problem before users have a fix.

A useful report includes:

- the whatsapp-mcp version (`whatsapp-mcp --version`), your macOS version and your MCP client
- what an attacker can do, and what they need first (for example, a message sent to you, or code already running on your Mac)
- steps to reproduce, or a proof of concept

Leave real message content, contact names and phone numbers out of the report. Made-up values are enough to show the problem.

What happens next
-----------------

These are targets, not guarantees.

- Acknowledgement of your report within 3 business days.
- An initial assessment within 10 business days, saying whether the report is accepted as a vulnerability, how severe it is, and the planned next step.

Accepted reports are fixed in a new release and disclosed through a GitHub security advisory once the fix is available. You are credited in the advisory unless you ask not to be.

Scope
-----

In scope is anything in this repository that could:

- send a WhatsApp message that was not queued through `send_message`, or send one message more than once
- send a message to a chat other than the one requested, or text other than the text queued
- send, overwrite or erase text the user typed in a message box or saved draft
- open a chat, set the message box or press send while WhatsApp is, or just was, the frontmost app, other than as [the safety model](https://github.com/swade1987/whatsapp-mcp/blob/main/docs/safety.md#while-whatsapp-is-in-front-of-you) allows
- write to WhatsApp's database, which whatsapp-mcp opens read-only
- leak message content, transcripts or the backup off your Mac
- let message text defeat the server's untrusted-data framing, for example text that passes itself off as tool output or as the server's own instructions (prompt injection; the framing is in `pkg/commands/serve/tools.go`)
- let message text, or anything else, get around one of the checks a send must pass ([the safety model](https://github.com/swade1987/whatsapp-mcp/blob/main/docs/safety.md))
- reach the local server (`whatsapp-mcp serve --http`, which setup installs by default) without its bearer token, from another machine, or from a web page; make it listen on anything but a loopback address; or make it, the bridge (`whatsapp-mcp connect`) or `whatsapp-mcp headers` reveal the token or accept a token file it should refuse (`pkg/localhttp`, `pkg/commands/serve/http.go`)
- make a launcher in the state directory run anything other than `whatsapp-mcp serve --http 127.0.0.1:47613` (as `whatsapp-mcp-server`) or `whatsapp-mcp backup` (as any other name), since each holds macOS permissions (`cmd/whatsapp-mcp-backup`)

Out of scope:

- vulnerabilities in WhatsApp, macOS, your MCP client or the AI model itself; report those to their vendors
- an AI model following instructions found in message text that whatsapp-mcp labels as untrusted data; the server can label message text, but it cannot stop a model from obeying what it reads
- another process running as you reading the backup or transcripts in `~/Library/Application Support/whatsapp-mcp/`; macOS trusts processes running as the same user everywhere outside locations it protects with privacy permissions, and that directory is not one of them
- another process running as you reading the local server's token from that directory and using the server, which lets it read your chats and send messages without macOS permissions of its own; this is a known limit, described in [docs/safety.md](docs/safety.md#the-local-server), and `whatsapp-mcp setup --stdio` avoids it
- a program on your Mac that listens on `127.0.0.1:47613` while the local server is not running, and so receives the token and requests from the bridge or Claude Code's `headersHelper`; this is a known limit, also described in [docs/safety.md](docs/safety.md#the-local-server)
- the documented behaviour in [docs/limitations.md](docs/limitations.md), unless you can show it is exploitable

The backup holds your message history in a plain SQLite database, protected only by your macOS user account and FileVault, if you have it turned on.

[docs/safety.md](docs/safety.md) describes the protections whatsapp-mcp is meant to provide. A way around any of them is in scope.

Verifying releases
------------------

Release archives are signed, and come with checksums, build provenance attestations and SBOMs. [docs/verifying-releases.md](docs/verifying-releases.md) shows how to check that a download was built by this repository's release workflow and has not been altered.
