// SPDX-License-Identifier: AGPL-3.0-only
//go:build windows

package main

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows/registry"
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

func cleanupTestRegRoot(testRoot string) {
	_ = registry.DeleteKey(registry.CURRENT_USER, testRoot+`\Environment`)
	_ = registry.DeleteKey(registry.CURRENT_USER, testRoot+`\Run`)
	_ = registry.DeleteKey(registry.CURRENT_USER, testRoot+`\Uninstall\kamiyadown`)
	_ = registry.DeleteKey(registry.CURRENT_USER, testRoot+`\Uninstall`)
	_ = registry.DeleteKey(registry.CURRENT_USER, testRoot)
}

func TestExtractPayloadAndShortcutAndStartupCommand(t *testing.T) {
	tmp := t.TempDir()
	installDir := filepath.Join(tmp, "kamiyadown")
	desktopDir := filepath.Join(tmp, "Desktop")
	z := buildTestZip(t, map[string]string{
		`third_party\`:            "",
		`third_party\licenses\`:   "",
		`third_party\licenses\a`:  "ok",
		"kamiyadown.exe":          "stub-gui",
		"kdown.exe":               "stub-cli",
		"static/index.html":       "<html></html>",
	})
	files, dirs, err := extractPayload(z, installDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 4 || len(dirs) != 3 {
		t.Fatalf("unexpected manifest lists: files=%v dirs=%v", files, dirs)
	}
	for _, rel := range []string{"kamiyadown.exe", "kdown.exe", "static/index.html"} {
		if _, err := os.Stat(filepath.Join(installDir, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("missing extracted file %s: %v", rel, err)
		}
	}
	if _, err := os.Stat(filepath.Join(installDir, "bin", "ffmpeg.exe")); !os.IsNotExist(err) {
		t.Fatalf("must not bundle ffmpeg.exe")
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

func TestRawPathPreservationAndAmbiguity(t *testing.T) {
	initial := `A;;"C:\Program Files\My App";%USERPROFILE%\Tools;A;`
	dir := `C:\Users\Demo\AppData\Local\Programs\kamiyadown`

	next, changed, addedRaw := addPathEntryPreservingRaw(initial, dir)
	if !changed || addedRaw != dir || next != initial+";"+dir {
		t.Fatalf("raw add corrupted tokens: next=%q changed=%v raw=%q", next, changed, addedRaw)
	}

	// Idempotent across case and trailing backslash differences.
	dup, changed, rawDup := addPathEntryPreservingRaw(next, strings.ToLower(dir)+`\`)
	if changed || rawDup != "" || dup != next {
		t.Fatalf("expected idempotent no-op: dup=%q changed=%v raw=%q", dup, changed, rawDup)
	}

	// Removing owned entry restores EXACT raw string byte-for-byte.
	after, changed, ambiguous := removeOwnedPathEntryPreservingRaw(next, addedRaw)
	if !changed || ambiguous || after != initial {
		t.Fatalf("raw remove failed: after=%q changed=%v amb=%v want=%q", after, changed, ambiguous, initial)
	}

	// Ambiguous duplicate entry must be preserved.
	withUserDup := next + ";" + dir
	afterDup, changed, ambiguous := removeOwnedPathEntryPreservingRaw(withUserDup, addedRaw)
	if changed || !ambiguous || afterDup != withUserDup {
		t.Fatalf("expected ambiguous duplicate preserved: after=%q changed=%v amb=%v", afterDup, changed, ambiguous)
	}

	// User-quoted/modified raw token must be preserved.
	userEdited := initial + `;"` + dir + `"`
	afterEdited, changed, ambiguous := removeOwnedPathEntryPreservingRaw(userEdited, addedRaw)
	if changed || !ambiguous || afterEdited != userEdited {
		t.Fatalf("expected user-modified token preserved: after=%q changed=%v amb=%v", afterEdited, changed, ambiguous)
	}
}

func TestValidateInstallDirRefusesUnmanagedNonEmpty(t *testing.T) {
	tmp := t.TempDir()
	// Empty dir is allowed.
	emptyDir := filepath.Join(tmp, "empty")
	if err := os.MkdirAll(emptyDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := validateInstallDir(emptyDir); err != nil {
		t.Fatalf("expected empty dir allowed: %v", err)
	}

	// Non-empty unmanaged dir is refused.
	unmanaged := filepath.Join(tmp, "unmanaged")
	if err := os.MkdirAll(unmanaged, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(unmanaged, "keep.txt"), []byte("do not touch"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := validateInstallDir(unmanaged); err == nil {
		t.Fatalf("expected unmanaged non-empty dir to be refused")
	}

	// Dir with valid kamiyadown manifest is allowed.
	if err := writeInstallManifest(unmanaged, installManifest{AppName: appName, Version: appVersion, InstallDir: unmanaged}); err != nil {
		t.Fatal(err)
	}
	if err := validateInstallDir(unmanaged); err != nil {
		t.Fatalf("expected manifest-managed dir allowed: %v", err)
	}
}

func TestIsolatedRegistryOwnershipDirChangeAndManifestUninstall(t *testing.T) {
	testRoot := `Software\KamiyaDownR73UnitTest`
	defer cleanupTestRegRoot(testRoot)

	envKey := testRoot + `\Environment`
	rawSeed := `A;;"C:\Program Files\My App";%USERPROFILE%\Tools;A;`
	dirA := filepath.Join(t.TempDir(), "kamiyadown-A")
	dirB := filepath.Join(t.TempDir(), "kamiyadown-B")

	// Case 1: Pre-existing entry must NOT become owned and must NOT be removed on uninstall.
	if k, _, err := registry.CreateKey(registry.CURRENT_USER, envKey, registry.SET_VALUE); err == nil {
		_ = k.SetExpandStringValue("Path", rawSeed+";"+dirA)
		k.Close()
	} else {
		t.Fatal(err)
	}
	optsPre := installOptions{InstallDir: dirA, AddToPath: true, TestRegRoot: testRoot}
	owned, entry, err := registerStartupAndUninstall(optsPre, filepath.Join(dirA, "kamiyadown.exe"), filepath.Join(dirA, "uninstall.exe"))
	if err != nil || owned || entry != "" {
		t.Fatalf("pre-existing entry must not be owned: owned=%v entry=%q err=%v", owned, entry, err)
	}
	if err := runUninstall(optsPre); err != nil {
		t.Fatal(err)
	}
	cur, vt, _, err := readUserPathKey(envKey)
	if err != nil || vt != registry.EXPAND_SZ || cur != rawSeed+";"+dirA {
		t.Fatalf("uninstall removed pre-existing entry: cur=%q vt=%d err=%v", cur, vt, err)
	}

	// Case 2: REG_SZ preserved + fresh install owns dirA -> reinstall idempotent -> dir change A->B -> uninstall removes B.
	if k, _, err := registry.CreateKey(registry.CURRENT_USER, envKey, registry.SET_VALUE); err == nil {
		_ = k.SetStringValue("Path", rawSeed)
		k.Close()
	} else {
		t.Fatal(err)
	}
	optsA := installOptions{InstallDir: dirA, AddToPath: true, TestRegRoot: testRoot}
	owned, entry, err = registerStartupAndUninstall(optsA, filepath.Join(dirA, "kamiyadown.exe"), filepath.Join(dirA, "uninstall.exe"))
	if err != nil || !owned || entry != filepath.Clean(dirA) {
		t.Fatalf("fresh install should own dirA: owned=%v entry=%q err=%v", owned, entry, err)
	}
	// Reinstall in dirA keeps ownership without duplicate.
	owned2, entry2, err := registerStartupAndUninstall(optsA, filepath.Join(dirA, "kamiyadown.exe"), filepath.Join(dirA, "uninstall.exe"))
	if err != nil || !owned2 || entry2 != entry {
		t.Fatalf("reinstall lost ownership: owned=%v entry=%q err=%v", owned2, entry2, err)
	}
	cur, vt, _, _ = readUserPathKey(envKey)
	if vt != registry.SZ || strings.Count(strings.ToLower(cur), strings.ToLower(dirA)) != 1 {
		t.Fatalf("REG_SZ or dedup broken: cur=%q vt=%d", cur, vt)
	}

	// Reinstall in dirA with AddToPath=false cleanly removes previously owned entry.
	optsANoPath := installOptions{InstallDir: dirA, AddToPath: false, TestRegRoot: testRoot}
	ownedOff, entryOff, err := registerStartupAndUninstall(optsANoPath, filepath.Join(dirA, "kamiyadown.exe"), filepath.Join(dirA, "uninstall.exe"))
	if err != nil || ownedOff || entryOff != "" {
		t.Fatalf("reinstall with AddToPath=false should clear ownership: owned=%v entry=%q err=%v", ownedOff, entryOff, err)
	}
	cur, vt, _, _ = readUserPathKey(envKey)
	if vt != registry.SZ || cur != rawSeed {
		t.Fatalf("reinstall with AddToPath=false did not restore seed: cur=%q vt=%d", cur, vt)
	}
	// Re-add dirA for the A->B move test.
	owned, entry, err = registerStartupAndUninstall(optsA, filepath.Join(dirA, "kamiyadown.exe"), filepath.Join(dirA, "uninstall.exe"))
	if err != nil || !owned || entry != filepath.Clean(dirA) {
		t.Fatalf("re-add dirA failed: owned=%v entry=%q err=%v", owned, entry, err)
	}

	// Move install dir A -> B.
	optsB := installOptions{InstallDir: dirB, AddToPath: true, TestRegRoot: testRoot}
	ownedB, entryB, err := registerStartupAndUninstall(optsB, filepath.Join(dirB, "kamiyadown.exe"), filepath.Join(dirB, "uninstall.exe"))
	if err != nil || !ownedB || entryB != filepath.Clean(dirB) {
		t.Fatalf("dir change should own dirB: owned=%v entry=%q err=%v", ownedB, entryB, err)
	}
	cur, _, _, _ = readUserPathKey(envKey)
	if cur != rawSeed+";"+filepath.Clean(dirB) {
		t.Fatalf("dir change did not replace A with B cleanly: cur=%q", cur)
	}

	// Manifest-based uninstall preserves unrelated sentinel files in static/ and bin/.
	if err := os.MkdirAll(filepath.Join(dirB, "static"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dirB, "bin"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirB, "kamiyadown.exe"), []byte("exe"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirB, "static", "index.html"), []byte("html"), 0644); err != nil {
		t.Fatal(err)
	}
	sentinelStatic := filepath.Join(dirB, "static", "user-sentinel.txt")
	sentinelBin := filepath.Join(dirB, "bin", "user-tool.exe")
	_ = os.WriteFile(sentinelStatic, []byte("keep-static"), 0644)
	_ = os.WriteFile(sentinelBin, []byte("keep-bin"), 0644)
	if err := writeInstallManifest(dirB, installManifest{
		AppName:        appName,
		Version:        appVersion,
		InstallDir:     dirB,
		Files:          []string{"kamiyadown.exe", "static/index.html"},
		Dirs:           []string{"static"},
		PathOwned:      true,
		PathOwnedEntry: filepath.Clean(dirB),
	}); err != nil {
		t.Fatal(err)
	}

	if err := runUninstall(optsB); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(sentinelStatic); err != nil {
		t.Fatalf("uninstall deleted unrelated file in static/: %v", err)
	}
	if _, err := os.Stat(sentinelBin); err != nil {
		t.Fatalf("uninstall deleted unrelated file in bin/: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dirB, "kamiyadown.exe")); !os.IsNotExist(err) {
		t.Fatalf("uninstall did not remove owned kamiyadown.exe")
	}
	cur, vt, _, err = readUserPathKey(envKey)
	if err != nil || vt != registry.SZ || cur != rawSeed {
		t.Fatalf("uninstall did not restore EXACT raw seed: cur=%q vt=%d err=%v", cur, vt, err)
	}
}
