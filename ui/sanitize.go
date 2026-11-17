package ui

import (
	"io"
	"strings"
)

// SanitizeRemote strips terminal control sequences from remote-derived text
// (AUR RPC fields, manifest names/descriptions) before it is printed.
// Escape sequences in untrusted output can rewrite the screen or window
// title, forge prompt lines, or overwrite the clipboard (OSC 52) on
// supporting terminals, so every control byte is removed while printable
// text, tabs and newlines pass through untouched.
func SanitizeRemote(s string) string {
	if !strings.ContainsFunc(s, isControlByte) {
		return s
	}
	return strings.Map(func(r rune) rune {
		if isControlByte(r) {
			return -1
		}
		return r
	}, s)
}

// isControlByte reports whether r is a C0 control (including ESC), DEL, or a
// C1 control in the 0x80–0x9f range. Tab and newline are preserved.
func isControlByte(r rune) bool {
	switch {
	case r == '\n' || r == '\t':
		return false
	case r < 0x20:
		return true
	case r == 0x7f:
		return true
	case r >= 0x80 && r <= 0x9f:
		return true
	}
	return false
}

// SanitizingWriter is an io.Writer that drops control bytes from the stream
// before they reach the underlying writer. It is meant for piping hostile
// subprocess output — e.g. `git diff` over a PKGBUILD fetched from the AUR —
// to the terminal without letting escape sequences rewrite the screen.
//
// Filtering is byte-level and stateless, so it is chunk-boundary safe by
// construction. ESC (0x1b) itself is stripped, which neutralises CSI/OSC
// escape sequences even when a sequence straddles two Write calls: each half
// loses its introducer byte and the remainder degrades to plain text.
// Newline and tab pass through so diff formatting survives; valid UTF-8
// multi-byte text is unaffected because only ASCII C0 controls and DEL are
// removed.
type SanitizingWriter struct {
	w io.Writer
}

// NewSanitizingWriter wraps w in a control-byte-filtering writer.
func NewSanitizingWriter(w io.Writer) *SanitizingWriter {
	return &SanitizingWriter{w: w}
}

// Write filters control bytes out of p and forwards the rest to the
// underlying writer. It always reports len(p) as consumed: the dropped
// bytes are gone by design, and reporting less would make callers retry
// the tail in a short-write loop.
func (sw *SanitizingWriter) Write(p []byte) (int, error) {
	if !containsRawControlByte(p) {
		return sw.w.Write(p)
	}
	clean := make([]byte, 0, len(p))
	for _, b := range p {
		if isRawControlByte(b) {
			continue
		}
		clean = append(clean, b)
	}
	if _, err := sw.w.Write(clean); err != nil {
		return len(p), err
	}
	return len(p), nil
}

// isRawControlByte reports whether b is a C0 control (except newline and
// tab) or DEL. C1 bytes (0x80–0x9f) are deliberately kept: at byte level
// they also occur as continuation bytes inside multi-byte UTF-8 sequences,
// so stripping them would corrupt valid text.
func isRawControlByte(b byte) bool {
	return (b < 0x20 && b != '\n' && b != '\t') || b == 0x7f
}

// containsRawControlByte reports whether p contains any byte that
// isRawControlByte would drop.
func containsRawControlByte(p []byte) bool {
	for _, b := range p {
		if isRawControlByte(b) {
			return true
		}
	}
	return false
}
