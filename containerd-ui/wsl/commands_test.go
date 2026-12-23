package wsl

import (
	"errors"
	"strings"
	"testing"
)

func TestWithCommandOutputAddsDetailsAndPreservesCause(t *testing.T) {
	cause := errors.New("exit status 1")
	err := withCommandOutput(cause, "wsl: diagnostic noise\npackage not found")

	if !errors.Is(err, cause) {
		t.Fatalf("withCommandOutput() error = %v, want to preserve cause %v", err, cause)
	}
	if !strings.Contains(err.Error(), "package not found") {
		t.Fatalf("withCommandOutput() error = %q, want command output details", err)
	}
	if strings.Contains(err.Error(), "diagnostic noise") {
		t.Fatalf("withCommandOutput() error = %q, want WSL diagnostics filtered", err)
	}
}

func TestWithCommandOutputLeavesEmptyDetailsUnchanged(t *testing.T) {
	cause := errors.New("exit status 1")
	err := withCommandOutput(cause, " \n ")

	if err != cause {
		t.Fatalf("withCommandOutput() error = %v, want original error %v", err, cause)
	}
}

func TestWithCommandOutputBoundsDetails(t *testing.T) {
	cause := errors.New("exit status 1")
	err := withCommandOutput(cause, strings.Repeat("x", 5000))

	if len([]rune(err.Error())) > 4200 {
		t.Fatalf("withCommandOutput() error has %d runes, want at most 4200", len([]rune(err.Error())))
	}
	if !strings.Contains(err.Error(), "[...truncated...]") {
		t.Fatalf("withCommandOutput() error = %q, want truncation marker", err)
	}
}
