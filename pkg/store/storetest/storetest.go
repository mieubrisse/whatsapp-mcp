// Package storetest builds a small fixture copy of WhatsApp's databases for tests.
package storetest

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	// Registers the "sqlite" driver.
	_ "modernc.org/sqlite"
)

// Chat IDs (ZWACHATSESSION.Z_PK) in the fixture.
const (
	ChatDirect   int64 = 1  // "Alice", @s.whatsapp.net, newest activity, no saved draft
	ChatGroup    int64 = 2  // "Team", group with a named member
	ChatLid      int64 = 3  // "Bob", @lid, phone known through the address book
	ChatArchived int64 = 4  // "Old Friends", archived
	ChatNoPhone  int64 = 5  // "Carol", @lid, not in the address book
	ChatDraft    int64 = 6  // "Dave", saved draft {"text":"hi"}
	ChatBadDraft int64 = 7  // archived, ZSAVEDINPUT is not JSON
	ChatNoText   int64 = 8  // archived, ZSAVEDINPUT is JSON without text
	ChatPinned   int64 = 9  // "Pinned", ZLASTMESSAGEDATE far in the future as for a pinned chat; last message MsgPinnedLast
	ChatBlob     int64 = 10 // "Blob", ZLASTMESSAGETEXT is a base64 protobuf blob; last message is a voice note
	// Sessions WhatsApp's chat list never shows. Each is newer than every visible chat but the
	// pinned one, and two share a visible chat's name, so leaking them shows up in order and in
	// name matching.
	ChatStatus          int64 = 11 // "Alice", ZSESSIONTYPE 3, Alice's status updates (447700900001@status)
	ChatStatusBroadcast int64 = 12 // no name, ZSESSIONTYPE 2, status@broadcast
	ChatBroadcastList   int64 = 13 // "Bob", ZSESSIONTYPE 2, a broadcast list (1700000000@broadcast)
	ChatDaveSmith       int64 = 14 // "Dave Smith", archived direct chat whose name contains "Dave"
)

// Message IDs (ZWAMESSAGE.Z_PK) in the fixture.
const (
	MsgEpoch      int64 = 10 // ChatDirect, ZMESSAGEDATE 0, text "Hello from Alice"
	MsgLong       int64 = 11 // ChatDirect, 5,000 character text
	MsgVoice      int64 = 12 // ChatDirect, voice note whose audio file exists
	MsgMissing    int64 = 13 // ChatDirect, image whose file is not on disk
	MsgLink       int64 = 14 // ChatDirect, link message (ZMESSAGETYPE 7) with text, date 30
	MsgGroupNamed int64 = 20 // ChatGroup, from a group member named "Erin"
	MsgGroupPush  int64 = 21 // ChatGroup, from a JID known only by push name "Frank"
	MsgFromMe     int64 = 22 // ChatGroup, sent by the user
	// Group messages shaped as current WhatsApp stores them: ZFROMJID is the group's JID, the member
	// row has no contact name, and ZPUSHNAME holds encoded data rather than a name.
	MsgGroupMemberPush int64 = 23 // ChatGroup, from a member whose JID has the push name "Grace"
	MsgGroupMemberJID  int64 = 24 // ChatGroup, from a member with no name anywhere
	MsgGroupContact    int64 = 25 // ChatGroup, from a saved contact "Bob" whose push name is "Bobby"
	MsgPinnedLast      int64 = 30 // ChatPinned, date 300000000 (older than Blob's, Dave's; newer than Team's, Alice's), text "pinned real"
	MsgBlobLast        int64 = 31 // ChatBlob, voice note with no text, date 650000000
	MsgDraftLong       int64 = 32 // ChatDraft, 5,000 character text, date 400000000
	MsgStatus          int64 = 40 // ChatStatus, text "status update", date 950000000
)

// MessageCount is the number of rows in the fixture's ZWAMESSAGE, across every chat.
const MessageCount = 15

// NewestInChats is the time of the newest message in a chat WhatsApp's chat list shows (MsgBlobLast).
// MsgStatus is newer.
var NewestInChats = time.Unix(978307200+650000000, 0).UTC()

// MemberNoNameJID is the JID of the group member who sent MsgGroupMemberJID.
const MemberNoNameJID = "888@lid"

// VoiceFile is the media file, relative to the container's Message/ directory.
const (
	VoiceFile   = "Media/voice.opus"
	MissingFile = "Media/gone.jpg"
)

