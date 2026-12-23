package wsl

import (
	"encoding/json"
	"testing"
)

func TestNormalizeCloseWSLMode(t *testing.T) {
	tests := []struct {
		mode string
		want string
	}{
		{mode: CloseWSLModeShutdown, want: CloseWSLModeShutdown},
		{mode: CloseWSLModeKeep, want: CloseWSLModeKeep},
		{mode: CloseWSLModeAsk, want: CloseWSLModeAsk},
		{mode: "invalid", want: CloseWSLModeAsk},
		{mode: "", want: CloseWSLModeAsk},
	}

	for _, tt := range tests {
		if got := NormalizeCloseWSLMode(tt.mode); got != tt.want {
			t.Errorf("NormalizeCloseWSLMode(%q) = %q, want %q", tt.mode, got, tt.want)
		}
	}
}

func TestAppConfigPersistsCloseWSLMode(t *testing.T) {
	config := DefaultConfig()
	config.CloseWSLMode = CloseWSLModeKeep

	data, err := json.Marshal(config)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}

	var loaded AppConfig
	if err := json.Unmarshal(data, &loaded); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	if loaded.CloseWSLMode != CloseWSLModeKeep {
		t.Fatalf("CloseWSLMode = %q, want %q", loaded.CloseWSLMode, CloseWSLModeKeep)
	}
}
