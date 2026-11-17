package ui

import (
	"bytes"
	"strings"
	"testing"
)

// TestSanitizingWriterStripsControlBytes verifies the byte-level filter keeps
// printable text, newline and tab, and drops every other C0 control plus DEL.
func TestSanitizingWriterStripsControlBytes(t *testing.T) {
	var buf bytes.Buffer
	sw := NewSanitizingWriter(&buf)

	in := "a\x1b[31mred\x1b[0m\x07bell\x7fdel\ttab\nline\rCR\x00NUL"
	n, err := sw.Write([]byte(in))
	if err != nil {
		t.Fatalf("Write: %v", err)
	}
	if n != len(in) {
		t.Fatalf("Write returned n=%d, want %d (dropped bytes must still count as consumed)", n, len(in))
	}

	got := buf.String()
	// ESC, BEL, DEL, CR and NUL are stripped; the sequence payload text stays.
	want := "a[31mred[0mbelldel\ttab\nlineCRNUL"
	if got != want {
		t.Fatalf("SanitizingWriter output = %q, want %q", got, want)
	}
}

// TestSanitizingWriterChunkBoundaries pins the streaming property: an escape
// sequence split across two Write calls must not reach the terminal. ESC
// itself is stripped as a byte, so each half loses its introducer and the
// sequence degrades to plain text regardless of where the chunk ends.
func TestSanitizingWriterChunkBoundaries(t *testing.T) {
	var buf bytes.Buffer
	sw := NewSanitizingWriter(&buf)

	chunks := []string{"a\x1b", "[31mhalf-red\x1b", "]0;title\x07", "rest"}
	for _, c := range chunks {
		if _, err := sw.Write([]byte(c)); err != nil {
			t.Fatalf("Write(%q): %v", c, err)
		}
	}

	got := buf.String()
	if strings.ContainsAny(got, "\x1b\x07") {
		t.Fatalf("ESC or BEL survived chunked write: %q", got)
	}
	if !strings.Contains(got, "half-red") || !strings.Contains(got, "rest") {
		t.Fatalf("printable text lost across chunks: %q", got)
	}
}

// TestSanitizingWriterReportsConsumedLength ensures the writer never reports a
// short write when it drops bytes — a short count would make io.Copy retry the
// tail in a loop.
func TestSanitizingWriterReportsConsumedLength(t *testing.T) {
	var buf bytes.Buffer
	sw := NewSanitizingWriter(&buf)

	in := "\x01\x02\x03visible\x1b"
	n, err := sw.Write([]byte(in))
	if err != nil {
		t.Fatalf("Write: %v", err)
	}
	if n != len(in) {
		t.Fatalf("n = %d, want %d", n, len(in))
	}
	if got := buf.String(); got != "visible" {
		t.Fatalf("output = %q, want %q", got, "visible")
	}
}

// TestSanitizingWriterPassthroughCleanData ensures clean data reaches the
// underlying writer untouched (multi-byte UTF-8 included).
func TestSanitizingWriterPassthroughCleanData(t *testing.T) {
	var buf bytes.Buffer
	sw := NewSanitizingWriter(&buf)

	in := "⚠ warning — ünïcode ✓\nsecond\tline"
	n, err := sw.Write([]byte(in))
	if err != nil {
		t.Fatalf("Write: %v", err)
	}
	if n != len(in) {
		t.Fatalf("n = %d, want %d", n, len(in))
	}
	if got := buf.String(); got != in {
		t.Fatalf("output = %q, want unchanged input %q", got, in)
	}
}

// TestSanitizeRemoteKeepsTabsAndNewlines covers the string-level filter used
// at remote-derived print sites: \n and \t survive, other controls do not.
func TestSanitizeRemoteKeepsTabsAndNewlines(t *testing.T) {
	in := "name\x1b]0;pwned\x07desc\there\nline2\x7f"
	got := SanitizeRemote(in)
	if strings.ContainsAny(got, "\x1b\x07\x7f") {
		t.Fatalf("control bytes survived SanitizeRemote: %q", got)
	}
	if !strings.Contains(got, "\there\nline2") {
		t.Fatalf("tab/newline lost: %q", got)
	}
	if !strings.Contains(got, "name]0;pwneddesc") {
		t.Fatalf("printable text unexpectedly removed: %q", got)
	}
}
