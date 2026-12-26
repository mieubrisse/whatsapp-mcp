# Changelog

## Unreleased


### ⚠ BREAKING CHANGES

* **draft:** whatsapp-mcp now sends messages. `draft_message`, `update_draft` and `cancel_draft` are removed, and so are placed drafts: the server no longer leaves text in WhatsApp's message box for you to send. In their place, `send_message` queues a message and the server sends it by itself by pressing WhatsApp's send button (the element `ChatBar_SendButton`, pressed through Accessibility; not yet verified on real WhatsApp). `message_status`, `list_messages`, `update_message` and `cancel_message` follow a message up and change or cancel it while it is queued. Messages wait while you are using WhatsApp or while the chat has text in its message box, are sent at least 5 seconds apart and no more than 30 in an hour, and are confirmed from WhatsApp's database; one that cannot be confirmed is marked `unconfirmed` and never sent again. The server has no approval step of its own yet, so keep your MCP client's approval prompt on for `send_message`. The queue is kept in `outbox.sqlite`; an older `drafts.sqlite` is never read and is safe to delete. See [docs/safety.md](docs/safety.md).

## [1.2.1](https://github.com/swade1987/whatsapp-mcp/compare/v1.2.0...v1.2.1) (2026-12-22)


### Bug Fixes

