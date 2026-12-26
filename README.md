whatsapp-mcp
============

[![ci](https://github.com/swade1987/whatsapp-mcp/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/swade1987/whatsapp-mcp/actions/workflows/ci.yml)
[![OpenSSF Scorecard](https://api.securityscorecards.dev/projects/github.com/swade1987/whatsapp-mcp/badge)](https://scorecard.dev/viewer/?uri=github.com/swade1987/whatsapp-mcp)
[![Latest release](https://img.shields.io/github/v/release/swade1987/whatsapp-mcp)](https://github.com/swade1987/whatsapp-mcp/releases/latest)
[![License: MIT](https://img.shields.io/github/license/swade1987/whatsapp-mcp)](LICENSE)
[![Documentation](https://img.shields.io/badge/docs-website-blue)](https://swade1987.github.io/whatsapp-mcp/)

whatsapp-mcp is an [MCP](https://modelcontextprotocol.io) server for macOS that lets your AI assistant work with your WhatsApp chats. It reads the database the WhatsApp app for Mac keeps on your Mac, read-only, so your assistant can list your chats, read them, search your messages and find contacts. Voice notes are transcribed on your Mac with whisper.cpp. When you want a reply, you agree the text with your assistant, and it queues the message; whatsapp-mcp sends it through the WhatsApp app, one message at a time, when you are not busy in WhatsApp, and never over text you typed.

whatsapp-mcp is an independent project. It is not affiliated with, endorsed by, or sponsored by WhatsApp or Meta.

It runs on macOS 13 Ventura or later. Windows: planned, being evaluated. Linux: not currently possible without an unofficial WhatsApp client.

```mermaid
flowchart LR
    client["Your AI assistants<br/>(MCP clients)"] <--> server["whatsapp-mcp<br/>(local server on your Mac)"]
    server -- "reads, read-only" --> db[("WhatsApp's database<br/>on your Mac")]
    server -- "transcribes voice notes locally" --> whisper["ffmpeg and whisper.cpp"]
    server -- "sends queued messages" --> app["WhatsApp app for Mac"]
```

Quick start
-----------

You need a Mac with the WhatsApp app installed and signed in, an MCP client such as Claude Code, Claude Desktop or Cursor, and [Homebrew](https://brew.sh).

```console
brew install swade1987/tap/whatsapp-mcp
whatsapp-mcp setup
```

Setup downloads the speech recognition model (about 1.6 GB), installs whatsapp-mcp as a small server that runs in the background while you are logged in, connects the MCP clients it finds to it, and installs an hourly backup of your chats. Setup ends with a list of what is left for you to do: the macOS permissions to grant and the apps to restart. Follow every step on it; [the installation guide](docs/installation.md#grant-the-macos-permissions) explains each one. Reading your chats needs Full Disk Access, and sending messages needs one more permission. Both go to two small launcher files that setup installs, not to your terminal or client apps, and they survive upgrades, so you grant them once. The hourly backup can also copy your WhatsApp photos into a folder per chat on your Mac, where they stay; that is off until you [turn it on](docs/backup.md#photos).

If you would rather have only one binary of your own build hold the permissions, or want hourly backups run by the server itself, `whatsapp-mcp http install` runs the server as a LaunchAgent in place of the one setup installs ([how](docs/configuration.md#serving-over-http-from-a-launchagent)). Another machine of yours can reach that server through a proxy such as `tailscale serve`, with a token of its own ([how](docs/configuration.md#reaching-the-server-from-another-machine)).

Then ask your assistant about your chats, for example "What has Sam said in WhatsApp today?". For more prompts, from reading voice notes to sending a reply, read the [example prompts](docs/use-cases.md).

If you want to know more about installing, read the [installation guide](docs/installation.md).

Safety
------

- whatsapp-mcp sends only what your assistant queued with `send_message`. Approve the text in your conversation with the assistant: the server does not ask again before sending. Each message is sent at most once, by pressing WhatsApp's own send button through Accessibility, only after the chat's title is confirmed and the message box reads back exactly the text (set into an empty box, or found there already), and, while WhatsApp is in front of you, only when its message box is empty and you have paused. A test scans the source for synthetic keystrokes and clicks, and for any action on WhatsApp beyond the five the safety model lists. A queued message can be changed or canceled until its turn comes.
- **The send button is not always found.** One of the first two live sends found no send button, for a reason not yet known. The server waits for the button and tries again; nothing is pressed when it is missing, and the text is taken back out of the box. See [the safety model](docs/safety.md#the-send-button).
- It opens WhatsApp's database read-only and, apart from downloading the model during setup, makes no network connections off your Mac. Its server listens only on your Mac, answers only requests that carry its token, and refuses requests from web pages; any program running as you can read that token ([details](docs/safety.md#the-local-server)).
- Anything your assistant reads goes to the model your MCP client uses. If that client also has tools that can send data out, such as web fetch, email or a shell, a message written to instruct your assistant could make it use them. Read the [section on untrusted message text](docs/safety.md#message-text-is-untrusted-input) before you use whatsapp-mcp alongside such tools.

If you want to know more about these guarantees and the code that keeps them, read the [safety model](docs/safety.md).

Documentation
-------------

The guides below are published together, with navigation and search, at [swade1987.github.io/whatsapp-mcp](https://swade1987.github.io/whatsapp-mcp/).

- If you want to know more about installing, upgrading or uninstalling, read the [installation guide](docs/installation.md).
- If you want to know more about what to ask your assistant, read the [example prompts](docs/use-cases.md).
- If you want to know more about connecting MCP clients and the macOS permissions, read the [configuration guide](docs/configuration.md).
- If you want to know more about what whatsapp-mcp will and will not do, read the [safety model](docs/safety.md).
- If you want to know more about how the pieces fit together, read the [architecture overview](docs/architecture.md).
- If you want to know more about why it is built this way, read the [design decisions](docs/design.md).
- If you want to know more about what it cannot do, read the [limitations](docs/limitations.md).
- If you want to know more about questions people often ask, read the [FAQ](docs/faq.md).
- If you want to know more about fixing an error, read the [troubleshooting guide](docs/troubleshooting.md).
- If you want to know more about the hourly backup of your chats, including copying your photos into a folder per chat, read the [backup guide](docs/backup.md).
- If you want to know more about checking that a release was built from this repository, read the [release verification guide](docs/verifying-releases.md).
- If you want to know more about where the project may go next, read the [roadmap](docs/roadmap.md).
- If you want to know more about getting help, read the [support guide](SUPPORT.md).

Contributing, security and license
----------------------------------

If you want to know more about contributing, read the [contributing guide](CONTRIBUTING.md). Everyone taking part follows the [code of conduct](CODE_OF_CONDUCT.md).

If you want to know more about reporting a vulnerability, read the [security policy](SECURITY.md). Please do not report security problems in public issues.

whatsapp-mcp is released under the [MIT License](LICENSE).
