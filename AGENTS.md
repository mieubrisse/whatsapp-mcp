AGENTS.md
=========

Guidance for AI coding agents working in this repository. Read it, and [CONTRIBUTING.md](CONTRIBUTING.md), before you change anything. CONTRIBUTING.md is the source for the workflow; this file adds what an agent most often gets wrong here.

What this project is
--------------------

whatsapp-mcp is a macOS-only Go binary that gives an MCP client read-only access to the WhatsApp desktop app's local databases, transcribes voice notes on the Mac, and sends messages the client queues, by pressing WhatsApp's own send button through Accessibility while WhatsApp is in the background, or in front once the user has paused and the open chat's message box is empty. [docs/architecture.md](docs/architecture.md) maps each package to what it does, and [docs/design.md](docs/design.md) says why it is built this way.

The repository is public, and the people who use it point it at their private messages. Two rules follow from that, and they outrank everything else on this page.

- **Send only through the queue, and never add another way to act on WhatsApp.** The send queue in `pkg/draft` is the only write to WhatsApp. Every check there exists to keep a message from going twice, to the wrong chat, over the user's text, or while they are typing or clicking. Do not weaken one to make a test or a feature easier. Never synthesize keystrokes or clicks, never add a fallback to the send button (no Return key, no other element), and never retry a message once the press action may have run. [docs/safety.md](docs/safety.md) is the contract. The server does not ask the user to approve a message: approval lives in the conversation with the assistant (see [docs/safety.md](docs/safety.md#approval)), and a gate in the server is tracked as KEV-1554.
- **Never log message text, contact details or chat names.** A log line may carry message ids, chat ids, states, counts, durations, and the state of WhatsApp's process and window. Of an Accessibility element it may carry the role and the identifier, the identifier only through `nearLabel` (`pkg/draft/ax/near.go`), and never a label, title or value, because those hold names and text. [docs/safety.md](docs/safety.md#the-send-button) says what is logged today.
- **Never put anyone's real data in the repository or on GitHub.** That covers message text, contact and chat names, phone numbers, WhatsApp JIDs and LIDs, and the encoded values WhatsApp stores in its columns. It applies to code, fixtures, test names, commit messages, issues, pull request descriptions and comments. Invent values instead (the fixtures use `4477009000xx` numbers and short `@lid` IDs). When you have looked at a real database to diagnose a problem, describe what you found in counts and shapes, never in values. A GitHub issue or pull request keeps every earlier version of its description, so a value pasted and then edited out is still public until a maintainer deletes that revision.

After those rules, judge every change by what it does to the person using it: their security first, then how easy it is to understand and use. A change that saves code but leaves a user with a wider macOS permission than they need, an error they cannot act on, or a step they cannot check has made the wrong trade. When the two pull against each other, keep the security and spend the effort on making it easy.

Before you open a pull request
------------------------------

- Start from an issue, as CONTRIBUTING.md asks. If you work for a maintainer, put the issue in the open milestone for the next release.
- Run `go test ./...`, `go vet ./...` and `golangci-lint run ./...`. The pre-commit hooks run most of these; see CONTRIBUTING.md for setting them up.
- Commit with `git commit -s`. The sign-off certifies the Developer Certificate of Origin, which only the human you are working for can do, so it must carry their name from their git config, never an agent's.
- Use a Conventional Commit for every commit and for the pull request title. The type decides the release: `fix` makes a patch release, `feat` a minor one. Choose by what a user sees, not by how much code changed: making the code do what the documentation already promised is a `fix`.
- Rebase onto `main` and push with `--force-with-lease`; do not merge `main` into your branch. Pull requests are squash-merged.
- Fill in the pull request template. Under "How verified", give the commands you ran and what they showed.

Update the documentation in the same pull request
-------------------------------------------------

Most of what a user knows about this project comes from `docs/`, so a change that alters what a user sees is not finished until the page that describes it says the new thing. Before you open the pull request, search `docs/` and `README.md` for the names your change touches (the tool, the column, the flag, the error message) and read every hit. Pages paraphrase, so when you add, remove or change something a user does, also search for the plain words a page would use to tell them (for a removed restart step, `restart`), not only for the command. Do not trust your memory of which pages mention it.

A search only finds pages that already mention your change, so it misses the pages where a reader would expect to hear about it for the first time. Three kinds of people read these docs, and a change a user can see must reach each of them:

- **Someone seeing the repository for the first time** reads `README.md` and decides in a minute what this is. A new capability, or a change to what the project will or will not do, belongs there in a sentence.
- **Someone deciding whether to use it** reads the README, [docs/use-cases.md](docs/use-cases.md), [docs/faq.md](docs/faq.md) and [docs/limitations.md](docs/limitations.md), asking what it does for them and whether it is safe. Check whether a question they would ask now has a different answer.
- **Someone installing it, or who just has,** reads [docs/installation.md](docs/installation.md), [docs/configuration.md](docs/configuration.md) and [docs/troubleshooting.md](docs/troubleshooting.md), asking how to turn it on, whether it worked, and what to do when it did not. A new option needs a way to turn it on, a way to check it worked, and a troubleshooting entry for each new warning or error a user can see.

