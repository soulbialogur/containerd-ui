package ui

import "testing"

func TestAppendLogLinesSkipsBlankEntriesAndTrimsToTail(t *testing.T) {
	got, changed := appendLogLines("first\r\n", []string{"", "\r\n", "second\r\nthird"}, 2)
	if !changed {
		t.Fatal("appendLogLines() changed = false, want true")
	}
	if got != "second\nthird" {
		t.Fatalf("appendLogLines() = %q, want %q", got, "second\nthird")
	}
}

func TestAppendLogLinesDoesNotChangeLogsForBlankRefreshOutput(t *testing.T) {
	got, changed := appendLogLines("existing\n", []string{"", " \t", "\r\n"}, 100)
	if changed {
		t.Fatal("appendLogLines() changed = true for empty refresh output")
	}
	if got != "existing" {
		t.Fatalf("appendLogLines() = %q, want %q", got, "existing")
	}
}

func TestSanitizeLogTextRemovesInvalidAndControlCharacters(t *testing.T) {
	raw := string([]byte{'a', 0xff, 'b', 0, 1, '\n', 'c'})
	if got, want := sanitizeLogText(raw), "ab\nc"; got != want {
		t.Fatalf("sanitizeLogText() = %q, want %q", got, want)
	}
	if got, want := sanitizeLogText("a\uFFFD b"), "a b"; got != want {
		t.Fatalf("sanitizeLogText() kept a replacement character: got %q, want %q", got, want)
	}
}
