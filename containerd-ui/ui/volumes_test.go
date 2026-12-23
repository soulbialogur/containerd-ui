package ui

import (
	"containerd-ui/wsl"
	"testing"
)

func TestVolumeDisplaySizeShowsZeroForBindMounts(t *testing.T) {
	for _, test := range []struct {
		name   string
		volume wsl.Volume
	}{
		{name: "explicit bind flag", volume: wsl.Volume{IsBindMount: true}},
		{name: "bind type", volume: wsl.Volume{Type: "bind"}},
		{name: "bind driver", volume: wsl.Volume{Driver: "bind"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := volumeDisplaySize(test.volume, "")
			if got != "0" {
				t.Fatalf("volumeDisplaySize() = %q, want 0", got)
			}
		})
	}
}

func TestVolumeDisplaySizeKeepsMeasuredAndUnknownNamedVolumeStates(t *testing.T) {
	volume := wsl.Volume{Name: "named-data", Type: "local"}
	if got := volumeDisplaySize(volume, "64.1M"); got != "64.1M" {
		t.Fatalf("measured size = %q, want 64.1M", got)
	}
	if got := volumeDisplaySize(volume, ""); got != "—" {
		t.Fatalf("unknown named volume size = %q, want em dash", got)
	}
}

func TestTruncateVolumeTextPreservesUTF8(t *testing.T) {
	tests := []struct {
		name       string
		text       string
		maxRunes   int
		keepSuffix bool
		want       string
	}{
		{
			name:     "name keeps prefix",
			text:     "длинное-имя-тома-контейнера",
			maxRunes: 12,
			want:     "длинное-и...",
		},
		{
			name:       "mountpoint keeps suffix",
			text:       "/mnt/c/Users/Пользователь/OneDrive/Рабочий стол/ai-chatbot-website",
			maxRunes:   35,
			keepSuffix: true,
			want:       ".../Рабочий стол/ai-chatbot-website",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := truncateVolumeText(test.text, test.maxRunes, test.keepSuffix); got != test.want {
				t.Errorf("truncateVolumeText() = %q, want %q", got, test.want)
			}
		})
	}
}
