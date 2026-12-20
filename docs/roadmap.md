Roadmap
=======

Where whatsapp-mcp may go next. Nothing here has a date, and nothing here is a promise: items move when someone has the time and a safe way to build them. [The safety model](safety.md) applies to everything below.

Other platforms
---------------

whatsapp-mcp runs on macOS only today.

Windows: planned, being evaluated. Linux: not currently possible without an unofficial WhatsApp client.

The macOS version depends on two things the WhatsApp app for Mac provides: a full copy of your chats in a local database, and a user interface that the operating system's accessibility API can read and fill in without synthetic keystrokes. A Windows version needs the same two things from the WhatsApp app for Windows, and working out whether they exist and are reliable is the evaluation. Linux has no official WhatsApp desktop app, and an unofficial client would mean a second connection to WhatsApp's servers, which this project avoids (see [the design decisions page](design.md)).

Apple notarization
------------------

Release binaries are signed with Sigstore cosign so you can check where they came from (see [the release verification guide](verifying-releases.md)), but they are not notarized by Apple.

Notarization needs a paid Apple Developer Program membership, a Developer ID certificate, and the signing and notarization steps added to the release pipeline. That is not in place yet. It matters less than it might seem: the Homebrew formula builds whatsapp-mcp from source on your Mac, and a binary built locally is not quarantined by Gatekeeper, so it runs without warnings. Notarization would mainly help people who download a release archive with a web browser, which Gatekeeper blocks today because the binary is not notarized. See the [FAQ](faq.md#why-isnt-the-binary-notarized).

Open enhancement requests
-------------------------

Smaller improvements are tracked as GitHub issues with the [`enhancement` label](https://github.com/swade1987/whatsapp-mcp/issues?q=is%3Aissue+is%3Aopen+label%3Aenhancement), and that label is the current list. To suggest something new, open a feature request and describe the problem it solves before the solution. Help is welcome on any issue labelled [`help wanted`](https://github.com/swade1987/whatsapp-mcp/issues?q=is%3Aissue+is%3Aopen+label%3A%22help+wanted%22); see [the contributing guide](https://github.com/swade1987/whatsapp-mcp/blob/main/CONTRIBUTING.md).
