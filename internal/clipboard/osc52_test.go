package clipboard

import (
	"encoding/base64"
	"strings"
	"testing"
)

// decode pulls the text back out of a bare (non-tmux) OSC 52 sequence.
func decode(t *testing.T, seq string) string {
	t.Helper()
	body, ok := strings.CutPrefix(seq, "\x1b]52;c;")
	if !ok {
		t.Fatalf("missing OSC 52 prefix in %q", seq)
	}
	body, ok = strings.CutSuffix(body, "\x07")
	if !ok {
		t.Fatalf("missing BEL terminator in %q", seq)
	}
	raw, err := base64.StdEncoding.DecodeString(body)
	if err != nil {
		t.Fatalf("payload is not valid base64: %v", err)
	}
	return string(raw)
}

func TestCopyTo_encodesPayload(t *testing.T) {
	var b strings.Builder
	sent, truncated, err := copyTo(&b, "hello\nworld", false)
	if err != nil {
		t.Fatalf("copyTo: %v", err)
	}
	if truncated {
		t.Error("short text should not be truncated")
	}
	if sent != len("hello\nworld") {
		t.Errorf("sent = %d, want %d", sent, len("hello\nworld"))
	}
	if got := decode(t, b.String()); got != "hello\nworld" {
		t.Errorf("round-trip = %q, want %q", got, "hello\nworld")
	}
}

func TestCopyTo_tmuxPassthrough(t *testing.T) {
	var plain, wrapped strings.Builder
	if _, _, err := copyTo(&plain, "abc", false); err != nil {
		t.Fatalf("copyTo: %v", err)
	}
	if _, _, err := copyTo(&wrapped, "abc", true); err != nil {
		t.Fatalf("copyTo: %v", err)
	}

	got := wrapped.String()
	if !strings.HasPrefix(got, "\x1bPtmux;") {
		t.Errorf("missing tmux DCS prefix: %q", got)
	}
	if !strings.HasSuffix(got, "\x1b\\") {
		t.Errorf("missing DCS terminator: %q", got)
	}
	// Unwrapping must reproduce the bare sequence exactly: strip the DCS
	// envelope, then undo the ESC doubling tmux passthrough requires.
	inner := strings.TrimSuffix(strings.TrimPrefix(got, "\x1bPtmux;"), "\x1b\\")
	if undoubled := strings.ReplaceAll(inner, "\x1b\x1b", "\x1b"); undoubled != plain.String() {
		t.Errorf("unwrapped = %q, want %q", undoubled, plain.String())
	}
}

func TestClamp_keepsTailOnWholeLine(t *testing.T) {
	// Build well past the cap out of identifiable lines.
	var b strings.Builder
	for i := 0; b.Len() < MaxBytes*2; i++ {
		b.WriteString(strings.Repeat("x", 99))
		b.WriteByte('\n')
	}
	b.WriteString("LAST LINE")

	out, sent, truncated := clamp(b.String())
	if !truncated {
		t.Fatal("oversized text should be truncated")
	}
	if sent != len(out) {
		t.Errorf("sent = %d, want %d", sent, len(out))
	}
	if len(out) > MaxBytes {
		t.Errorf("clamped length %d exceeds cap %d", len(out), MaxBytes)
	}
	// The tail is what matters for logs, and the cut must land on a boundary.
	if !strings.HasSuffix(out, "LAST LINE") {
		t.Error("clamp dropped the tail; it should keep the newest output")
	}
	if strings.HasPrefix(out, "x") && !strings.HasPrefix(out, strings.Repeat("x", 99)) {
		t.Error("clamp started mid-line; it should cut at a newline")
	}
}

func TestClamp_shortTextUnchanged(t *testing.T) {
	out, sent, truncated := clamp("tiny")
	if out != "tiny" || sent != 4 || truncated {
		t.Errorf("clamp(tiny) = %q, %d, %v", out, sent, truncated)
	}
}
