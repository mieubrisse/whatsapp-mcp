package draft

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"go.uber.org/zap"

	"github.com/swade1987/whatsapp-mcp/pkg/store"
)

// Switching away from text in the open chat's box.
//
// The user may leave text in the box of the chat open in WhatsApp, and a
// message may be for another chat. WhatsApp keeps text left in a chat's box
// as that chat's saved draft (ZSAVEDINPUT), so switching away need not lose
// it. The server does not take that on trust: it switches away only when the
// open chat's saved draft already holds exactly the text in its box, on two
// reads savedDraftRecheck apart, so the text is saved before anything moves.
// It then opens the message's chat by its row, never by link, and afterwards
// reads the saved draft of the chat it left once more. If that read differs,
// a switch changed a saved draft, and the server never switches away from
// typed text again until it restarts.

// leftDraft is text in the box of the chat open in WhatsApp, another chat
// than the message's, that WhatsApp has already saved as that chat's draft.
type leftDraft struct {
	chatID int64
	text   string
}

// leaveSwitch says whether sends may switch away from saved text. It starts
// on, and is turned off for good by the first switch that leaves the saved
// draft of the chat left behind changed.
type leaveSwitch struct {
	off atomic.Bool
}

func newLeaveSwitch() *leaveSwitch { return &leaveSwitch{} }

// allowed reports whether a send may switch away from saved text.
func (l *leaveSwitch) allowed() bool { return l != nil && !l.off.Load() }

// savedAsDraft returns what is left behind when the open chat, titled title,
// has text in its box that WhatsApp has already saved, exactly, as that
// chat's draft on two reads that agree. Otherwise it returns nil and why, in
// words with no chat name or text.
func (s *Sender) savedAsDraft(ctx context.Context, title, box string) (*leftDraft, string, error) {
	if !s.env.leaving.allowed() {
		return nil, "switching away from text in a message box is off, because an earlier switch changed a chat's saved " +
			"draft; restart the server to turn it back on", nil
	}
	name := normalize(title)
	found, err := s.chats.FindChats(ctx, name)
	if err != nil {
		return nil, "", fmt.Errorf("look up the open chat: %w", err)
	}
	var open []store.Chat
	for _, c := range found {
		if normalize(c.Name) == name {
			open = append(open, c)
		}
	}
	if len(open) != 1 {
		return nil, "the open chat could not be told apart by its title", nil
	}
	first, ferr := s.chats.SavedDraft(ctx, open[0].ID)
	if err := sleep(ctx, s.env.savedRecheck()); err != nil {
		return nil, "", err
	}
	saved, serr := s.chats.SavedDraft(ctx, open[0].ID)
	if ferr != nil || serr != nil || first != box || saved != box {
		return nil, "WhatsApp has not saved it as that chat's draft", nil
	}
	return &leftDraft{chatID: open[0].ID, text: box}, "", nil
}

// leaveByRow opens chat by pressing its row, leaving left's text behind in the
// open chat's box. The box must still hold exactly that text, read just
// before. A chat whose row cannot be found waits, as it would have with the
// text in the box, rather than being opened by link.
func (s *Sender) leaveByRow(ctx context.Context, ui UI, chat *store.Chat, left *leftDraft) error {
	if box, err := ui.ComposerValue(); err != nil || box != left.text {
		return mark(ErrBoxHasText, errors.New("the message box of the chat open in WhatsApp changed while sending; it was "+
			"left as is, and every message waits until it holds still"))
	}
	err := s.openByRow(ctx, ui, chat)
	if errors.Is(err, ErrCannotSend) && !chat.Archived {
		if _, perr := s.chats.PhoneNumber(ctx, chat.ID); perr == nil {
			return mark(ErrBoxHasText, fmt.Errorf("the message box of the chat open in WhatsApp has text, and chat %q "+
				"can be opened without the risk of losing it only from its row, which was not found (%v); every message "+
				"waits until the user sends or clears the text, or opens another chat", chat.Name, err))
		}
	}
	return err
}

// checkLeftBehind reads the saved draft of the chat left behind, once the
// message's chat is open and its box has settled, and logs the result as the
// evidence that switching kept it. If it no longer holds the text, sends
// never switch away from typed text again until the server restarts. The send
// itself goes on: the message's chat is already open.
func (s *Sender) checkLeftBehind(ctx context.Context, left *leftDraft, chatID int64) {
	if left == nil {
		return
	}
	deadline := time.Now().Add(s.env.Timeout)
	for {
		saved, err := s.chats.SavedDraft(ctx, left.chatID)
		if err == nil && saved == left.text {
			zap.L().Info("switched away from a saved draft, which was kept", zap.Int64("left_chat_id", left.chatID),
				zap.Int64("chat_id", chatID), zap.Int("draft_len", len(left.text)))
			return
		}
		if ctx.Err() != nil {
			return // stopping: nothing was learned
		}
		if !time.Now().Before(deadline) {
			s.env.leaving.off.Store(true)
			zap.L().Error("switching away changed the saved draft of the chat left behind; no longer switching away "+
				"from typed text until the server restarts", zap.Int64("left_chat_id", left.chatID),
				zap.Int64("chat_id", chatID), zap.Int("draft_len", len(left.text)), zap.Int("saved_len", len(saved)),
				zap.Bool("unreadable", err != nil))
			return
		}
		_ = sleep(ctx, s.env.PollEvery)
	}
}