* **backup:** close the photo-copy edge cases ([#168](https://github.com/swade1987/whatsapp-mcp/issues/168)) ([927f208](https://github.com/swade1987/whatsapp-mcp/commit/927f2086f99965095cf10dc7d24265898e78b46c))
* **setup:** keep Claude Code entry environment values off the command line with --stdio ([#170](https://github.com/swade1987/whatsapp-mcp/issues/170)) ([d2fd882](https://github.com/swade1987/whatsapp-mcp/commit/d2fd882da73f81e72cee8615507dbe0e14bccd3a))
* **setup:** notice when Claude Code still runs a whatsapp-mcp that has moved ([#167](https://github.com/swade1987/whatsapp-mcp/issues/167)) ([3c5ebda](https://github.com/swade1987/whatsapp-mcp/commit/3c5ebda76eb934c3236ab370e681e7df7648f615))
* **store:** list chats newest first, not pinned first ([#165](https://github.com/swade1987/whatsapp-mcp/issues/165)) ([0e35404](https://github.com/swade1987/whatsapp-mcp/commit/0e35404ccaa5493bb62a8f027d5cfd2eccc6079a))

## [1.2.0](https://github.com/swade1987/whatsapp-mcp/compare/v1.1.0...v1.2.0) (2026-12-21)


### Features

* **draft:** queue drafts from parallel agents instead of refusing them ([#156](https://github.com/swade1987/whatsapp-mcp/issues/156)) ([9af28cb](https://github.com/swade1987/whatsapp-mcp/commit/9af28cb9e9feacf200b9f6e2bc16c09a24ab3639))
* **setup:** run whatsapp-mcp as a local HTTP server that holds the permissions ([#160](https://github.com/swade1987/whatsapp-mcp/issues/160)) ([8b61656](https://github.com/swade1987/whatsapp-mcp/commit/8b616563c0ed1ff2dd3411ec049811bf2af34d2a))


### Bug Fixes

* **draft:** reach chats far down the chat list, and keep grants across rebuilds ([#155](https://github.com/swade1987/whatsapp-mcp/issues/155)) ([686ec55](https://github.com/swade1987/whatsapp-mcp/commit/686ec55b2232ebaaed274a3518bcb19e48dde9cf))

## [1.1.0](https://github.com/swade1987/whatsapp-mcp/compare/v1.0.1...v1.1.0) (2026-12-19)


### Features

* **backup:** optionally copy photos into a folder per chat ([#148](https://github.com/swade1987/whatsapp-mcp/issues/148)) ([1db41f6](https://github.com/swade1987/whatsapp-mcp/commit/1db41f60ae6984b2c64bc69383dd66b165904469))

## [1.0.1](https://github.com/swade1987/whatsapp-mcp/compare/v1.0.0...v1.0.1) (2026-12-12)


### Bug Fixes

* **backup:** record the group member as sender_jid for group messages ([#138](https://github.com/swade1987/whatsapp-mcp/issues/138)) ([f3e8c1f](https://github.com/swade1987/whatsapp-mcp/commit/f3e8c1f087064daf518a40e0358e149a693a32ad))
* **store:** look up group senders' push names by member JID ([#135](https://github.com/swade1987/whatsapp-mcp/issues/135)) ([a8f74a8](https://github.com/swade1987/whatsapp-mcp/commit/a8f74a8d46fe86d8f46879095c30f66e08e52705))
* **store:** name group senders from the address book when they are saved contacts ([#139](https://github.com/swade1987/whatsapp-mcp/issues/139)) ([b18b05a](https://github.com/swade1987/whatsapp-mcp/commit/b18b05a6b3d91ff18ee0bc16ed256e046542cf75))
* **transcribe:** stop a repeated phrase looping to the end of a transcript ([#141](https://github.com/swade1987/whatsapp-mcp/issues/141)) ([45a0903](https://github.com/swade1987/whatsapp-mcp/commit/45a090383aaaf569efefda4d0ebc9cf0361737bc))

## 1.0.0 (2026-12-10)


### Features

* **backup:** let setup turn transcription off for the hourly backup ([#109](https://github.com/swade1987/whatsapp-mcp/issues/109)) ([2e75e23](https://github.com/swade1987/whatsapp-mcp/commit/2e75e23e66b4eda991a8f7006120bbc09da866d0))
* **backup:** write a consistent snapshot after each run for off-site backup tools ([#111](https://github.com/swade1987/whatsapp-mcp/issues/111)) ([ab003f9](https://github.com/swade1987/whatsapp-mcp/commit/ab003f9248e7f3b567035ae9ad46f10ae2ebd5a4))
* **draft:** scroll the chat list to reach chats whose row is off screen ([#110](https://github.com/swade1987/whatsapp-mcp/issues/110)) ([25bd894](https://github.com/swade1987/whatsapp-mcp/commit/25bd89407e2aab806761aaa29637bec64e2703f1))
* **setup:** add the setup command ([#86](https://github.com/swade1987/whatsapp-mcp/issues/86)) ([e645b08](https://github.com/swade1987/whatsapp-mcp/commit/e645b087575e518daa2010cc330b9d0023c5ed4b))
* **setup:** download the transcription model ([#48](https://github.com/swade1987/whatsapp-mcp/issues/48)) ([64cc428](https://github.com/swade1987/whatsapp-mcp/commit/64cc4281c490e0bb2b358666b9e2093e2864e7fd))
* **setup:** install the hourly backup job ([#83](https://github.com/swade1987/whatsapp-mcp/issues/83)) ([7e0880a](https://github.com/swade1987/whatsapp-mcp/commit/7e0880af8e269103568be9ed1ee209dda8d6380d))
* **setup:** register with Claude Code, Claude Desktop and Cursor ([#82](https://github.com/swade1987/whatsapp-mcp/issues/82)) ([dc2c031](https://github.com/swade1987/whatsapp-mcp/commit/dc2c031a3e9f5332de0339e21d000f1c70f93076))


### Bug Fixes

* **deps:** Bump the gomod-minor-and-patch group across 1 directory with 3 updates ([#4](https://github.com/swade1987/whatsapp-mcp/issues/4)) ([3b254ca](https://github.com/swade1987/whatsapp-mcp/commit/3b254cab869e987c5a60a61ad984c8a8e312237a))
* **draft:** find archived chats and go back to the chat list after drafting ([#114](https://github.com/swade1987/whatsapp-mcp/issues/114)) ([3f60d5e](https://github.com/swade1987/whatsapp-mcp/commit/3f60d5ec56550f00d1cd9fa4d200272af321e2b1))
* guard each command's signal rule and close interrupted backup runs ([#101](https://github.com/swade1987/whatsapp-mcp/issues/101)) ([dd9fab9](https://github.com/swade1987/whatsapp-mcp/commit/dd9fab972d658c328a52ab984404e0ceece329e2))
* **launcher:** pass stop signals to the backup and wait for it ([#107](https://github.com/swade1987/whatsapp-mcp/issues/107)) ([f12ab0d](https://github.com/swade1987/whatsapp-mcp/commit/f12ab0daa68879798a2d480bac63102ea2ea12e2))
* **serve:** refer to the user without a gendered pronoun ([#98](https://github.com/swade1987/whatsapp-mcp/issues/98)) ([4e7a4ae](https://github.com/swade1987/whatsapp-mcp/commit/4e7a4ae4d2a741cb6a054fd7575f8c3cb4f186fc))
* **setup:** finish the command in progress on a second Ctrl-C ([#92](https://github.com/swade1987/whatsapp-mcp/issues/92)) ([881ffb6](https://github.com/swade1987/whatsapp-mcp/commit/881ffb67b29b6d7daca28bd1520f5f49b1d8266b))
* **setup:** remove the --state-dir flag ([#93](https://github.com/swade1987/whatsapp-mcp/issues/93)) ([ef9586b](https://github.com/swade1987/whatsapp-mcp/commit/ef9586bf5125a2553bf9d4033875f8509329e382))
* **setup:** tidy up registration and backup-job edge cases ([#85](https://github.com/swade1987/whatsapp-mcp/issues/85)) ([d2db660](https://github.com/swade1987/whatsapp-mcp/commit/d2db66083c858b3f32876835d25161f7de10c44d))
* stop serve cleanly on a signal and tighten shutdown and release checks ([#97](https://github.com/swade1987/whatsapp-mcp/issues/97)) ([e0c9437](https://github.com/swade1987/whatsapp-mcp/commit/e0c94375a600ef4dca16031c96134b1a3cdd4649))
* stop tool calls on shutdown and run one backup at a time ([#104](https://github.com/swade1987/whatsapp-mcp/issues/104)) ([a28b59e](https://github.com/swade1987/whatsapp-mcp/commit/a28b59ecdb576f05425486c7f1a68cc6254c91ac))
