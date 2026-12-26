package store

import (
	"context"
	"database/sql"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/swade1987/whatsapp-mcp/pkg/store/storetest"
)

const (
	nameAlice = "Alice"
	nameBob   = "Bob"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(storetest.Build(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// openWith opens a fixture copy after running stmts against its chat database, so a test can add
// rows without changing the shared fixture or its counts.
func openWith(t *testing.T, stmts ...string) *Store {
	t.Helper()
	dir := storetest.Build(t)
	db, err := sql.Open("sqlite", filepath.Join(dir, "ChatStorage.sqlite"))
	require.NoError(t, err)
	for _, q := range stmts {
		_, err = db.ExecContext(context.Background(), q)
		require.NoError(t, err, q)
	}
	require.NoError(t, db.Close())
	s, err := Open(dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestOpenIsReadOnly(t *testing.T) {
	s := open(t)
	_, err := s.chat.ExecContext(context.Background(), `INSERT INTO ZWACHATSESSION (Z_PK, ZPARTNERNAME) VALUES (99, 'x')`)
	require.Error(t, err)
	_, err = s.contacts.ExecContext(context.Background(), `DELETE FROM ZWAADDRESSBOOKCONTACT`)
	require.Error(t, err)
}

func TestOpenMissingContainer(t *testing.T) {
	_, err := Open(t.TempDir())
	require.Error(t, err)
}

// A file that can be stat'ed but not opened (how macOS refuses a process without Full Disk Access)
// must surface as fs.ErrPermission, so the caller can name the missing grant.
func TestOpenUnreadableFileIsPermissionError(t *testing.T) {
	dir := storetest.Build(t)
	db := filepath.Join(dir, "ChatStorage.sqlite")
	require.NoError(t, os.Chmod(db, 0o000))
	t.Cleanup(func() { _ = os.Chmod(db, 0o600) })
	_, err := Open(dir)
	require.Error(t, err)
	require.ErrorIs(t, err, fs.ErrPermission)
}

func TestListChatsNewestFirstAndArchivedFilter(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	chats, err := s.ListChats(ctx, ChatFilter{})
	require.NoError(t, err)
	var names []string
	for _, c := range chats {
		names = append(names, c.Name)
	}
	require.Equal(t, []string{"Blob", nameBob, "Carol", "Dave", "Pinned", "Team", nameAlice}, names)
	require.Equal(t, TypeDirect, chatByName(t, chats, nameAlice).Type)
	require.Equal(t, TypeGroup, chatByName(t, chats, "Team").Type)
	require.Equal(t, 2, chatByName(t, chats, nameAlice).Unread)

	all, err := s.ListChats(ctx, ChatFilter{IncludeArchived: true})
	require.NoError(t, err)
	old := chatByName(t, all, "Old Friends")
	require.True(t, old.Archived)

	limited, err := s.ListChats(ctx, ChatFilter{Limit: 2})
	require.NoError(t, err)
	require.Len(t, limited, 2)

	byName, err := s.ListChats(ctx, ChatFilter{Name: "ali"})
	require.NoError(t, err)
	require.Len(t, byName, 1)
	require.Equal(t, nameAlice, byName[0].Name)
}

func TestChatAndNotFound(t *testing.T) {
	s := open(t)
	c, err := s.Chat(context.Background(), storetest.ChatGroup)
	require.NoError(t, err)
	require.Equal(t, "Team", c.Name)
	_, err = s.Chat(context.Background(), 12345)
	require.ErrorIs(t, err, ErrNotFound)
}

func TestFindChats(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	byName, err := s.FindChats(ctx, "alice")
	require.NoError(t, err)
	require.Len(t, byName, 1)

	byNumber, err := s.FindChats(ctx, "+44 7700 900001")
	require.NoError(t, err)
	require.Len(t, byNumber, 1)
	require.Equal(t, storetest.ChatDirect, byNumber[0].ID)

	byLidNumber, err := s.FindChats(ctx, "447700900123")
	require.NoError(t, err)
	require.Len(t, byLidNumber, 1)
	require.Equal(t, storetest.ChatLid, byLidNumber[0].ID)
}

func TestMessagesOldestFirstWithSenders(t *testing.T) {
	s := open(t)
	msgs, err := s.Messages(context.Background(), storetest.ChatGroup, MessageQuery{})
	require.NoError(t, err)
	require.Len(t, msgs, 6)
	require.Equal(t, storetest.MsgGroupNamed, msgs[0].ID)
	require.Equal(t, "Erin", msgs[0].Sender)
	require.Equal(t, "Frank", msgs[1].Sender)
	// Push name looked up by the member's JID, not the group's; never the encoded ZPUSHNAME.
	require.Equal(t, storetest.MsgGroupMemberPush, msgs[2].ID)
	require.Equal(t, "Grace", msgs[2].Sender)
	require.Equal(t, storetest.MsgGroupMemberJID, msgs[3].ID)
	require.Equal(t, storetest.MemberNoNameJID, msgs[3].Sender)
	// A saved contact shows under the address book name, as in WhatsApp, ahead of the push name.
	require.Equal(t, storetest.MsgGroupContact, msgs[4].ID)
	require.Equal(t, "Bob", msgs[4].Sender)
	require.Equal(t, "me", msgs[5].Sender)
	require.True(t, msgs[5].FromMe)

	direct, err := s.Messages(context.Background(), storetest.ChatDirect, MessageQuery{})
	require.NoError(t, err)
	require.Equal(t, storetest.MsgEpoch, direct[0].ID)
	require.Equal(t, nameAlice, direct[0].Sender)
	require.Equal(t, time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC), direct[0].Time)
}

func TestMessagesLimitKeepsNewestAndRange(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	msgs, err := s.Messages(ctx, storetest.ChatDirect, MessageQuery{Limit: 2})
	require.NoError(t, err)
	require.Len(t, msgs, 2)
	require.Equal(t, storetest.MsgVoice, msgs[0].ID)
	require.Equal(t, storetest.MsgMissing, msgs[1].ID)

	after := time.Unix(60+appleEpochOffset, 0)
	before := time.Unix(150+appleEpochOffset, 0)
	ranged, err := s.Messages(ctx, storetest.ChatDirect, MessageQuery{After: after, Before: before})
	require.NoError(t, err)
	require.Len(t, ranged, 1)
	require.Equal(t, storetest.MsgVoice, ranged[0].ID)
}

func TestMessagesKindAndMedia(t *testing.T) {
	s := open(t)
	msgs, err := s.Messages(context.Background(), storetest.ChatDirect, MessageQuery{})
	require.NoError(t, err)
	byID := map[int64]Message{}
	for _, m := range msgs {
		byID[m.ID] = m
	}
	require.Equal(t, "text", byID[storetest.MsgEpoch].Kind)
	require.Empty(t, byID[storetest.MsgEpoch].MediaPath)
	require.False(t, byID[storetest.MsgEpoch].MediaOnDisk)

	voice := byID[storetest.MsgVoice]
	require.Equal(t, "voice", voice.Kind)
	require.True(t, strings.HasSuffix(voice.MediaPath, "/Message/"+storetest.VoiceFile))
	require.True(t, voice.MediaOnDisk)

	img := byID[storetest.MsgMissing]
	require.Equal(t, "media", img.Kind)
	require.NotEmpty(t, img.MediaPath)
	require.False(t, img.MediaOnDisk)
}

func TestMessagesTruncatesLongText(t *testing.T) {
	s := open(t)
	msgs, err := s.Messages(context.Background(), storetest.ChatDirect, MessageQuery{})
	require.NoError(t, err)
	for _, m := range msgs {
		if m.ID == storetest.MsgLong {
			require.Equal(t, strings.Repeat("x", 4000)+" [truncated]", m.Text)
			return
		}
	}
	t.Fatal("long message not returned")
}

func TestSearchIsCaseInsensitive(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	msgs, err := s.Search(ctx, "GROUP HELLO", 0, 10)
	require.NoError(t, err)
	require.Len(t, msgs, 1)
	require.Equal(t, storetest.MsgGroupNamed, msgs[0].ID)

	scoped, err := s.Search(ctx, "hello", storetest.ChatGroup, 10)
	require.NoError(t, err)
	require.Len(t, scoped, 1)

	all, err := s.Search(ctx, "hello", 0, 10)
	require.NoError(t, err)
	require.Len(t, all, 2)
}

func TestSearchTreatsWildcardsLiterally(t *testing.T) {
	s := open(t)
	msgs, err := s.Search(context.Background(), "%", 0, 10)
	require.NoError(t, err)
	require.Empty(t, msgs)
}

func TestPhoneNumberForLidChat(t *testing.T) {
	s := open(t)
	p, err := s.PhoneNumber(context.Background(), storetest.ChatLid)
	require.NoError(t, err)
	require.Equal(t, "447700900123", p)
}

func TestPhoneNumberForPhoneJID(t *testing.T) {
	s := open(t)
	p, err := s.PhoneNumber(context.Background(), storetest.ChatDirect)
	require.NoError(t, err)
	require.Equal(t, "447700900001", p)
}

func TestPhoneNumberNone(t *testing.T) {
	s := open(t)
	for _, id := range []int64{storetest.ChatNoPhone, storetest.ChatGroup} {
		_, err := s.PhoneNumber(context.Background(), id)
		require.ErrorIs(t, err, ErrNoPhone)
	}
}

func TestSavedDraft(t *testing.T) {
	s := open(t)
	d, err := s.SavedDraft(context.Background(), storetest.ChatDraft)
	require.NoError(t, err)
	require.Equal(t, "hi", d)

	d, err = s.SavedDraft(context.Background(), storetest.ChatDirect)
	require.NoError(t, err)
	require.Empty(t, d)
}

func TestSavedDraftMalformed(t *testing.T) {
	s := open(t)
	d, err := s.SavedDraft(context.Background(), storetest.ChatBadDraft)
	require.ErrorIs(t, err, ErrUnreadableDraft)
	require.Empty(t, d)
}

func TestSavedDraftNoText(t *testing.T) {
	s := open(t)
	d, err := s.SavedDraft(context.Background(), storetest.ChatNoText)
	require.ErrorIs(t, err, ErrUnreadableDraft)
	require.Empty(t, d)
}

func chatByName(t *testing.T, chats []Chat, name string) Chat {
	t.Helper()
	for _, c := range chats {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no chat named %q", name)
	return Chat{}
}

// TestPinnedChatsAreOrderedByTheirRealLastMessage: WhatsApp stores a pinned chat's ZLASTMESSAGEDATE
// far in the future, but the fixture's pinned chat last had a message older than Blob's and Dave's,
// so a small limit must return those two and not the pinned chat. Bob and Carol have no last message
// row but a ZLASTMESSAGEDATE, which is the time they show, so they sort by it.
func TestPinnedChatsAreOrderedByTheirRealLastMessage(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	two, err := s.ListChats(ctx, ChatFilter{Limit: 2})
	require.NoError(t, err)
	require.Len(t, two, 2)
	require.Equal(t, "Blob", two[0].Name)
	require.Equal(t, nameBob, two[1].Name)

	// The pinned chat sits after every chat with a newer last message and before every older one.
	everyone, err := s.ListChats(ctx, ChatFilter{})
	require.NoError(t, err)
	pinnedAt := indexOf(chatNames(everyone), "Pinned")
	require.GreaterOrEqual(t, pinnedAt, 0)
	require.True(t, everyone[pinnedAt].Pinned)
	for i, c := range everyone {
		switch {
		case c.LastTime.After(everyone[pinnedAt].LastTime):
			require.Less(t, i, pinnedAt, "%s is newer than Pinned", c.Name)
		case c.LastTime.Before(everyone[pinnedAt].LastTime):
			require.Greater(t, i, pinnedAt, "%s is older than Pinned", c.Name)
		}
	}

	// The times a client sees must never be out of order.
	for i := 1; i < len(everyone); i++ {
		require.False(t, everyone[i].LastTime.After(everyone[i-1].LastTime), "%s (%v) is listed after %s (%v)",
			everyone[i].Name, everyone[i].LastTime, everyone[i-1].Name, everyone[i-1].LastTime)
	}

	// FindChats follows the same order. "e" matches several chat names, including these four.
	found, err := s.FindChats(ctx, "e")
	require.NoError(t, err)
	var names []string
	for _, c := range found {
		names = append(names, c.Name)
	}
	require.GreaterOrEqual(t, indexOf(names, "Pinned"), 0, "FindChats should match the pinned chat")
	require.Less(t, indexOf(names, "Blob"), indexOf(names, "Pinned"))
	require.Less(t, indexOf(names, "Dave"), indexOf(names, "Pinned"))
	require.Less(t, indexOf(names, "Pinned"), indexOf(names, "Team"))
}

func chatNames(chats []Chat) []string {
	var names []string
	for _, c := range chats {
		names = append(names, c.Name)
	}
	return names
}

// TestChatsWithNoTimeComeLastAndTiesKeepZPKOrder: a pinned chat with no last message and a chat with
// no time at all come after every chat that has a time, higher Z_PK first, and two chats whose last
// messages share a time are listed higher Z_PK first, by both ListChats and FindChats.
func TestChatsWithNoTimeComeLastAndTiesKeepZPKOrder(t *testing.T) {
	s := openWith(t,
		`INSERT INTO ZWACHATSESSION (Z_PK, ZARCHIVED, ZSESSIONTYPE, ZLASTMESSAGEDATE, ZCONTACTJID, ZPARTNERNAME, ZLASTMESSAGE)
		 VALUES (49, 0, 0, NULL, '447700900049@s.whatsapp.net', 'Zed Neither', NULL),
		        (50, 0, 0, 900000000000, '447700900050@s.whatsapp.net', 'Zed PinnedEmpty', NULL),
		        (51, 0, 0, 1, '447700900051@s.whatsapp.net', 'Zed TieA', 90),
		        (52, 0, 0, 1, '447700900052@s.whatsapp.net', 'Zed TieB', 91)`,
		`INSERT INTO ZWAMESSAGE (Z_PK, ZISFROMME, ZMESSAGETYPE, ZCHATSESSION, ZMESSAGEDATE, ZTEXT)
		 VALUES (90, 0, 0, 51, 450000000, 'tie a'), (91, 0, 0, 52, 450000000, 'tie b')`)
	ctx := context.Background()

	listed, err := s.ListChats(ctx, ChatFilter{})
	require.NoError(t, err)
	names := chatNames(listed)
	require.Equal(t, []string{"Zed PinnedEmpty", "Zed Neither"}, names[len(names)-2:])
	require.True(t, listed[len(listed)-2].Pinned)
	tieB := indexOf(names, "Zed TieB")
	require.Equal(t, tieB+1, indexOf(names, "Zed TieA"), "equal times: higher Z_PK first")

	found, err := s.FindChats(ctx, "Zed")
	require.NoError(t, err)
	require.Equal(t, []string{"Zed TieB", "Zed TieA", "Zed PinnedEmpty", "Zed Neither"}, chatNames(found))
}

func indexOf(names []string, name string) int {
	for i, n := range names {
		if n == name {
			return i
		}
	}
	return -1
}

func TestPinnedChatsKeepTheirRealLastMessage(t *testing.T) {
	chats, err := open(t).ListChats(context.Background(), ChatFilter{})
	require.NoError(t, err)

	pinned := chatByName(t, chats, "Pinned")
	require.True(t, pinned.Pinned)
	require.Equal(t, "pinned real", pinned.LastMessage)
	require.Equal(t, time.Unix(300000000+appleEpochOffset, 0).UTC(), pinned.LastTime)

	require.False(t, chatByName(t, chats, nameAlice).Pinned)
}

func TestLastMessageNeverComesFromTheRawBlob(t *testing.T) {
	chats, err := open(t).ListChats(context.Background(), ChatFilter{})
	require.NoError(t, err)

	blob := chatByName(t, chats, "Blob")
	require.Equal(t, "[voice note]", blob.LastMessage)
	require.Equal(t, time.Unix(650000000+appleEpochOffset, 0).UTC(), blob.LastTime)

	require.Equal(t, "[media]", chatByName(t, chats, nameAlice).LastMessage)
	require.Equal(t, "My reply", chatByName(t, chats, "Team").LastMessage)
	// No last message row: never fall back to the raw ZLASTMESSAGETEXT.
	require.Empty(t, chatByName(t, chats, nameBob).LastMessage)
}

func TestLastMessageIsTruncated(t *testing.T) {
	chats, err := open(t).ListChats(context.Background(), ChatFilter{})
	require.NoError(t, err)
	dave := chatByName(t, chats, "Dave")
	require.True(t, strings.HasSuffix(dave.LastMessage, truncatedSuffix))
	require.Len(t, []rune(dave.LastMessage), maxTextRunes+len([]rune(truncatedSuffix)))
}

func TestChatAndFindChatsCarryPinnedAndLastMessage(t *testing.T) {
	s := open(t)
	c, err := s.Chat(context.Background(), storetest.ChatPinned)
	require.NoError(t, err)
	require.True(t, c.Pinned)
	require.Equal(t, "pinned real", c.LastMessage)

	found, err := s.FindChats(context.Background(), "Pinned")
	require.NoError(t, err)
	require.Len(t, found, 1)
	require.True(t, found[0].Pinned)
}

// TestStatusAndBroadcastSessionsHidden: WhatsApp's chat list shows neither status sessions
// (ZSESSIONTYPE 3) nor broadcasts (ZSESSIONTYPE 2), so listing and name lookup skip them (SC1),
// while reading one by its ID still works.
func TestStatusAndBroadcastSessionsHidden(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	hidden := map[int64]bool{storetest.ChatStatus: true, storetest.ChatStatusBroadcast: true, storetest.ChatBroadcastList: true}

	for _, f := range []ChatFilter{{}, {IncludeArchived: true, Limit: 100}, {Name: nameAlice}, {Name: nameBob}} {
		chats, err := s.ListChats(ctx, f)
		require.NoError(t, err)
		for _, c := range chats {
			require.False(t, hidden[c.ID], "ListChats(%+v) returned hidden session %d (%s)", f, c.ID, c.Type)
		}
	}
	for _, q := range []string{nameAlice, nameBob, "", "447700900001", "1700000000"} {
		chats, err := s.FindChats(ctx, q)
		require.NoError(t, err)
		for _, c := range chats {
			require.False(t, hidden[c.ID], "FindChats(%q) returned hidden session %d (%s)", q, c.ID, c.Type)
		}
	}

	c, err := s.Chat(ctx, storetest.ChatStatus)
	require.NoError(t, err)
	require.Equal(t, TypeStatus, c.Type)
	b, err := s.Chat(ctx, storetest.ChatBroadcastList)
	require.NoError(t, err)
	require.Equal(t, TypeBroadcast, b.Type)
	msgs, err := s.Messages(ctx, storetest.ChatStatus, MessageQuery{})
	require.NoError(t, err)
	require.Len(t, msgs, 1)
	require.Equal(t, "status update", msgs[0].Text)
}

// TestLinkMessagesAreText: WhatsApp stores a message whose text contains a link as ZMESSAGETYPE 7
// (measured on a real store: every one had text). It is a text message, not media.
func TestLinkMessagesAreText(t *testing.T) {
	msgs, err := open(t).Messages(context.Background(), storetest.ChatDirect, MessageQuery{})
	require.NoError(t, err)
	for _, m := range msgs {
		if m.ID == storetest.MsgLink {
			require.Equal(t, "text", m.Kind)
			require.Equal(t, "see https://example.com/page", m.Text)
			return
		}
	}
	t.Fatal("link message not returned")
}

func TestLatestMessageIDAndOutgoingTexts(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	id, err := s.LatestMessageID(ctx, storetest.ChatGroup)
	require.NoError(t, err)
	require.Equal(t, storetest.MsgGroupContact, id, "the highest ID, not the newest date")
	id, err = s.LatestMessageID(ctx, storetest.ChatNoPhone)
	require.NoError(t, err)
	require.Zero(t, id, "a chat with no messages")

	texts, err := s.OutgoingTexts(ctx, storetest.ChatGroup, 0)
	require.NoError(t, err)
	require.Equal(t, []string{"My reply"}, texts, "only the user's own messages")
	texts, err = s.OutgoingTexts(ctx, storetest.ChatGroup, storetest.MsgFromMe)
	require.NoError(t, err)
	require.Empty(t, texts, "only messages after the given ID")
	texts, err = s.OutgoingTexts(ctx, storetest.ChatDirect, 0)
	require.NoError(t, err)
	require.Empty(t, texts)
}

func TestSavedName(t *testing.T) {
	dir := storetest.Build(t)
	db, err := sql.Open("sqlite", filepath.Join(dir, "ContactsV2.sqlite"))
	require.NoError(t, err)
	_, err = db.ExecContext(context.Background(), `INSERT INTO ZWAADDRESSBOOKCONTACT VALUES
		(50, 'Carol', '50@lid', NULL, NULL), (51, 'Carol', '50@lid', NULL, NULL),
		(52, 'Dan', '52@lid', NULL, NULL), (53, 'Daniel', '52@lid', NULL, NULL),
		(54, '', '54@lid', NULL, NULL), (55, NULL, '54@lid', NULL, NULL)`)
	require.NoError(t, err)
	require.NoError(t, db.Close())
	s, err := Open(dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })

	for jid, want := range map[string]string{
		"123@lid":                     nameBob, // by private ID
		"447700900123@s.whatsapp.net": nameBob, // by phone JID
		"50@lid":                      "Carol", // saved twice under one name
		"52@lid":                      "",      // two names: neither is known to be the one shown
		"54@lid":                      "",
		"nobody@lid":                  "",
	} {
		got, err := s.SavedName(context.Background(), jid)
		require.NoError(t, err)
		require.Equal(t, want, got, jid)
	}
}
