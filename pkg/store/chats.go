package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ChatType classifies a chat.
type ChatType string

// Chat types, from ZWACHATSESSION.ZSESSIONTYPE.
const (
	TypeDirect    ChatType = "direct"
	TypeGroup     ChatType = "group"
	TypeBroadcast ChatType = "broadcast"
	TypeStatus    ChatType = "status"
)

const defaultListLimit = 50

// Chat is one WhatsApp conversation, identified by its ZWACHATSESSION.Z_PK.
type Chat struct {
	ID          int64
	Name        string
	JID         string
	Type        ChatType
	Archived    bool
	Unread      int
	LastMessage string
	LastTime    time.Time
	Pinned      bool
}

// ChatFilter narrows ListChats. A zero Limit means 50.
type ChatFilter struct {
	Limit           int
	IncludeArchived bool
	Name            string
}

// pinnedAfter is the Apple-epoch second count for the year 3000. WhatsApp stores a pinned chat's
// ZLASTMESSAGEDATE far in the future (measured: years 8026 and 9026) so pinned chats sort first in
// WhatsApp. That is why chatOrder does not use it.
const pinnedAfter = 32503680000 - appleEpochOffset

// chatSelect takes the last message's time, text and kind from the message ZLASTMESSAGE points at,
// never from ZLASTMESSAGEDATE (unreliable for pinned chats) or ZLASTMESSAGETEXT (sometimes a protobuf blob).
const chatSelect = `SELECT Z_PK, COALESCE(ZPARTNERNAME, ''), COALESCE(ZCONTACTJID, ''), COALESCE(ZSESSIONTYPE, 0),
	COALESCE(ZARCHIVED, 0), COALESCE(ZUNREADCOUNT, 0), ZLASTMESSAGEDATE,
	(SELECT m.ZMESSAGEDATE FROM ZWAMESSAGE m WHERE m.Z_PK = ZWACHATSESSION.ZLASTMESSAGE),
	(SELECT m.ZTEXT FROM ZWAMESSAGE m WHERE m.Z_PK = ZWACHATSESSION.ZLASTMESSAGE),
	(SELECT m.ZMESSAGETYPE FROM ZWAMESSAGE m WHERE m.Z_PK = ZWACHATSESSION.ZLASTMESSAGE)
	FROM ZWACHATSESSION`

// chatSortTime is the time scanChat reports as a chat's LastTime: the time of the message ZLASTMESSAGE
// points at, else ZLASTMESSAGEDATE unless that is a pinned chat's far-future date, else NULL.
var chatSortTime = fmt.Sprintf(`COALESCE(
	(SELECT m.ZMESSAGEDATE FROM ZWAMESSAGE m WHERE m.Z_PK = ZWACHATSESSION.ZLASTMESSAGE),
	CASE WHEN ZLASTMESSAGEDATE <= %d THEN ZLASTMESSAGEDATE END)`, int64(pinnedAfter))

// chatOrder is newest first by chatSortTime, so the list is in the order of the times it shows. It does
// not use ZLASTMESSAGEDATE alone, which WhatsApp sets far in the future for a pinned chat so that it
// sorts first in its own list. A chat with no time comes after every chat that has one, then higher
// Z_PK first, so equal times keep a stable order.
var chatOrder = "ORDER BY " + chatSortTime + " IS NULL, " + chatSortTime + " DESC, Z_PK DESC"

// listedOnly keeps the sessions WhatsApp's own chat list shows. Status sessions (ZSESSIONTYPE 3,
// one per contact who posts status updates, JID <id>@status or <id>@lid.status) and broadcasts
// (ZSESSIONTYPE 2: status@broadcast and broadcast lists, JID <id>@broadcast) never appear there,
// and status sessions carry the contact's name, so listing or matching them would show chats
// the user cannot see and make real names look shared. Measured on a real store, 2026-12-08:
// types 0, 1 and 4 are chats; type 2 is status@broadcast only; type 3 is six status sessions.
const listedOnly = "COALESCE(ZSESSIONTYPE, 0) NOT IN (2, 3)"

// Listed reports whether WhatsApp's chat list shows chats of this type.
func (t ChatType) Listed() bool { return t != TypeStatus && t != TypeBroadcast }

func chatType(sessionType int) ChatType {
	switch sessionType {
	case 1, 4:
		return TypeGroup
	case 2:
		return TypeBroadcast
	case 3:
		return TypeStatus
	default:
		return TypeDirect
	}
}

func appleTime(secs sql.NullFloat64) time.Time {
	if !secs.Valid {
		return time.Time{}
	}
	whole := int64(secs.Float64)
	nanos := int64((secs.Float64 - float64(whole)) * 1e9)
	return time.Unix(whole+appleEpochOffset, nanos).UTC()
}