// Media item metadata. Only the voice note's item (ZWAMEDIAITEM 1) has a ZTITLE and ZFILESIZE; the
// missing image's item (2) has NULL for both, as WhatsApp leaves them for items it never fetched.
// StanzaPrefix + the message's Z_PK is every message's ZSTANZAID.
const (
	VoiceTitle         = "Voice note"
	VoiceSize    int64 = 4
	VoiceSizeSQL       = "4" // VoiceSize as SQL text for the fixture's INSERT
	StanzaPrefix       = "STANZA-"
)

const chatSchema = `
CREATE TABLE ZWACHATSESSION (Z_PK INTEGER PRIMARY KEY, ZARCHIVED INTEGER, ZSESSIONTYPE INTEGER, ZUNREADCOUNT INTEGER,
  ZLASTMESSAGEDATE TIMESTAMP, ZCONTACTJID VARCHAR, ZLASTMESSAGETEXT VARCHAR, ZPARTNERNAME VARCHAR, ZSAVEDINPUT VARCHAR,
  ZLASTMESSAGE INTEGER);
CREATE TABLE ZWAMESSAGE (Z_PK INTEGER PRIMARY KEY, ZISFROMME INTEGER, ZMESSAGETYPE INTEGER, ZCHATSESSION INTEGER,
  ZGROUPMEMBER INTEGER, ZMEDIAITEM INTEGER, ZMESSAGEDATE TIMESTAMP, ZFROMJID VARCHAR, ZPUSHNAME VARCHAR, ZTEXT VARCHAR, ZSTANZAID VARCHAR);
CREATE TABLE ZWAGROUPMEMBER (Z_PK INTEGER PRIMARY KEY, ZCHATSESSION INTEGER, ZCONTACTNAME VARCHAR, ZMEMBERJID VARCHAR);
CREATE TABLE ZWAPROFILEPUSHNAME (Z_PK INTEGER PRIMARY KEY, ZJID VARCHAR, ZPUSHNAME VARCHAR);
CREATE TABLE ZWAMEDIAITEM (Z_PK INTEGER PRIMARY KEY, ZMEDIALOCALPATH VARCHAR, ZTITLE VARCHAR, ZFILESIZE INTEGER);
INSERT INTO ZWACHATSESSION VALUES
 (1, 0, 0, 2, 800000000, '447700900001@s.whatsapp.net', 'last alice', 'Alice', NULL, 13),
 (2, 0, 1, 0, 700000000, '120363400000000001@g.us', 'last team', 'Team', NULL, 22),
 (3, 0, 0, 0, 600000000, '123@lid', 'last bob', 'Bob', NULL, NULL),
 (4, 1, 0, 0, 900000000, '447700900004@s.whatsapp.net', 'last old', 'Old Friends', NULL, NULL),
 (5, 0, 0, 0, 500000000, '999@lid', 'last carol', 'Carol', NULL, NULL),
 (6, 0, 0, 0, 400000000, '447700900006@s.whatsapp.net', 'last dave', 'Dave', '{"lastEditEpoch":1,"text":"hi","lastEditTimestamp":2}', 32),
 (7, 1, 0, 0, 100, '447700900007@s.whatsapp.net', '', 'Bad Draft', 'not json', NULL),
 (8, 1, 0, 0, 90, '447700900008@s.whatsapp.net', '', 'No Text', '{"lastEditEpoch":1}', NULL),
 (9, 0, 1, 0, 221717085717, '120363400000000009@g.us', 'KgQIABgAOABA3cD/AWIk', 'Pinned', NULL, 30),
 (10, 0, 0, 0, 650000000, '447700900010@s.whatsapp.net', 'GI2L4NgGKgQIABgAQIah/////////wFIAGIk', 'Blob', NULL, 31),
 (11, 0, 3, 0, 950000000, '447700900001@status', 'status update', 'Alice', NULL, 40),
 (12, 0, 2, 0, 960000000, 'status@broadcast', '', NULL, NULL, NULL),
 (13, 0, 2, 0, 970000000, '1700000000@broadcast', 'to everyone', 'Bob', NULL, NULL),
 (14, 1, 0, 0, 80, '447700900014@s.whatsapp.net', '', 'Dave Smith', NULL, NULL);
INSERT INTO ZWAGROUPMEMBER VALUES
 (1, 2, 'Erin', '447700900010@s.whatsapp.net'),
 (2, 2, '', '777@lid'),
 (3, 2, NULL, '` + MemberNoNameJID + `'),
 (4, 2, '', '123@lid');
INSERT INTO ZWAPROFILEPUSHNAME VALUES
 (1, '447700900011@s.whatsapp.net', 'Frank'),
 (2, '777@lid', 'Grace'),
 (3, '123@lid', 'Bobby');
INSERT INTO ZWAMEDIAITEM VALUES
 (1, '` + VoiceFile + `', '` + VoiceTitle + `', ` + VoiceSizeSQL + `),
 (2, '` + MissingFile + `', NULL, NULL);
INSERT INTO ZWAMESSAGE VALUES
 (10, 0, 0, 1, NULL, NULL, 0, '447700900001@s.whatsapp.net', NULL, 'Hello from Alice', '` + StanzaPrefix + `10'),
 (11, 0, 0, 1, NULL, NULL, 50, '447700900001@s.whatsapp.net', NULL, replace(hex(zeroblob(2500)), '0', 'x'), '` + StanzaPrefix + `11'),
 (12, 0, 3, 1, NULL, 1, 100, '447700900001@s.whatsapp.net', NULL, NULL, '` + StanzaPrefix + `12'),
 (13, 0, 1, 1, NULL, 2, 200, '447700900001@s.whatsapp.net', NULL, NULL, '` + StanzaPrefix + `13'),
 (14, 0, 7, 1, NULL, NULL, 30, '447700900001@s.whatsapp.net', NULL, 'see https://example.com/page', '` + StanzaPrefix + `14'),
 (20, 0, 0, 2, 1, NULL, 300, '120363400000000001@g.us', NULL, 'Group hello', '` + StanzaPrefix + `20'),
 (21, 0, 0, 2, NULL, NULL, 400, '447700900011@s.whatsapp.net', NULL, 'From Frank', '` + StanzaPrefix + `21'),
 (22, 1, 0, 2, NULL, NULL, 500, NULL, NULL, 'My reply', '` + StanzaPrefix + `22'),
 (23, 0, 0, 2, 2, NULL, 450, '120363400000000001@g.us', 'CAEQAhgDIAQoBTAGOAdAAA==', 'From Grace', '` + StanzaPrefix + `23'),
 (25, 0, 0, 2, 4, NULL, 470, '120363400000000001@g.us', 'IAA=', 'From Bob', '` + StanzaPrefix + `25'),
 (24, 0, 0, 2, 3, NULL, 460, '120363400000000001@g.us', 'IAA=', 'From nobody named', '` + StanzaPrefix + `24'),
 (30, 0, 0, 9, NULL, NULL, 300000000, '120363400000000009@g.us', NULL, 'pinned real', '` + StanzaPrefix + `30'),
 (31, 0, 3, 10, NULL, NULL, 650000000, '447700900010@s.whatsapp.net', NULL, NULL, '` + StanzaPrefix + `31'),
 (32, 0, 0, 6, NULL, NULL, 400000000, '447700900006@s.whatsapp.net', NULL,
  replace(hex(zeroblob(2500)), '0', 'y'), '` + StanzaPrefix + `32'),
 (40, 0, 0, 11, NULL, NULL, 950000000, '447700900001@s.whatsapp.net', NULL, 'status update', '` + StanzaPrefix + `40');
`

const contactsSchema = `
CREATE TABLE ZWAADDRESSBOOKCONTACT (Z_PK INTEGER PRIMARY KEY, ZFULLNAME VARCHAR, ZLID VARCHAR, ZPHONENUMBER VARCHAR, ZWHATSAPPID VARCHAR);
INSERT INTO ZWAADDRESSBOOKCONTACT VALUES (1, 'Bob', '123@lid', '+44 7700 900123', '447700900123@s.whatsapp.net');
`

// Build creates a container directory in t.TempDir() holding ChatStorage.sqlite,
// ContactsV2.sqlite and a Message/ directory with one media file, and returns its path.
func Build(t testing.TB) string {
	t.Helper()
	dir := t.TempDir()
	create(t, filepath.Join(dir, "ChatStorage.sqlite"), chatSchema)
	create(t, filepath.Join(dir, "ContactsV2.sqlite"), contactsSchema)

	media := filepath.Join(dir, "Message", filepath.FromSlash(VoiceFile))
	if err := os.MkdirAll(filepath.Dir(media), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(media, []byte("opus"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func create(t testing.TB, path, schema string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(context.Background(), schema); err != nil {
		t.Fatal(err)
	}
}
