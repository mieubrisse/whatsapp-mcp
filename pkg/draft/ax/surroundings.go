//go:build darwin

package ax

/*
#include "ax_darwin.h"
*/
import "C"

import (
	"errors"
	"unsafe"
)

// Surroundings reads what is around the message box and the state of
// WhatsApp's window, changing nothing, for the log line written when the send
// button is not found. It reads no label, title or value. A read that fails
// leaves its part empty or unknown and is named in Err, so one failure does
// not hide the rest.
func (a *App) Surroundings() Surroundings {
	s := Surroundings{PID: int(a.pid), BoxFocused: FlagUnknown}
	w, err := a.window()
	if err != nil {
		s.Err = err
		return s
	}
	defer C.wa_release(w)

	var info C.wa_window_info
	stateErr := toError(C.wa_window_state(a.ref, w, &info))
	s.Windows = int(info.windows)
	s.Hidden, s.Minimized = Flag(info.hidden), Flag(info.minimized)
	s.FullScreen, s.Main, s.Focused = Flag(info.full_screen), Flag(info.main), Flag(info.focused)

	box, boxErr := a.find(idComposer)
	if boxErr == nil {
		focused := C.int(C.WA_FLAG_UNKNOWN)
		boxErr = toError(C.wa_box_focused(box, &focused))
		s.BoxFocused = Flag(focused)
		C.wa_release(box)
	}

	var items *C.wa_near_item
	var n C.long
	var cut C.bool
	nearErr := toError(C.wa_near_composer(w, &items, &n, &cut)) //nolint:gocritic // cgo pointer-check false positive
	defer C.wa_free_near(items, n)
	s.NearCut = bool(cut)
	for _, it := range unsafe.Slice(items, int(n)) {
		s.Near = append(s.Near, nearLabel(int(it.up), C.GoString(it.role), C.GoString(it.identifier)))
	}
	s.Err = errors.Join(stateErr, boxErr, nearErr)
	return s
}
