// SPDX-License-Identifier: MIT OR Apache-2.0

package project

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNotAPicture(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "parts"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{
		"photo.png": "\xff\xd8\xff\xe0 jpeg", "web.png": "RIFF\x00\x00\x00\x00WEBPVP8 ", "notes.png": "just text", "cut.png": "\x89PNG\r\n\x1a\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string]string{"parts": "parts is a folder", "photo.png": "photo.png is a JPEG picture: save it as PNG",
		"web.png": "web.png is a WebP picture", "notes.png": "notes.png is not a PNG picture", "cut.png": "cut.png does not read as a picture"} {
		_, err := LoadPNG(filepath.Join(dir, name))
		if err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%s: %v, want %q", name, err, want)
		}
	}
	if _, err := LoadPNG(filepath.Join(dir, "none.png")); !os.IsNotExist(err) {
		t.Errorf("a missing picture: %v", err)
	}
}

func TestWholeCanvas(t *testing.T) {
	if _, err := Create(filepath.Join(t.TempDir(), "p"), [2]float64{10.5, 20}, [2]float64{5, 20}); err == nil || !strings.Contains(err.Error(), "whole px") {
		t.Fatalf("a canvas of 10.5 px: %v", err)
	}
}
