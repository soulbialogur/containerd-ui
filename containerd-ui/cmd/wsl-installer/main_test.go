package main

import (
	"bytes"
	"compress/gzip"
	"os"
	"testing"
	"unicode/utf16"

	"containerd-ui/wsl"
)

func TestDistroExists(t *testing.T) {
	if !distroExists([]string{"Alpine", "Alpine-ContainerdUI"}, "alpine-containerdui") {
		t.Fatal("distroExists should match WSL distro names case-insensitively")
	}
	if distroExists([]string{"Alpine"}, "Alpine-ContainerdUI") {
		t.Fatal("distroExists matched an uninstalled distro")
	}
}

func TestDecodeWSLOutputUTF16LE(t *testing.T) {
	units := utf16.Encode([]rune("\ufeffAlpine\r\nAlpine-ContainerdUI\r\n"))
	raw := []byte{0xff, 0xfe}
	for _, unit := range units {
		raw = append(raw, byte(unit), byte(unit>>8))
	}
	if got := wsl.DecodeWSLOutput(raw); got != "Alpine\r\nAlpine-ContainerdUI\r\n" {
		t.Fatalf("DecodeWSLOutput() = %q", got)
	}
}

func TestExtractRootfs(t *testing.T) {
	const want = "rootfs contents"
	var archive bytes.Buffer
	writer := gzip.NewWriter(&archive)
	if _, err := writer.Write([]byte(want)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	path, err := extractRootfs(archive.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(path)
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("extracted content = %q, want %q", got, want)
	}
}
