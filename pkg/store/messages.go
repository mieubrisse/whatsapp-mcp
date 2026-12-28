package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

const (
	defaultMessageLimit = 50
	maxTextRunes        = 4000
	truncatedSuffix     = " [truncated]"

	typeText  = 0
	typeVoice = 3
	typeLink  = 7 // text containing a link, with its preview; always has text
)

// Message kinds.
const (
	KindText  = "text"
	KindVoice = "voice"
	KindMedia = "media"
)

// Message is one WhatsApp message.
type Message struct {
	ID          int64
	ChatID      int64
	FromMe      bool
	Sender      string
	Time        time.Time
	Text        string
	Kind        string // KindText, KindVoice or KindMedia
	MediaPath   string // absolute path, "" if the message has no media
	MediaOnDisk bool
}

// MessageQuery selects messages from one chat. A zero Limit means 50; zero Before and After are unbounded.
type MessageQuery struct {
	Limit         int
	Before, After time.Time
}

// senderCols selects what a message's sender is resolved from (see senderParts), in that order.
// ZWAMESSAGE.ZPUSHNAME is not used: WhatsApp stores encoded data there, not a name.
const senderCols = `COALESCE(gm.ZCONTACTNAME, ''), COALESCE(pn.ZPUSHNAME, ''), COALESCE(gm.ZMEMBERJID, m.ZFROMJID, '')`

// senderParts is what senderCols selects: the group member's contact name, the profile push name,
// and the sender's JID, which in a group is the member's.
type senderParts struct {
	contactName, pushName, jid string
}

func (p *senderParts) dest() []any { return []any{&p.contactName, &p.pushName, &p.jid} }

// messageFrom joins a message to its chat, group member, push name and media item. The push name is
// looked up by the group member's JID when there is one, because a group message's ZFROMJID is the
// group's JID.
const messageFrom = `FROM ZWAMESSAGE m
	JOIN ZWACHATSESSION c ON c.Z_PK = m.ZCHATSESSION
	LEFT JOIN ZWAGROUPMEMBER gm ON gm.Z_PK = m.ZGROUPMEMBER
	LEFT JOIN ZWAPROFILEPUSHNAME pn ON pn.ZJID = COALESCE(gm.ZMEMBERJID, m.ZFROMJID)
	LEFT JOIN ZWAMEDIAITEM mi ON mi.Z_PK = m.ZMEDIAITEM`

const messageSelect = `SELECT m.Z_PK, m.ZCHATSESSION, COALESCE(m.ZISFROMME, 0), m.ZMESSAGEDATE, COALESCE(m.ZTEXT, ''),
	COALESCE(m.ZMESSAGETYPE, 0), COALESCE(mi.ZMEDIALOCALPATH, ''), COALESCE(c.ZSESSIONTYPE, 0),
	COALESCE(c.ZPARTNERNAME, ''),
	` + senderCols + `
	` + messageFrom

// Messages returns the newest q.Limit messages of a chat within the range, oldest first.
func (s *Store) Messages(ctx context.Context, chatID int64, q MessageQuery) ([]Message, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = defaultMessageLimit
	}
	where := " WHERE m.ZCHATSESSION = ?"
	args := []any{chatID}
	if !q.After.IsZero() {
		where += " AND m.ZMESSAGEDATE > ?"
		args = append(args, toApple(q.After))
	}
	if !q.Before.IsZero() {
		where += " AND m.ZMESSAGEDATE < ?"
		args = append(args, toApple(q.Before))
	}
	args = append(args, limit)
	msgs, err := s.queryMessages(ctx, where+" ORDER BY m.ZMESSAGEDATE DESC, m.Z_PK DESC LIMIT ?", args...)
	if err != nil {
		return nil, err
	}
	for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
		msgs[i], msgs[j] = msgs[j], msgs[i]
	}
	return msgs, nil
}

// Search returns messages whose text contains text (case-insensitive), newest first.
// chatID 0 searches every chat.
func (s *Store) Search(ctx context.Context, text string, chatID int64, limit int) ([]Message, error) {
	if limit <= 0 {
		limit = defaultMessageLimit
	}
	where := ` WHERE m.ZTEXT LIKE ? ESCAPE '\'`
	args := []any{likePattern(text)}
	if chatID != 0 {
		where += " AND m.ZCHATSESSION = ?"
		args = append(args, chatID)
	}
	args = append(args, limit)
	return s.queryMessages(ctx, where+" ORDER BY m.ZMESSAGEDATE DESC, m.Z_PK DESC LIMIT ?", args...)
}

