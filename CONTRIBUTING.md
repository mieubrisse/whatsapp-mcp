Contributing to whatsapp-mcp
============================

This guide covers how to set up a development machine, run the tests safely, and get a change merged. By taking part you agree to follow the [code of conduct](CODE_OF_CONDUCT.md).

Start with an issue
-------------------

Open an issue before you write code, unless the change is a typo or a broken link. Agreeing on the problem first saves you from building something that cannot be merged, for example a feature that sends messages without passing the send queue's checks, or one that needs a platform other than macOS.

Before you open one, check [docs/limitations.md](docs/limitations.md), [docs/faq.md](docs/faq.md) and [docs/roadmap.md](docs/roadmap.md), and search the existing issues.

Do not report a security problem in a public issue. Follow [SECURITY.md](SECURITY.md) instead.

Development setup
-----------------

whatsapp-mcp builds and runs only on macOS. The sending code calls the macOS Accessibility API through cgo (`pkg/draft/ax`), so you need:

- macOS with the WhatsApp desktop app installed, if you want to run it or the live tests
- Go, at the version in `go.mod`
- the Xcode Command Line Tools (`xcode-select --install`), which provide the C compiler cgo uses
- [Homebrew](https://brew.sh)

Then, from the repository root:

```sh
brew install golangci-lint
go install golang.org/x/tools/cmd/goimports@latest
make initialise
```

`go install` puts `goimports` in `$(go env GOPATH)/bin`, which must be on your `PATH` for the hooks to find it.

`make initialise` installs [pre-commit](https://pre-commit.com) through Homebrew if it is missing, installs the git hooks, and runs every hook once against the whole tree. The hooks (`.pre-commit-config.yaml`) run `go fmt`, `goimports`, `go mod tidy`, `go build`, the unit tests and golangci-lint before each commit, and check the commit message format. CI runs golangci-lint at the version pinned in `.github/workflows/golangci-lint.yml`; use the same major version locally.

To build and install your working copy with its version stamped in:

```sh
make install
```

This installs `whatsapp-mcp` into your Go bin directory. [docs/installation.md](docs/installation.md) covers connecting it to an MCP client and granting the macOS permissions it needs.

Voice-note transcription is optional. It needs `ffmpeg` and `whisper-cli` on your `PATH` (`brew install ffmpeg whisper-cpp`) and the Whisper model, which `whatsapp-mcp setup` downloads (about 1.6 GB) into `~/Library/Application Support/whatsapp-mcp/models/`, checking its size and SHA-256. `make model` runs the same download on its own.

Tests
-----

```sh
go test ./...
```

The unit tests use fixture data and temporary directories. They do not read your WhatsApp data or touch the WhatsApp app, and they are what CI runs (on a macOS runner, alongside `go vet`).

### Live tests

A few tests run against the real WhatsApp app and its data on your machine. They skip unless you set `WAMCP_LIVE=1`, so a plain `go test ./...` never runs them. The app you run them from (usually your terminal) needs Full Disk Access to read WhatsApp's data, and Accessibility (System & App Protection Override on macOS 27.3 and later) for the tests in `pkg/draft` and `pkg/draft/ax`, which talk to the WhatsApp app. Grant both in System Settings > Privacy & Security; [docs/configuration.md](docs/configuration.md) explains each permission.

| Test | Package | What it does |
|---|---|---|
| `TestLiveCounts` | `pkg/store` | Opens WhatsApp's databases read-only and checks every chat can be looked up. |
| `TestLiveTranscribe` | `pkg/transcribe` | Transcribes the newest voice note it finds. Needs `ffmpeg`, `whisper-cli` and the model. |
| `TestLiveReadsTitleAndComposer` | `pkg/draft/ax` | Reads the open chat's title and message box through Accessibility. Changes nothing, and skips while WhatsApp is the frontmost app. |
| `TestLiveListChats` | `pkg/commands/serve` | Starts a built binary as an MCP server and calls `list_chats`. Also needs `WAMCP_BIN` set to the path of the binary. Never sends. |
| `TestLiveSendOwnChat` | `pkg/draft` | Sends one real test message to one chat through the real app, and confirms it in WhatsApp's database. The only live test that changes anything. It is also the probe for the send button, which has not yet been verified on real WhatsApp. |

`TestLiveSendOwnChat` sends only to the one chat you name, and it needs `WAMCP_LIVE_SEND=1` and both of these set as well as `WAMCP_LIVE=1`:

- `WAMCP_LIVE_CHAT_ID`: the chat's ID, as `list_chats` reports it
- `WAMCP_LIVE_CHAT_NAME`: that chat's exact name

Pick a chat you own and do not mind a test message landing in: the test really sends. Your own "message yourself" chat is the right choice. The test refuses to run unless the chat with that ID has that name, and it skips rather than risk disturbing you: when WhatsApp is frontmost or has no window, or when the chat already has a saved draft. The send itself also waits for every check in [the safety model](docs/safety.md#how-a-message-is-sent), so text in the chat's message box makes it fail rather than send over it.

Run one live test at a time, with WhatsApp open but in the background:

```sh
WAMCP_LIVE=1 go test ./pkg/store -run TestLive -v
WAMCP_LIVE=1 WAMCP_LIVE_SEND=1 WAMCP_LIVE_CHAT_ID=<id> WAMCP_LIVE_CHAT_NAME='<name>' go test ./pkg/draft -run TestLiveSendOwnChat -v
```

With `-v`, live tests print real chat names and message text. Do not paste their output into an issue, a pull request or a log you share.

Documentation site
------------------

The pages in `docs/` are also published as a website at https://swade1987.github.io/whatsapp-mcp/, built with [Zensical](https://zensical.org). There is one copy of every page: edit the Markdown in `docs/`, and the site's home page comes from `README.md`. Link between pages with relative paths such as `safety.md#approval`, so a link works both on GitHub and on the site. Link to a file outside `docs/` with its full GitHub URL, because the site holds only the pages in `docs/`.

To preview the site, install Zensical once and serve it:

```sh
python3 -m venv .venv
.venv/bin/pip install --require-hashes --no-deps -r .github/requirements/docs.txt
PATH="$PWD/.venv/bin:$PATH" make docs-serve
```

The `docs` check builds the site on every pull request and fails on a link to a page or heading that does not exist. A push to `main` publishes the site.

A pull request that changes only documentation skips the Go checks (`test`, `golangci-lint`, `release-snapshot` and `codeql`), which show as skipped and still let it merge. [`docs-only.sh`](.github/scripts/docs-only.sh) decides which files count as documentation. Markdown beside Go files (other than at the repository root), and a page the Go code names by its path, such as `docs/installation.md`, which a test reads, do not count.

Commits
-------

Commit messages follow [Conventional Commits](https://www.conventionalcommits.org): `type(scope): subject`, for example `fix(draft): refuse when the message box already has text`. The commit-msg hook checks this locally, and the `commit-lint` check (`@commitlint/config-conventional`) checks every commit in a pull request.

Every commit must carry a `Signed-off-by` line, which certifies that you wrote the change or have the right to submit it under the project's license, as set out in the [Developer Certificate of Origin](https://developercertificate.org). Add it with `-s`:

```sh
git commit -s -m "fix(draft): refuse when the message box already has text"
```

The required `DCO` check fails any pull request with an unsigned commit. To fix commits you already made on your branch:

```sh
git rebase --signoff origin/main
git push --force-with-lease
```

Pull requests
-------------

- Keep each pull request small and about one thing, and link the issue it resolves with `Closes #<number>` in the description.
- Give the pull request a Conventional Commit title. Pull requests are squash-merged, so the title becomes the commit on `main`, and the `pr-lint` check enforces the format.
- Add or update tests for any change in behaviour, and update the docs in `docs/` when what a user sees changes.
- Never put personal data in tests, fixtures, logs or screenshots: no real message text, contact names or phone numbers. Use made-up values.
- Fill in the pull request template, including how you verified the change.

CI runs the tests and `go vet` on macOS, golangci-lint, the DCO check, and the commit and title checks. A maintainer reviews every pull request before it is merged.

Releases
--------

Contributors do not cut releases. [release-please](https://github.com/googleapis/release-please) reads the Conventional Commit messages on `main` and keeps a release pull request open with the next version and its changelog. A maintainer merges that pull request to publish a release. This is why the commit type matters: `fix` produces a patch release, `feat` a minor release, and a `!` after the type (or a `BREAKING CHANGE:` footer) a major release.

release-please runs as a GitHub App installed on this repository, not with the workflow's built-in token, because GitHub runs no checks on a pull request that the built-in token opens. The App needs these repository permissions and nothing else: Contents read and write, Pull requests read and write, Issues read and write, and Metadata read. Its client ID and private key are the repository secrets `RELEASE_APP_CLIENT_ID` and `RELEASE_APP_PRIVATE_KEY`, and `signoff` in `release-please-config.json` must name the App's bot account. The release workflow stops with an error that says what to fix if a secret or the sign-off is wrong.

### When a published release fails verification

After uploading a release, the `goreleaser` job in [`.github/workflows/release.yml`](.github/workflows/release.yml) downloads it again and checks every file. If that check or any earlier step fails, or the run is cancelled, the job turns the release back into a draft so nobody downloads a broken one. The `::error::` line in the job log says what was wrong. To recover:

1. Publish the release again with `gh release edit <tag> --draft=false`. Do this before re-running: GoReleaser finds the release through GitHub's get-release-by-tag API, which returns only published releases, so a re-run against the draft would create a second release for the same tag. If you do not want the bad assets public while the job runs, delete them first with `gh release delete-asset <tag> <file>`.
2. Re-run the failed `goreleaser` job. `replace_existing_artifacts` in [`.goreleaser.yml`](.goreleaser.yml) replaces any assets still there, and the job checks the release again.
3. If it fails again with the same error, re-running will not fix it. Leave the release as a draft, fix the cause on `main`, and ship the fix as the next release.

This relies on immutable releases being off, as they are for this repository. With them on, a published release's assets cannot be replaced and GoReleaser refuses to update an immutable release, so step 2 would fail and only a fix release would work.
