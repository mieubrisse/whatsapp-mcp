//go:build darwin

package ax

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestNearLabel: an identifier shaped like a developer's, or made of words for a message bar's parts,
// is logged; a plain name, a phone number, a chat's address and text are withheld.
func TestNearLabel(t *testing.T) {
	for id, want := range map[string]string{
		"ChatBar_SendButton":          "ChatBar_SendButton",
		"BackButton":                  "BackButton",
		"WDSNavigationBar":            "WDSNavigationBar",
		"cell_12":                     "cell_12",
		"mic.fill":                    "mic.fill",
		"arrow.up.circle.fill":        "arrow.up.circle.fill",
		"voice-button":                "voice-button",
		"Compose":                     "Compose",
		"mic.alice":                   withheld,
		"alice.example":               withheld,
		"._":                          withheld,
		"":                            missing,
		"Alice":                       withheld,
		"alice":                       withheld,
		"Alice Example":               withheld,
		"Zoë_Example":                 withheld,
		"447700900001":                withheld,
		"chat_447700900001":           withheld,
		"447700900001@s.whatsapp.net": withheld,
		"see you at 8":                withheld,
		"Dinner at McDonalds":         withheld,
		"McDonalds.example":           withheld,
		"McDonalds-example":           withheld,
		"line_one\nline_two":          withheld,
	} {
		assert.Equal(t, "2 AXButton "+want, nearLabel(2, "AXButton", id), "%q", id)
	}
	assert.Equal(t, "1 (none) (none)", nearLabel(1, "", ""))
	assert.Equal(t, "1 (withheld) BackButton", nearLabel(1, "Alice Example", "BackButton"))
}

func TestFlagString(t *testing.T) {
	assert.Equal(t, "yes", FlagYes.String())
	assert.Equal(t, "no", FlagNo.String())
	assert.Equal(t, "unknown", FlagUnknown.String())
}
