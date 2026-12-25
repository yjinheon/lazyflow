// Package clipboard copies text to the user's clipboard using the OSC 52
// terminal escape sequence.
//
// OSC 52 is used rather than shelling out to xclip/wl-copy/pbcopy because it
// works unchanged over SSH: the sequence travels back through the terminal
// connection and lands in the clipboard of the machine the user is sitting at,
// not the one lazyflow runs on. It also keeps the dependency list empty.
//
// The trade-off is that OSC 52 is fire-and-forget. Terminals that disable it
// (a common default) drop the sequence silently, and there is no reply to read.
// Callers therefore must report "sent", never "copied" — see the status message
// in internal/ui/keybindings.go.
package clipboard

import (
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"strings"
)

// MaxBytes caps the payload. Task logs run to megabytes and base64 inflates
// them by ~4/3; many terminals silently discard an oversized OSC string, which
// would look identical to a successful copy. Truncating keeps the common case
// working and lets the UI say so.
const MaxBytes = 64 * 1024

// Copy sends text to the terminal clipboard. It reports how many bytes of text
// were sent and whether the text had to be truncated to fit MaxBytes.
func Copy(text string) (sent int, truncated bool, err error) {
	return copyTo(os.Stdout, text, os.Getenv("TMUX") != "")
}

// copyTo is the testable core: the writer and the tmux decision are injected.
func copyTo(w io.Writer, text string, insideTmux bool) (sent int, truncated bool, err error) {
	payload, sent, truncated := clamp(text)
	seq := "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte(payload)) + "\x07"
	if insideTmux {
		seq = wrapTmux(seq)
	}
	if _, err := io.WriteString(w, seq); err != nil {
		return 0, false, fmt.Errorf("write OSC 52: %w", err)
	}
	return sent, truncated, nil
}

// clamp trims text to MaxBytes, keeping the tail. Logs are read newest-last, so
// the end is the part worth having. The cut is moved forward to the next
// newline so the result never starts mid-line.
func clamp(text string) (out string, sent int, truncated bool) {
	if len(text) <= MaxBytes {
		return text, len(text), false
	}
	out = text[len(text)-MaxBytes:]
	if i := strings.IndexByte(out, '\n'); i >= 0 && i+1 < len(out) {
		out = out[i+1:]
	}
	return out, len(out), true
}

// wrapTmux hides the sequence inside a DCS passthrough so tmux forwards it to
// the outer terminal instead of consuming it. Every ESC in the payload must be
// doubled for tmux to pass it through intact.
//
// This needs "set -g allow-passthrough on" in the user's tmux config.
func wrapTmux(seq string) string {
	return "\x1bPtmux;" + strings.ReplaceAll(seq, "\x1b", "\x1b\x1b") + "\x1b\\"
}
