package draft

import (
	"time"

	"go.uber.org/zap"
	"golang.org/x/sys/unix"
)

// logNoSendButton logs why a try found no send button to press: what the read
// of the button found (extra), how long WhatsApp has been running, the state
// of its window, and the roles and identifiers of the elements around the
// message box. No label, title or value is read for it (see ax.Surroundings). It runs while
// the text is still in the box, so what it reads is what the try saw.
func logNoSendButton(ui UI, chatID int64, extra ...zap.Field) {
	around := ui.Surroundings()
	fields := append([]zap.Field{zap.Int64("chat_id", chatID)}, extra...)
	if up, ok := runningFor(around.PID); ok {
		fields = append(fields, zap.Duration("whatsapp_running_for", up))
	}
	fields = append(fields, zap.Int("windows", around.Windows), zap.Stringer("hidden", around.Hidden),
		zap.Stringer("minimized", around.Minimized), zap.Stringer("full_screen", around.FullScreen),
		zap.Stringer("main_window", around.Main), zap.Stringer("focused", around.Focused),
		zap.Stringer("box_focused", around.BoxFocused), zap.Strings("near_message_box", around.Near), zap.Bool("near_cut_short", around.NearCut))
	if around.Err != nil {
		fields = append(fields, zap.NamedError("read_error", around.Err))
	}
	zap.L().Warn("send button not found", fields...)
}

// runningFor is how long ago process pid started, and whether that could be
// read.
func runningFor(pid int) (time.Duration, bool) {
	if pid <= 0 {
		return 0, false
	}
	p, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return 0, false
	}
	started := p.Proc.P_starttime
	return time.Since(time.Unix(started.Sec, int64(started.Usec)*int64(time.Microsecond))), true
}
