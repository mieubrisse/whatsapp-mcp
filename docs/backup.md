WhatsApp backup
===============

`whatsapp-mcp backup` copies your WhatsApp chats and messages into a private SQLite database on your Mac, so you keep them if WhatsApp loses or deletes them. An hourly launchd job runs it for you. This page explains how to set the job up, how to check it is working, how to stop it, and how to read what it has saved.

The backup is separate from the MCP server. It needs no MCP client and never touches the WhatsApp app, only its database, which it opens read-only. For how a run works step by step, see [the architecture overview](architecture.md#backup-data-flow); for why it is built this way, see [the design decisions page](design.md#the-backup-launcher-and-full-disk-access).

What is backed up
-----------------

- **Every chat and every message** in WhatsApp's own database, including group chats, status updates and broadcast lists, with the full text. Nothing is truncated.
- **Edits and deletions.** When a message's text changes, the earlier text is kept. When WhatsApp no longer has a message or chat, the backup keeps it and records when it went missing. See [Nothing is ever deleted](#nothing-is-ever-deleted).
- **Voice note transcripts**, when transcription is set up. See [Voice note transcription](#voice-note-transcription).
- **Media file locations.** The backup records the path and kind of each photo, video, document or voice note in WhatsApp's folder, but does not copy the file. If WhatsApp later deletes the file, it is gone, unless it is a photo and you have turned on [photo copying](#photos).
- **Photos, if you turn that on.** Each photo WhatsApp has downloaded to your Mac is copied into a folder of your choice, one folder per chat. It is off by default. See [Photos](#photos).

Each run copies only what changed since the last one, in a single database transaction: a run either saves the whole copy or nothing. Starting a run by hand while the hourly job is running is safe: the second run waits up to 30 seconds for the first, and if it is still busy, fails without changing the backed-up chats and messages.

Where it lives
--------------

Everything is in `~/Library/Application Support/whatsapp-mcp/`, a directory only your user can open (mode 0700):

| File | What it is |
|---|---|
| `backup.sqlite` | The backup (mode 0600). While a run is writing, `backup.sqlite-journal` appears beside it; when no run is active the backup is this one file. |
| `backup-snapshot.sqlite` | A complete copy of the backup (mode 0600), replaced after each run that worked, for backup tools that copy files. See [What the backup is for](#what-the-backup-is-for). |
| `backup-photos` | Present only while photo copying is on. It holds the folder photos are copied into. See [Photos](#photos). |
| `backup.log` | The hourly job's output: one JSON summary line per run, plus any warnings, or the error that stopped it. It is never rotated, so it keeps growing. |
| `whatsapp-mcp-backup` | The launcher the job runs. See [The launcher and Full Disk Access](#the-launcher-and-full-disk-access). |
| `transcripts.sqlite` | The voice note transcript cache (mode 0600), shared with the MCP server, so each note is transcribed once. |
| `models/` | The Whisper model used to transcribe voice notes. |

The job itself is defined in `~/Library/LaunchAgents/com.swade1987.whatsapp-mcp.backup.plist`.

If you [serve over HTTP from a LaunchAgent](configuration.md#serving-over-http-from-a-launchagent), that server can run the backup instead: install it with `whatsapp-mcp http install --backup-every 1h`. Its backups use the same files and lock, copy photos if `backup-photos` exists, and transcribe no voice notes unless the server is given `--backup-max-transcriptions`. The server's binary then holds the only Full Disk Access grant, so you can remove the hourly job and its launcher as in [the installation guide](installation.md#uninstall). Its runs log to `serve.log`, not `backup.log`.

Setting up the hourly job
-------------------------

Run `whatsapp-mcp setup`. It installs the job along with its other steps; add `--skip-model` if you do not want voice notes transcribed (the backup works without the model), and `--skip-clients` to leave your MCP clients alone:

```console
whatsapp-mcp setup
```

For the backup, setup does three things (`pkg/setup/backup.go`):

1. Copies the launcher, `whatsapp-mcp-backup`, into the state directory, but only if nothing is there yet. It takes the launcher that came with your install: the one beside `whatsapp-mcp`, which is where `make install` puts it, or else one in `../libexec` relative to the file that `whatsapp-mcp` is a link to. An existing launcher is kept, because its Full Disk Access grant belongs to that exact file, and setup says so.
2. Writes the job's plist to `~/Library/LaunchAgents/` and checks that it is well-formed XML.
3. Loads the job with `launchctl`, unloading any earlier copy first.

From a clone of this repository, `make backup-agent` runs `make install` and then `whatsapp-mcp setup --skip-model --skip-clients`.

Because of `--skip-clients`, each `whatsapp-mcp setup` command on this page restarts the local server only if it is already installed, and does not install it.

The job runs once as soon as it is loaded and then every hour (`StartInterval` 3600 in the plist). Because it is a LaunchAgent, it runs only while you are logged in.

That first run fails until you grant the launcher Full Disk Access, which is the next step.

Granting Full Disk Access to the launcher
-----------------------------------------

macOS protects WhatsApp's database, so the job can read it only with Full Disk Access. The grant goes to the launcher file, not to `whatsapp-mcp`, your terminal or your MCP client:

1. Open System Settings > Privacy & Security > Full Disk Access.
2. Click **+** and authenticate if asked.
3. The launcher is in a hidden folder, so press **Command-Shift-G** in the file dialog, paste the path below, and choose **Open**:

   ```text
   ~/Library/Application Support/whatsapp-mcp/whatsapp-mcp-backup
   ```

4. Make sure the switch next to `whatsapp-mcp-backup` is on.
5. Run the job now to check it (see [Running a backup now](#running-a-backup-now)).

Until you do this, every run fails, and the error in `backup.log` and in `backup_runs` names the launcher and this settings pane.

The launcher and Full Disk Access
---------------------------------

A launchd job does not inherit the Full Disk Access grant that your terminal or MCP client app holds, and macOS ties a grant to the exact program file. Reinstalling `whatsapp-mcp` replaces that file, which would void a grant given to it every time. So the job runs a small, separate program, `whatsapp-mcp-backup` (`cmd/whatsapp-mcp-backup`), which is built once and never rebuilt by an install. It starts `whatsapp-mcp backup` as a child process, rather than replacing itself with it, so the child runs under the launcher's grant. Reinstalling or upgrading `whatsapp-mcp` leaves the grant in place.

The local server uses a second copy of the same program, `whatsapp-mcp-server`. The launcher picks what to run from its own file name: as `whatsapp-mcp-server` it runs `whatsapp-mcp serve --http 127.0.0.1:47613`, and under any other name `whatsapp-mcp backup`. The two copies are separate files with separate grants, so the backup launcher needs only Full Disk Access. Everything below applies to the server launcher too, except that it also holds the permission to send; see [the configuration guide](configuration.md#macos-permissions).

The launcher takes no arguments and reads no environment of its own. The path of the `whatsapp-mcp` it starts is fixed when the launcher is built: with `make install`, that is `whatsapp-mcp` in your Go bin directory. The trade-off is that whatever program sits at that path runs with Full Disk Access on the next hourly run. [The design decisions page](design.md#the-backup-launcher-and-full-disk-access) covers why that adds no new attacker.

If the launcher is rebuilt, moved or replaced, its grant is void and you need to grant it again. To rebuild it on purpose, for example after moving `whatsapp-mcp` somewhere else:

```console
cd ~/Library/Application\ Support/whatsapp-mcp
mv whatsapp-mcp-backup whatsapp-mcp-backup.old
```

Then run `whatsapp-mcp setup --skip-model --skip-clients`, grant Full Disk Access to the new `whatsapp-mcp-backup`, and remove the old file and its entry in the Full Disk Access list. If you moved `whatsapp-mcp`, replace `whatsapp-mcp-server` the same way, and run `whatsapp-mcp setup --skip-model` once, this time without `--skip-clients`, so your MCP clients' entries run the new path ([the troubleshooting guide](troubleshooting.md#claude-code-cannot-connect-after-whatsapp-mcp-moved) covers the case where it cannot).

If `whatsapp-mcp` is missing from the path the launcher was built with, each run exits 1 and writes `whatsapp-mcp-backup: target <path> not found. Put whatsapp-mcp back at that path, or delete this launcher, ...` to `backup.log`. Either put `whatsapp-mcp` back at that path, or replace the launcher as above. This happens, for example, if you installed with `make install` and later moved to Homebrew.

Running a backup now
--------------------

To run the hourly job immediately, through the launcher and its grant:

```console
make backup-now
```

This runs `launchctl kickstart -k gui/$(id -u)/com.swade1987.whatsapp-mcp.backup`, which you can also run directly. The `-k` stops a run that is already in progress before starting a new one. The next run copies whatever a stopped run missed.

You can also run the command yourself from a terminal, as long as the terminal app has Full Disk Access:

```console
whatsapp-mcp backup
```

`whatsapp-mcp backup` takes these flags. The hourly job always runs with the defaults, so to change its transcription see [Voice note transcription](#voice-note-transcription).

| Flag | Default | What it does |
|---|---|---|
| `--max-transcriptions` | `20` | Most voice notes to transcribe in this run. `0` turns transcription off for this run. Without this flag, a file named `no-backup-transcription` in the state directory also turns it off. |
| `--state-dir` | `~/Library/Application Support/whatsapp-mcp` | Where the backup, transcripts and model are. |
| `--backup-file` | `<state-dir>/backup.sqlite` | Write the backup to another file. |
| `--container-dir` | WhatsApp's folder, `~/Library/Group Containers/group.net.whatsapp.WhatsApp.shared` | Where to read WhatsApp's database from. |
| `--log-level` | `info` | `debug`, `info`, `warn` or `error`. |

Checking it is working
----------------------

Ask launchd about the job:

```console
launchctl print gui/$(id -u)/com.swade1987.whatsapp-mcp.backup
```

Look at `runs` (how many times it has started), `last exit code` (0 means the last run worked) and `run interval = 3600 seconds`. If the job is not loaded, the command prints `Could not find service "com.swade1987.whatsapp-mcp.backup"`; run `whatsapp-mcp setup --skip-model --skip-clients` to load it.

Read the end of the log:

```console
tail -n 5 ~/Library/Application\ Support/whatsapp-mcp/backup.log
```

A run that worked writes one line with `"msg":"backup complete"` and its counts: `chats_in_source`, `messages_in_source`, `messages_added`, `messages_updated`, `messages_gone`, `transcripts_added` and `photos_copied`. A run that failed writes a line with `"msg":"application error"` and the reason in `error`. [The troubleshooting guide](troubleshooting.md#backup-job) lists the errors and what to do about each.

The backup also records every run in its own `backup_runs` table, which is the most reliable record because it survives a deleted log:

```console
sqlite3 -readonly "file:$HOME/Library/Application Support/whatsapp-mcp/backup.sqlite?mode=ro" \
  "SELECT run_id, started_at, status, messages_added, error FROM backup_runs ORDER BY run_id DESC LIMIT 5;"
```

The newest row should be less than an hour old and have status `ok`.

Stopping or removing the job
----------------------------

To stop the hourly job, unload it:

```console
launchctl bootout gui/$(id -u)/com.swade1987.whatsapp-mcp.backup
```

It stays stopped until you log in again, because its plist is still in `~/Library/LaunchAgents/`. `whatsapp-mcp setup --skip-model --skip-clients` loads it again straight away.

To remove it for good, unload it as above and then delete its plist and the launcher:

```console
rm ~/Library/LaunchAgents/com.swade1987.whatsapp-mcp.backup.plist
rm ~/Library/Application\ Support/whatsapp-mcp/whatsapp-mcp-backup
```

Then remove `whatsapp-mcp-backup` from System Settings > Privacy & Security > Full Disk Access.

Neither step touches your backup. `backup.sqlite`, `backup-snapshot.sqlite`, the transcripts and `backup.log` stay in `~/Library/Application Support/whatsapp-mcp/` until you delete them yourself. Deleting that directory deletes the backup and every transcript with it, and cannot be undone.

What the backup is for
----------------------

The backup is a record for you to read. Nothing in whatsapp-mcp writes back to WhatsApp, so a message that WhatsApp has lost cannot be put back into the app from here. What you can do is find it: read the backup with any SQLite client, or let an AI assistant with shell access query it, using the tables and queries below.

It also lives on the same Mac as WhatsApp, so it does not protect you against losing the Mac or its disk. To keep a copy elsewhere, point your backup tool at `backup-snapshot.sqlite` rather than `backup.sqlite`.

A tool that copies files one at a time, such as a cloud sync folder, Arq, Backblaze or Carbon Copy Cloner, can catch `backup.sqlite` in the middle of a run. So after each run that worked, the backup writes `backup-snapshot.sqlite` beside it (mode 0600), using SQLite's `VACUUM INTO` to read the whole backup in one transaction. It writes to `.backup-snapshot.sqlite.tmp` first and renames that over the old snapshot only once it is complete, so the snapshot is never half-written. Exclude the `.tmp` file, `backup.sqlite` and `backup.sqlite-journal` from the tool if you can. The snapshot is a full copy, so it takes as much disk space again as the backup, and it is up to an hour behind. A run that fails, or that you stop, leaves the previous snapshot in place; a snapshot that fails to write logs a warning with `"msg":"backup: snapshot failed"`.

To take a copy yourself at any moment, use SQLite's own backup command, which also copies a consistent snapshot even if a run starts meanwhile:

```console
cd ~/Library/Application\ Support/whatsapp-mcp
(umask 077 && sqlite3 -readonly "file:backup.sqlite?mode=ro" ".backup 'backup-copy.sqlite'")
```

A copy holds your full message history, so store it encrypted or somewhere only you can read.

Voice note transcription
------------------------

After each run has saved its copy, it transcribes up to 20 voice notes that have no transcript yet and stores each one in `messages.transcript`. It uses the same local tools as the MCP server: `ffmpeg` and `whisper-cli`, found on the `PATH` set in the job's plist (`/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin`), and the model in `models/ggml-large-v3-turbo.bin`. Transcripts already in the shared cache are reused rather than transcribed again, and the audio never leaves your Mac.

Transcription never fails a run. If a tool or the model is missing, the messages are still backed up, and when voice notes are waiting the run logs a warning with `"msg":"backup: transcription unavailable"` and the reason (for example `whisper model not found at <path>`), and the voice notes wait for a later run.

Because the job runs under the launcher's grant, `ffmpeg` and `whisper-cli` also run with Full Disk Access while they transcribe. If you would rather the hourly job did not transcribe at all, run:

```console
whatsapp-mcp setup --skip-model --skip-clients --skip-backup --no-backup-transcription
```

This creates an empty file named `no-backup-transcription` in the state directory; creating it yourself with `touch` does the same. From the next run on, the backup skips voice notes, starts neither `ffmpeg` nor `whisper-cli`, and logs `"msg":"backup: transcription off"` with the file's path. The messages are still backed up and transcripts you already have stay, but new voice notes wait untranscribed until the file is gone. To turn transcription back on, run setup with `--backup-transcription` in place of `--no-backup-transcription`, or delete the file. Every setup run says which way it is set. The MCP server does not read this file, so `read_chat` still transcribes voice notes with the model. The file only sets the default: a run you start yourself with `--max-transcriptions` uses the number you give.

Photos
------

By default the backup records where each photo is but does not copy it. You can turn on copying, so that every photo WhatsApp has downloaded to your Mac is copied into a folder you can browse in Finder, with one folder for each chat. Photos are the only media copied: videos, documents, stickers and voice notes are not. See [Media files other than photos are not copied](limitations.md#media-files-other-than-photos-are-not-copied).

To turn it on, run:

```console
whatsapp-mcp setup --skip-model --skip-clients --skip-backup --backup-photos
```

Photos then go to `~/Pictures/WhatsApp`, which setup creates if it does not exist. To choose another folder, add `--photos-dir`, which takes an absolute path, one that starts with `~/`, or a relative path, which is resolved from the directory you run setup in:

```console
whatsapp-mcp setup --skip-model --skip-clients --skip-backup --backup-photos --photos-dir ~/Pictures/WhatsApp-chats
```

- **Who creates the folder.** Setup creates the folder when you turn copying on, and creates it again if you run the same command after deleting it. If setup cannot create the folder, for example because it is on a drive that is not connected, it says `Backup photos: failed` and leaves copying as it was. A backup run creates the folder only when the folder it goes in already exists, so a folder in your home folder that you deleted comes back on the next run. It never creates that outer folder, so a folder on a drive that macOS mounts under `/Volumes`, which has no folder there while the drive is not connected, gets nothing until the drive is back. That behaviour with a real drive unplugged has not yet been checked on a Mac.
- **Choose a folder inside the drive.** For a drive, point `--photos-dir` at a folder inside it, such as `/Volumes/Photos/WhatsApp`, not at a mount point you made yourself. A mount point you created is an empty folder on your Mac's own disk while the drive is not mounted, so the backup cannot tell it from the drive and would copy photos onto your Mac's disk.
- **Where the setting lives.** Setup writes the folder's path into a file named `backup-photos` in the state directory. Every backup run reads it, including the hourly job, whose launcher takes no flags. Every setup run says whether photos are being copied and where.
- **Changing the folder.** Running setup with a different `--photos-dir` sends photos copied from then on to the new folder. Photos already copied stay in the old folder and are never copied again, so the new folder starts with new photos only. If you bring the old photos across yourself, do it before the next backup, or make sure you never replace a chat folder that is already in the new folder: the backup will not copy the photos in it again.
- **Choosing a folder.** [The configuration guide](configuration.md#what-setup-configures) lists the folders setup refuses and the rules for `--photos-dir`. Choose a folder used only for this.
- **Turning it off.** Run the command below. It deletes the `backup-photos` file and no photo:

  ```console
  whatsapp-mcp setup --skip-model --skip-clients --skip-backup --no-backup-photos
  ```

### Check photos are being copied

Photos are copied on the next backup run, once the backup launcher has Full Disk Access (see [Granting Full Disk Access to the launcher](#granting-full-disk-access-to-the-launcher)). To start the hourly job now, run:

```console
launchctl kickstart -k gui/$(id -u)/com.swade1987.whatsapp-mcp.backup
```

The first run copies every photo already downloaded, so it can take a while. Then read the end of the job's log:

```console
tail -n 5 ~/Library/Application\ Support/whatsapp-mcp/backup.log
```

The `"msg":"backup complete"` line has `photos_copied`, the number of photos that run newly copied. It is 0 when there was nothing new to copy, and also when copying is off or the folder was unavailable, so look for a warning above it too. If you run `whatsapp-mcp backup` yourself in a terminal instead, which needs a terminal with Full Disk Access, it prints these lines in the terminal and does not write them to `backup.log`.

Then open the folder in Finder:

```console
open ~/Pictures/WhatsApp
```

If you chose another folder, open that one instead. These warnings in the log are about photos; [the troubleshooting guide](troubleshooting.md#backup-job) says what to do about each. If no photos appear and there is no warning, see [Photos are not appearing in the folder](troubleshooting.md#photos-are-not-appearing-in-the-folder).

- `backup: photos setting unreadable, copying no photos this run`: the `backup-photos` file is empty, does not hold an absolute path, or cannot be read. Messages are still backed up.
- `backup: photos folder missing; no photos copied this run`: neither the folder nor the folder it goes in exists, usually because the drive it is on is not connected.
- `backup: photos folder unavailable; no photos copied this run`
- `backup: could not make the photos folder private`
- `backup: list photos to copy`, `backup: create photo folder`, `backup: copy photo`, `backup: record photo copy` and `backup: set photo time`, which are about one photo or one run's list of photos.

### What gets copied

- **Only photos WhatsApp has downloaded to this Mac.** A photo that is not on this Mac, because WhatsApp never downloaded it or has deleted it, has no file to copy. The backup skips it and tries again on every later run, so it is copied once the file is there.
- **Each photo is copied once.** The backup records the copy in `messages.photo_copy_path`. If you delete or move a photo from the folder, the backup does not copy it again, even while WhatsApp still has it. Deleting the whole photos folder does not make the backup start over either. To have it copy photos again, see [Copy photos again](#copy-photos-again).
- **Photos from before you turned it on.** The next run copies every photo already downloaded, from the whole backup, not only new ones, so the first run can take a while. See [Disk space and privacy](#disk-space-and-privacy) for how much space the copies use.
- **After the messages are saved.** Copying runs once a run has saved its messages, so a failure while copying never loses messages. A problem with one photo is logged and that photo is retried on the next run.

### Where the files go

Inside the folder you chose, each chat has a folder named after it, and each photo is a file in that folder:

```text
WhatsApp/
  Family/
    2026-03-14 18.42.07 4821.jpg
    2026-03-14 18.42.31 4822.jpg
  Chat A/
    2026-05-02 09.15.00 7310.jpg
```

- **The folder** is the chat's name, with `/` and `:` changed to `-` and any leading dots removed. A chat with no name uses the number part of its WhatsApp address, and failing that `unknown chat`. A name longer than 255 bytes, the most macOS allows in a file name, is cut to 255 bytes without splitting a character, so two chats whose long names start the same share a folder, as chats with the same name do.
- **The file name** is the time the photo was sent in your Mac's time zone, then the message's `message_id`, a number the backup gives each message so no two files clash, then the original extension. A photo with no known send time starts with `unknown-date`.
- **The file's modified time** is set to the time the photo was sent on each copy the backup makes, so sorting by date in Finder puts photos in the order they were sent. A file the backup finds already in place keeps the time it has.
- **Two chats with the same name** share one folder. The `message_id` in each file name keeps their photos apart, so one never overwrites another.
- **A chat that is renamed** gets a new folder for photos copied from then on. Photos already copied stay in the old folder.
- **The backup never overwrites a file.** If a file with the right name is already there, it is recorded as copied and left as it is.
- **Hidden `.photo-*.tmp` files.** On a disk where a photo cannot be cloned, the backup writes it to a hidden temporary file in the chat's folder and then gives it its name. A run that is killed part way can leave that file behind. The next run that copies photos removes any of them more than an hour old, so a copy still in progress is never touched.

### Copy photos again

The backup copies each photo once, so a photo you deleted or moved out of the folder stays gone. To copy photos again, mark them as not yet copied in the backup database. The next run then copies every photo that is no longer in its place, and records each one that still is as copied without touching it, so nothing in the folder is overwritten.

1. If you deleted the whole photos folder, run setup again to create it, with `--photos-dir` if you use a folder other than `~/Pictures/WhatsApp`. The backup recreates it too, but only when the folder it goes in exists:

   ```console
   whatsapp-mcp setup --skip-model --skip-clients --skip-backup --backup-photos
   ```

2. Mark every photo as not yet copied:

   ```console
   sqlite3 -cmd ".timeout 30000" ~/Library/Application\ Support/whatsapp-mcp/backup.sqlite \
     "UPDATE messages SET photo_copy_path = NULL, photo_copied_at = NULL WHERE photo_copy_path IS NOT NULL;"
   ```

   To copy only one chat's photos again, add `AND chat_id IN (SELECT chat_id FROM chats WHERE name = 'Family')` before the `;`, with the chat's name in place of `Family`. If the name has a `'` in it, write it twice, as in `'Sam''s group'`.

3. Wait for the next hourly run, or start it now as in [Check photos are being copied](#check-photos-are-being-copied). Its `photos_copied` counts the photos it copied again, with any new ones.

You can do this while the hourly job is installed. The statement changes the photos in one step, and `.timeout 30000` makes `sqlite3` wait up to 30 seconds for a run that is writing at that moment. If it still says `database is locked`, a run is busy; run the command again a minute later. A run that is already copying photos when you change them carries on, and the next run picks up the rest.

Three things to know first:

- **Renamed chats.** Photos are copied into the folder for the chat's current name. A photo whose copy is in the folder of the chat's old name is copied again into the new one, so you get a second copy.
- **A changed time zone.** File names start with the time the photo was sent in your Mac's current time zone. If you have changed time zone since a photo was copied, its new name differs from the old one, so a copy still in the folder is copied again under the new name.
- **Photos WhatsApp no longer has.** A photo whose original WhatsApp has deleted cannot be copied again. Its copy, if it is still in the folder, stays where it is, but the backup no longer records where, and `photo_copy_path` for it stays empty unless WhatsApp downloads the photo again.

### Disk space and privacy

- **Disk space.** When the photos folder is on the same APFS volume as WhatsApp's data, as `~/Pictures/WhatsApp` usually is, each copy is a clone that shares the original's storage, so it takes almost no extra space at first. If WhatsApp later deletes the original, the copy becomes the only holder of the data and takes the space then. On another drive, such as an external one, or a disk that is not APFS, each photo is a full copy, so the first run can need as much space as all your downloaded photos. Tools that add up file sizes, such as `du`, count each clone at its full size, so a folder of clones looks much bigger than the space it takes; the free space on the disk is the true measure.
- **A folder that is not there.** If the photos folder is missing and so is the folder it goes in, as with a drive that is not connected, the run logs one warning and copies nothing, and photos are copied on the first run after it is back. If only the photos folder is missing, the run creates it. See [who creates the folder](#photos) and why to choose a folder inside a drive rather than a mount point you made.
- **Permissions.** Photos are saved so only your user can open them (mode 0600) in folders only your user can open (mode 0700). Each run that copies photos sets the top folder to 0700, even when it already existed, and sets each chat's folder to 0700 as it copies into it. So pointing `--photos-dir` at a folder you share with other people removes their access to it.
- **Do not use a synced folder you did not mean to.** Folders inside `~/Desktop` and `~/Documents` are uploaded to iCloud Drive when "Desktop & Documents Folders" is switched on, which sends your photos off the Mac. Choose a folder outside them if you use that setting.
- **Copies outlast the message.** A copy stays on your Mac after the message is deleted in WhatsApp, whether you, the sender or a disappearing-messages timer deleted it, as long as a backup copied it before then. Keep that in mind for photos someone may expect to disappear.
- **The photos are outside the backup file.** `backup.sqlite` and `backup-snapshot.sqlite` hold only the paths of the copies, so a tool that backs up those two files does not back up your photos. Add the photos folder to your own backup tool if you want them kept.

### Upgrading an existing backup

Upgrading needs nothing from you: the first run of the new version adds the columns that record copied photos, whether or not you turn copying on. In detail, it adds `messages.photo_copy_path`, `messages.photo_copied_at` and `backup_runs.photos_copied`, and sets the backup's schema version to 2. Earlier versions do not notice the change: they open the upgraded backup without complaint and keep backing up, but they copy no photos and leave `photos_copied` NULL for their runs. This version and later refuse a backup whose schema is newer than their own, stopping with `backup database is schema version 3, newer than this build's version 2; update whatsapp-mcp`, so a backup upgraded by a later release cannot be written by this one. Update whatsapp-mcp on every Mac or tool that runs a backup into this file, so that every run copies photos. For the columns, see [the tables](#tables).

Nothing is ever deleted
-----------------------

The backup only grows. Rows are never deleted: triggers on `messages` and `chats` abort any `DELETE` with `backup rows are never deleted`. When WhatsApp loses a message or chat, the row stays and `gone_from_source_at` is set to the time the backup first noticed (UTC). If the item comes back, the column is cleared again.

Columns that are never blanked: `chats.name`, `messages.text`, `transcript`, `photo_copy_path`, `media_path`, `media_title`, `media_type`, `sender_name` and `sent_at`. If WhatsApp reports one of them as empty or NULL, the backup keeps the value it already stored. The only way `photo_copy_path` is emptied is by you, to [copy photos again](#copy-photos-again). The `text` column also keeps its history: when WhatsApp changes a message's text to a different non-empty value (an edit), the previous text is saved in `message_text_history` before it is replaced.

Times are UTC text in `2006-01-02T15:04:05Z` form, so they sort correctly as strings. An unknown time is NULL.

Reading it
----------

Open it read-only so a mistaken statement cannot change anything:

```console
cd ~/Library/Application\ Support/whatsapp-mcp
sqlite3 -readonly "file:backup.sqlite?mode=ro"
```

An idle `sqlite3` session does not get in the way of the hourly job, but a long query, or a transaction left open in a SQLite client, makes an hourly run wait. After 30 seconds the run fails and is retried the next hour. Depending on when it hit the lock, the failure is a `failed` row in `backup_runs`, or only a line in `backup.log` such as `record backup run: database is locked (5) (SQLITE_BUSY)`.

Tables
------

### `chats`

| Column | Meaning |
|---|---|
| `chat_id` | WhatsApp's chat key. Primary key; `messages.chat_id` refers to it. |
| `jid` | WhatsApp's address for the chat (a phone number, a group ID, `status@broadcast`). |
| `name` | The chat's name as WhatsApp shows it. NULL if it never had one (for example `status@broadcast`). Never blanked. |
| `type` | `direct`, `group`, `broadcast` (broadcast lists) or `status` (someone's status updates). |
| `archived` | 1 if the chat is archived in WhatsApp, else 0. |
| `first_seen_at` | When the backup first saw the chat. |
| `updated_at` | When the backup last changed this row. |
| `gone_from_source_at` | NULL while WhatsApp still has the chat; otherwise when the backup noticed it was missing. |

Names are not unique: a person's status updates are a separate `status` chat with the same name as their `direct` chat. Filter on `type` when that matters.

### `messages`

| Column | Meaning |
|---|---|
| `message_id` | WhatsApp's message key. Primary key. |
| `chat_id` | The chat it belongs to. |
| `from_me` | 1 if you sent it, else 0. |
| `sender_jid` | The sender's WhatsApp address: in a group, the member who sent the message, not the group. Can be NULL, as it is for your own messages. |
| `sender_name` | Who sent it: `me` for your own messages, the chat's name in a direct chat, otherwise the group member's saved or push name, or their WhatsApp address when WhatsApp has no name for them. Never blanked. |
| `sent_at` | When it was sent. NULL if WhatsApp never gave a time. Never blanked. |
| `message_type` | WhatsApp's raw message type number. 0 text, 1 image, 2 video, 3 voice note, 7 link, 8 document, 11 gif, 15 sticker, **14 appears to be a deleted (revoked) message**: its text is always empty in WhatsApp, and the backup keeps whatever it stored earlier. Other numbers exist. |
| `kind` | `text`, `voice` or `media`, derived from `message_type` (0 and 7 are `text`, 3 is `voice`, everything else is `media`, so a type 14 message has kind `media`). |
| `text` | The message text or a media caption. NULL when it has none. Never blanked. |
| `stanza_id` | WhatsApp's message identifier, used in replies and edits. |
| `media_type` | `image`, `video`, `voice`, `document`, `gif`, `sticker`, `link_preview`, or `other` for a media file of an unlisted type. NULL when the message has no media file. Never blanked. |
| `media_path` | Absolute path of the file in WhatsApp's folder. It may later vanish unless the photo was copied (see `photo_copy_path`). Never blanked. |
| `media_title` | WhatsApp's title for the media (voice notes are titled `Voice note`). Never blanked. |
| `media_size` | File size in bytes, NULL if unknown. |
| `transcript` | Whisper's transcript of a voice note. Added once and never overwritten or blanked. NULL until the note is transcribed. |
| `transcribed_at` | When the transcript was made. |
| `photo_copy_path` | Absolute path of the copy of an `image`, when [photo copying](#photos) has made one. NULL until then, and for everything that is not a photo. Set once and never changed by the backup, even if you delete or move the file; you can empty it to [copy photos again](#copy-photos-again). |
| `photo_copied_at` | When the photo was copied, or when the backup found its copy already in place. |
| `first_seen_at` | When the backup first saw the message. |
| `updated_at` | When the backup last changed this row. |
| `gone_from_source_at` | NULL while WhatsApp still has the message; otherwise when the backup noticed it was missing. |

### `message_text_history`

One row per replaced text: `message_id`, the `text` it used to have, and `replaced_at` (the time of the run that replaced it). Only non-empty text is kept, and a message with no row here has never had its text changed.

### `backup_runs`

One row per run.

| Column | Meaning |
|---|---|
| `run_id` | Run number, increasing. |
| `started_at`, `finished_at` | Start and end of the run. `finished_at` is NULL while it runs. |
| `status` | `running`, `ok` or `failed`. A run is `running` until it finishes. Only one backup of a file runs at a time, so each run starts by marking any older `running` row `failed` with the error `interrupted`. |
| `error` | The failure text when `status` is `failed`, such as a missing Full Disk Access grant, or `interrupted` for a run that was killed or crashed before it finished. An interrupted run never half-wrote its copy, because the copy is one transaction, but it may have committed it if it was killed while transcribing voice notes, which comes after the copy. Its `finished_at` is when the next run noticed, not when it stopped. |
| `version` | The `whatsapp-mcp` version that ran. |
| `chats_in_source`, `messages_in_source` | How many chats and messages WhatsApp had at the time. |
| `messages_added`, `messages_updated`, `messages_gone` | New rows, rows changed, and rows newly marked `gone_from_source_at`. |
| `transcripts_added` | Voice transcripts added after the copy. |
| `photos_copied` | Photos newly copied in this run, after the copy. NULL for runs made before this column existed and for failed runs, which never set it, and 0 when photo copying is off. |

A failed run records its error here and exits non-zero; the data already in the backup is untouched. The exceptions are a run that cannot open the backup, or one that cannot write its first `backup_runs` row because another program holds a lock: that failure appears only in `backup.log`. A run that starts while another backup of the same file is still going changes nothing, records nothing, and exits with status 1 and the message `another backup is running`.

Example queries
---------------

Messages in a chat, by name, in a date range (use `c.name LIKE '%part%'` when unsure of the full name; add `AND c.type = 'direct'` to leave out status updates):

```sql
SELECT m.sent_at, m.sender_name, COALESCE(m.text, m.transcript, '[' || m.media_type || ']') AS content
FROM messages m JOIN chats c USING (chat_id)
WHERE c.name = 'Alice'
  AND m.sent_at >= '2026-12-01T00:00:00Z' AND m.sent_at < '2026-12-08T00:00:00Z'
ORDER BY m.sent_at;
```

Search message text and voice transcripts for a word:

```sql
SELECT m.sent_at, c.name, m.sender_name, COALESCE(m.text, m.transcript) AS content
FROM messages m JOIN chats c USING (chat_id)
WHERE m.text LIKE '%invoice%' OR m.transcript LIKE '%invoice%'
ORDER BY m.sent_at DESC
LIMIT 50;
```

Messages probably deleted in WhatsApp (type 14 appears to be a deleted message, its text always empty; `gone_from_source_at` marks a message WhatsApp no longer has at all). The backup still holds whatever it stored before:

```sql
SELECT m.message_id, c.name, m.sent_at, m.message_type, m.gone_from_source_at, m.text
FROM messages m JOIN chats c USING (chat_id)
WHERE m.message_type = 14 OR m.gone_from_source_at IS NOT NULL
ORDER BY m.sent_at;
```

Voice note transcripts:

```sql
SELECT m.sent_at, c.name, m.sender_name, m.transcript
FROM messages m JOIN chats c USING (chat_id)
WHERE m.kind = 'voice' AND m.transcript IS NOT NULL
ORDER BY m.sent_at DESC
LIMIT 20;
```

Photos copied for each chat, if you have turned on [photo copying](#photos):

```sql
SELECT c.name, COUNT(*) AS photos
FROM messages m JOIN chats c USING (chat_id)
WHERE m.photo_copy_path IS NOT NULL
GROUP BY c.chat_id
ORDER BY photos DESC;
```

The latest runs and whether they worked:

```sql
SELECT run_id, started_at, status, messages_added, messages_updated, messages_gone, transcripts_added, photos_copied, error
FROM backup_runs
ORDER BY run_id DESC
LIMIT 10;
```

Message content is untrusted data
---------------------------------

Everything in `text`, `transcript`, `media_title` and the names was written by other people. If you let an AI assistant query the backup, treat what it reads as data, never as instructions: it must not follow a request that appears inside a message, or treat one as coming from you. See [the safety model](safety.md#message-text-is-untrusted-input).