func (s *Store) queryMessages(ctx context.Context, tail string, args ...any) ([]Message, error) {
	rows, err := s.chat.QueryContext(ctx, messageSelect+tail, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	names := s.newSenderNamer()
	var msgs []Message
	for rows.Next() {
		var (
			m               Message
			fromMe, msgType int
			sessType        int
			date            sql.NullFloat64
			rel, chatName   string
			parts           senderParts
		)
		dest := append([]any{&m.ID, &m.ChatID, &fromMe, &date, &m.Text, &msgType, &rel, &sessType, &chatName}, parts.dest()...)
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		m.FromMe = fromMe != 0
		m.Time = appleTime(date)
		m.Text = Truncate(m.Text)
		m.Kind = kind(msgType)
		if m.Sender, err = names.sender(ctx, m.FromMe, chatType(sessType), chatName, parts); err != nil {
			return nil, err
		}
		if rel != "" {
			m.MediaPath = filepath.Join(s.dir, "Message", filepath.FromSlash(rel))
			_, statErr := os.Stat(m.MediaPath)
			m.MediaOnDisk = statErr == nil
		}
		msgs = append(msgs, m)
	}
	return msgs, rows.Err()
}

// senderNamer resolves message senders, remembering address book lookups for the life of one query.
type senderNamer struct {
	contacts *sql.DB
	saved    map[string]string // JID to address book name, "" when the JID is not a saved contact
}

func (s *Store) newSenderNamer() *senderNamer {
	return &senderNamer{contacts: s.contacts, saved: map[string]string{}}
}

// sender names who sent a message: "me", the chat's name in a direct chat, or else the group
// member's contact name, the name the sender is saved under in the address book (as WhatsApp shows
// it), their push name, and finally their JID.
func (n *senderNamer) sender(ctx context.Context, fromMe bool, t ChatType, chatName string, p senderParts) (string, error) {
	switch {
	case fromMe:
		return "me", nil
	case t == TypeDirect && chatName != "":
		return chatName, nil
	case p.contactName != "":
		return p.contactName, nil
	}
	if p.jid != "" {
		name, err := n.savedName(ctx, p.jid)
		if err != nil || name != "" {
			return name, err
		}
	}
	if p.pushName != "" {
		return p.pushName, nil
	}
	return p.jid, nil
}

func (n *senderNamer) savedName(ctx context.Context, jid string) (string, error) {
	if name, ok := n.saved[jid]; ok {
		return name, nil
	}
	var name sql.NullString
	err := n.contacts.QueryRowContext(ctx,
		`SELECT ZFULLNAME FROM ZWAADDRESSBOOKCONTACT WHERE (ZLID = ? OR ZWHATSAPPID = ?) AND ZFULLNAME <> '' LIMIT 1`,
		jid, jid).Scan(&name)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	n.saved[jid] = name.String
	return name.String, nil
}

func kind(messageType int) string {
	switch messageType {
	case typeText, typeLink:
		return KindText
	case typeVoice:
		return KindVoice
	default:
		return KindMedia
	}
}

// Truncate caps untrusted text at 4,000 characters, marking a cut with " [truncated]".
func Truncate(text string) string {
	runes := []rune(text)
	if len(runes) <= maxTextRunes {
		return text
	}
	return string(runes[:maxTextRunes]) + truncatedSuffix
}

func draftText(raw string) string {
	var d struct {
		Text string `json:"text"`
	}
	if json.Unmarshal([]byte(raw), &d) != nil {
		return ""
	}
	return d.Text
}

// LatestMessageID returns the highest message ID (ZWAMESSAGE.Z_PK) in a chat, or 0 if it has none.
// The draft queue records it when it places a draft, to find the messages sent after.
func (s *Store) LatestMessageID(ctx context.Context, chatID int64) (int64, error) {
	var id sql.NullInt64
	err := s.chat.QueryRowContext(ctx, `SELECT MAX(Z_PK) FROM ZWAMESSAGE WHERE ZCHATSESSION = ?`, chatID).Scan(&id)
	if err != nil {
		return 0, err
	}
	return id.Int64, nil
}

// OutgoingTexts returns the full, untruncated text of every message the user sent in a chat with an
// ID above afterID, oldest first. It is for comparing with a draft's text, never for tool output.
func (s *Store) OutgoingTexts(ctx context.Context, chatID, afterID int64) ([]string, error) {
	rows, err := s.chat.QueryContext(ctx, `SELECT COALESCE(ZTEXT, '') FROM ZWAMESSAGE
		WHERE ZCHATSESSION = ? AND Z_PK > ? AND COALESCE(ZISFROMME, 0) <> 0 ORDER BY Z_PK`, chatID, afterID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var texts []string
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			return nil, err
		}
		texts = append(texts, text)
	}
	return texts, rows.Err()
}

// NewestMessageTime returns the time of the newest message in any chat WhatsApp's chat list shows,
// archived chats included, or the zero time if there is none. Status updates and broadcasts do not
// count: one that arrived later would make the copy look newer than any chat in it.
func (s *Store) NewestMessageTime(ctx context.Context) (time.Time, error) {
	var date sql.NullFloat64
	err := s.chat.QueryRowContext(ctx, `SELECT MAX(ZMESSAGEDATE) FROM ZWAMESSAGE
		WHERE ZCHATSESSION IN (SELECT Z_PK FROM ZWACHATSESSION WHERE `+listedOnly+`)`).Scan(&date)
	if err != nil {
		return time.Time{}, err
	}
	return appleTime(date), nil
}