func toApple(t time.Time) float64 {
	return float64(t.Unix()-appleEpochOffset) + float64(t.Nanosecond())/1e9
}

type scanner interface{ Scan(dest ...any) error }

func scanChat(r scanner) (Chat, error) {
	var (
		c        Chat
		sessType int
		archived int
		sortDate sql.NullFloat64
		lastDate sql.NullFloat64
		lastText sql.NullString
		lastType sql.NullInt64
	)
	if err := r.Scan(&c.ID, &c.Name, &c.JID, &sessType, &archived, &c.Unread, &sortDate, &lastDate, &lastText, &lastType); err != nil {
		return Chat{}, err
	}
	c.Type = chatType(sessType)
	c.Archived = archived != 0
	c.Pinned = sortDate.Valid && sortDate.Float64 > pinnedAfter
	c.LastTime = appleTime(lastDate)
	if lastDate.Valid || lastType.Valid {
		c.LastMessage = lastMessageText(lastText.String, int(lastType.Int64))
	}
	if !lastDate.Valid && !c.Pinned {
		c.LastTime = appleTime(sortDate)
	}
	return c, nil
}

// lastMessageText is the message text, or a placeholder by kind when it has none.
func lastMessageText(text string, messageType int) string {
	if text != "" {
		return Truncate(text)
	}
	if kind(messageType) == KindVoice {
		return "[voice note]"
	}
	if kind(messageType) == KindMedia {
		return "[media]"
	}
	return ""
}

func (s *Store) queryChats(ctx context.Context, where, order string, args ...any) ([]Chat, error) {
	rows, err := s.chat.QueryContext(ctx, chatSelect+" "+where+" "+order, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var chats []Chat
	for rows.Next() {
		c, err := scanChat(rows)
		if err != nil {
			return nil, err
		}
		chats = append(chats, c)
	}
	return chats, rows.Err()
}

// ListChats returns the chats WhatsApp's chat list shows, newest last message first. A pinned chat
// is ordered by its last message like any other and reports Pinned.
func (s *Store) ListChats(ctx context.Context, f ChatFilter) ([]Chat, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = defaultListLimit
	}
	conds := []string{listedOnly}
	var args []any
	if !f.IncludeArchived {
		conds = append(conds, "COALESCE(ZARCHIVED, 0) = 0")
	}
	if f.Name != "" {
		conds = append(conds, `ZPARTNERNAME LIKE ? ESCAPE '\'`)
		args = append(args, likePattern(f.Name))
	}
	args = append(args, limit)
	return s.queryChats(ctx, "WHERE "+strings.Join(conds, " AND "),
		chatOrder+" LIMIT ?", args...)
}

// Chat returns one chat by ID, or ErrNotFound. Unlike ListChats and FindChats it also returns
// status sessions and broadcasts, so an explicit ID can still read them.
func (s *Store) Chat(ctx context.Context, id int64) (Chat, error) {
	c, err := scanChat(s.chat.QueryRowContext(ctx, chatSelect+" WHERE Z_PK = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return Chat{}, ErrNotFound
	}
	return c, err
}

// FindChats returns the listed chats (see ListChats) whose name contains nameOrNumber, or whose
// phone number contains its digits (when it has at least five). Archived chats are included.
func (s *Store) FindChats(ctx context.Context, nameOrNumber string) ([]Chat, error) {
	where := `ZPARTNERNAME LIKE ? ESCAPE '\'`
	args := []any{likePattern(nameOrNumber)}

	if digits := onlyDigits(nameOrNumber); len(digits) >= 5 {
		where += ` OR ZCONTACTJID LIKE ? ESCAPE '\'`
		args = append(args, likePattern(digits))

		lids, err := s.lidsForNumber(ctx, digits)
		if err != nil {
			return nil, err
		}
		for _, lid := range lids {
			where += " OR ZCONTACTJID = ?"
			args = append(args, lid)
		}
	}
	return s.queryChats(ctx, "WHERE "+listedOnly+" AND ("+where+")", chatOrder, args...)
}

// lidsForNumber returns the private IDs of address-book contacts whose phone number contains digits.
// The match is made in Go because the stored numbers carry spaces and a leading plus.
func (s *Store) lidsForNumber(ctx context.Context, digits string) ([]string, error) {
	rows, err := s.contacts.QueryContext(ctx,
		`SELECT ZLID, COALESCE(ZPHONENUMBER, '') FROM ZWAADDRESSBOOKCONTACT WHERE ZLID IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var lids []string
	for rows.Next() {
		var lid, phone string
		if err := rows.Scan(&lid, &phone); err != nil {
			return nil, err
		}
		if strings.Contains(onlyDigits(phone), digits) {
			lids = append(lids, lid)
		}
	}
	return lids, rows.Err()
}