Read those pages as each reader before you open the pull request. Keep the detail in one page and point to it from the others, rather than repeating it.

Users decide whether to trust this project with their messages from these pages, so a wrong page does more harm than a missing one. Every sentence about behaviour must match what the code does today: check it in the code, not from memory or from an earlier page. Anything not yet measured on real WhatsApp says so, rather than being stated as fact. Write for someone who has never seen the code and needs to act on the page, and cut whatever does not help them do that.

The table below lists where each area is described in detail:

| If you change | Check |
|---|---|
| An MCP tool's name, inputs, output or description, or the server instructions (`pkg/commands/serve/tools.go`) | [docs/architecture.md](docs/architecture.md), [docs/use-cases.md](docs/use-cases.md), [docs/limitations.md](docs/limitations.md#reading), README.md |
| How senders, chats or contacts are named or looked up (`pkg/store`) | [docs/limitations.md](docs/limitations.md#reading), [docs/backup.md](docs/backup.md#tables) (the `sender_jid` and `sender_name` columns) |
| The backup database's tables or columns (`pkg/backup`, `pkg/store/export.go`) | [docs/backup.md](docs/backup.md#tables) and its example queries |
| Sending: the queue, its checks, waits and states (`pkg/draft`) | [docs/safety.md](docs/safety.md#how-a-message-is-sent), [docs/architecture.md](docs/architecture.md), [docs/troubleshooting.md](docs/troubleshooting.md#sending), [docs/limitations.md](docs/limitations.md#sending) |
| Transcription (`pkg/transcribe`) | [docs/backup.md](docs/backup.md#voice-note-transcription), [docs/limitations.md](docs/limitations.md#voice-notes), [docs/troubleshooting.md](docs/troubleshooting.md#voice-notes) |
| Setup, the launcher or permissions (`pkg/setup`, `pkg/commands/setup`, `cmd/whatsapp-mcp-backup`) | [docs/installation.md](docs/installation.md), [docs/configuration.md](docs/configuration.md), [docs/backup.md](docs/backup.md) |
| A file's location on disk | [docs/configuration.md](docs/configuration.md#where-state-lives), [docs/architecture.md](docs/architecture.md#where-state-lives-on-disk) |
| How to build, test or release | CONTRIBUTING.md, this file |

If a change leaves earlier data wrong (a cached transcript, a row in an existing backup), say in the docs whether it heals on its own and, if not, what the user does about it.

The docs are also a website. Link between pages with relative paths such as `safety.md#approval`, and to anything outside `docs/` with a full GitHub URL. The `docs` check fails on a link to a page or heading that does not exist.

Tests
-----

- Unit tests run against a fixture copy of WhatsApp's databases built by `pkg/store/storetest`. Never point a unit test at a real database.
- When you add a fixture message, add a named constant for it and update `storetest.MessageCount`. Assert counts against that constant, not a literal, so the next fixture change does not break unrelated tests.
- Add each fixture row to show one case, and say in its comment which case it is.
- Live tests (`WAMCP_LIVE=1`) read the real app and print real chat names and message text with `-v`. Run one only when the human asks, and never copy its output anywhere. `TestLiveSendOwnChat` (`WAMCP_LIVE_SEND=1`) really sends a message, to the chat named by `WAMCP_LIVE_CHAT_ID` and `WAMCP_LIVE_CHAT_NAME`; it is the probe for the send button, and only the human may run it.
- `pkg/commands/setup/docs_test.go` reads `docs/installation.md`, so editing that page can fail a Go test.

WhatsApp's database is not what its column names suggest
--------------------------------------------------------

WhatsApp does not document its schema. These were learned the hard way, from real databases:

- In a group, `ZWAMESSAGE.ZFROMJID` is the group's JID, not the sender's. `ZWAMESSAGE.ZGROUPMEMBER` points at the sender's `ZWAGROUPMEMBER` row, and that row's `ZMEMBERJID` is the sender's JID.
- `ZWAMESSAGE.ZPUSHNAME` holds encoded data, not a name. A sender's push name is in `ZWAPROFILEPUSHNAME`, keyed by their JID.
- `ZWAGROUPMEMBER.ZCONTACTNAME` is usually empty. A saved contact's name is in the address book (`ZWAADDRESSBOOKCONTACT` in `ContactsV2.sqlite`), matched on `ZLID` or `ZWHATSAPPID`.
- Several text columns, `ZLASTMESSAGETEXT` among them, can hold base64-encoded protobuf instead of text.

When you change a query, check what it returns against a real database on the human's machine, opened read-only, and report the result in counts. A fixture only proves the case someone thought to build.

Gotchas
-------

- Transcripts are cached in `transcripts.sqlite`, keyed by the voice note, not by the settings that made them. A change to how notes are transcribed affects only notes not yet transcribed.
- The backup updates `sender_jid` and `sender_name` on rows it already holds when they change, so a fix to sender naming heals existing backups on the next run. Check `pkg/backup/run.go` before you rely on that for any other column.
- A pull request that changes only documentation skips the Go checks. `.github/scripts/docs-only.sh` decides what counts, and Markdown beside Go files does not.
- Everything in `pkg/draft/ax` is cgo. It builds only on macOS with the Xcode Command Line Tools.
