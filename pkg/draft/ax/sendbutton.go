//go:build darwin

package ax

/*
#include "ax_darwin.h"
*/
import "C"

import "fmt"

// SendButton is what a read of WhatsApp's send button found, without
// pressing it: how many elements carry its identifier, whether the search of
// the window stopped at its element limit, and whether the first such element
// is a button that offers AXPress.
type SendButton struct {
	Matches   int
	Truncated bool
	IsButton  bool
	Pressable bool
}

// Ready reports whether PressSend would press: exactly one element, the
// whole window searched, and a pressable button.
func (b *SendButton) Ready() bool {
	return b.Matches == 1 && !b.Truncated && b.IsButton && b.Pressable
}

// String describes what was found in words, for a failure reason. It holds
// no text from WhatsApp.
func (b *SendButton) String() string {
	switch {
	case b.Truncated:
		return "the search of WhatsApp's window stopped at its element limit before it could tell"
	case b.Matches == 0:
		return "no element in WhatsApp's window carries the send button's identifier"
	case b.Matches > 1:
		return fmt.Sprintf("%d elements in WhatsApp's window carry the send button's identifier", b.Matches)
	case !b.IsButton:
		return "the element with the send button's identifier is not a button"
	case !b.Pressable:
		return "the send button does not offer the press action"
	}
	return "the send button is there, as one pressable button"
}

// SendButtonState reads what PressSend would find, pressing nothing (see
// wa_send_button_state).
func (a *App) SendButtonState() (SendButton, error) {
	w, err := a.window()
	if err != nil {
		return SendButton{}, err
	}
	defer C.wa_release(w)
	var matches, truncated, isButton, pressable C.int
	err = toError(C.wa_send_button_state(w, &matches, &truncated, &isButton, &pressable))
	if err != nil {
		return SendButton{}, err
	}
	return SendButton{Matches: int(matches), Truncated: truncated != 0, IsButton: isButton != 0, Pressable: pressable != 0}, nil
}
