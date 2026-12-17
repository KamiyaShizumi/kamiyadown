//go:build windows

package main

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func buildTestZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestExtractPayloadAndShortcutAndStartupCommand(t *testing.T) {
	tmp := t.TempDir()
	installDir := filepath.Join(tmp, "kamiyadown")
	desktopDir := filepath.Join(tmp, "Desktop")
	z := buildTestZip(t, map[string]string{
		"kamiyadown.exe":    "stub-exe",
		"static/index.html": "<html></html>",
		"bin/ffmpeg.exe":    "stub-ffmpeg",
	})
	if err := extractPayload(z, installDir, nil); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"kamiyadown.exe", "static/index.html", "bin/ffmpeg.exe"} {
		if _, err := os.Stat(filepath.Join(installDir, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("missing extracted file %s: %v", rel, err)
		}
	}
	lnk := filepath.Join(desktopDir, "kamiyadown.lnk")
	exePath := filepath.Join(installDir, "kamiyadown.exe")
	if err := createShortcut(lnk, exePath, installDir, "kamiyadown"); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(lnk); err != nil || info.Size() == 0 {
		t.Fatalf("desktop shortcut not created: %v", err)
	}
	cmd := startupCommand(exePath)
	expected := `"` + exePath + `" --background`
	if cmd != expected {
		t.Fatalf("unexpected startup command: got %q want %q", cmd, expected)
	}
}
