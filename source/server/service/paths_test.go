package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolvePathsMacOSNeverWritesInsideAppBundle(t *testing.T) {
	home := filepath.Join(t.TempDir(), "Users", "tester")
	appMacOS := filepath.Join(t.TempDir(), "Applications", "kamiyadown.app", "Contents", "MacOS")
	bundleStatic := filepath.Clean(filepath.Join(appMacOS, "..", "Resources", "static"))
	if err := os.MkdirAll(bundleStatic, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(appMacOS, 0755); err != nil {
		t.Fatal(err)
	}

	res, err := ResolvePaths(PathEnv{
		GOOS:          "darwin",
		ExePath:       filepath.Join(appMacOS, "kamiyadown"),
		UserConfigDir: filepath.Join(home, "Library", "Application Support"),
		UserHomeDir:   home,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.InMacAppBundle {
		t.Fatalf("expected InMacAppBundle=true")
	}
	if res.StaticDir != bundleStatic {
		t.Fatalf("expected static fallback %q, got %q", bundleStatic, res.StaticDir)
	}
	for name, p := range map[string]string{
		"DataDir":            res.DataDir,
		"DBPath":             res.DBPath,
		"LogDir":             res.LogDir,
		"DefaultDownloadDir": res.DefaultDownloadDir,
		"ConfigPath":         res.ConfigPath,
	} {
		if strings.Contains(strings.ToLower(filepath.ToSlash(p)), ".app/") {
			t.Fatalf("%s must never point inside .app bundle: %s", name, p)
		}
	}
	if !strings.Contains(filepath.ToSlash(res.DataDir), "Application Support/kamiyadown") {
		t.Fatalf("expected macOS DataDir under Application Support, got %s", res.DataDir)
	}
	if !strings.Contains(filepath.ToSlash(res.LogDir), "Library/Logs/kamiyadown") {
		t.Fatalf("expected macOS LogDir under Library/Logs, got %s", res.LogDir)
	}
	if !strings.Contains(filepath.ToSlash(res.DefaultDownloadDir), "Downloads/kamiyadown") {
		t.Fatalf("expected macOS DefaultDownloadDir under Downloads, got %s", res.DefaultDownloadDir)
	}

	// Writing rolling log must leave .app completely untouched.
	rl, err := NewRollingLogger(filepath.Join(res.LogDir, "kamiyadown-service.log"), 4096, 2)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = rl.Write([]byte("macOS writable path test\n"))
	_ = rl.Close()
	entries, err := os.ReadDir(appMacOS)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected zero files written inside .app/Contents/MacOS, got %d", len(entries))
	}
}

func TestResolvePathsExplicitDataDirOverridesWithUnicodeAndSpaces(t *testing.T) {
	customDir := filepath.Join(t.TempDir(), "测试 数据 目录 (日本語)")
	exeDir := filepath.Join(t.TempDir(), "bin")

	for _, goos := range []string{"darwin", "windows"} {
		res, err := ResolvePaths(PathEnv{
			GOOS:          goos,
			ExePath:       filepath.Join(exeDir, "kamiyadown"),
			UserConfigDir: filepath.Join(t.TempDir(), "cfg"),
			UserHomeDir:   t.TempDir(),
			FlagDataDir:   customDir,
		})
		if err != nil {
			t.Fatalf("goos=%s err=%v", goos, err)
		}
		if !res.ExplicitDataDir || res.DataDir != filepath.Clean(customDir) {
			t.Fatalf("goos=%s expected DataDir=%q, got %q", goos, customDir, res.DataDir)
		}
		if res.DBPath != filepath.Join(customDir, "data.db") || res.LogDir != filepath.Join(customDir, "logs") {
			t.Fatalf("goos=%s unexpected derived paths: %+v", goos, res)
		}
		if res.LegacyDBPath != "" {
			t.Fatalf("goos=%s explicit --data-dir must disable auto-migration", goos)
		}
	}
}

func TestResolvePathsWindowsDefaultPreservesExeDir(t *testing.T) {
	exeDir := filepath.Join(t.TempDir(), "kamiyadown")
	res, err := ResolvePaths(PathEnv{
		GOOS:    "windows",
		ExePath: filepath.Join(exeDir, "kamiyadown.exe"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExplicitDataDir || res.DataDir != filepath.Clean(exeDir) {
		t.Fatalf("expected Windows default DataDir to stay exeDir %q, got %q", exeDir, res.DataDir)
	}
}

func TestResolvePathsLinuxSystemInstallUsesXDG(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home", "tester")
	res, err := ResolvePaths(PathEnv{
		GOOS:          "linux",
		ExePath:       "/usr/bin/kamiyadown",
		UserConfigDir: filepath.Join(home, ".config"),
		UserHomeDir:   home,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExplicitDataDir {
		t.Fatalf("expected ExplicitDataDir=false")
	}
	if !strings.Contains(filepath.ToSlash(res.DataDir), ".local/share/kamiyadown") {
		t.Fatalf("expected Linux DataDir under XDG data dir, got %s", res.DataDir)
	}
	if !strings.Contains(filepath.ToSlash(res.LogDir), "logs") {
		t.Fatalf("expected Linux LogDir under logs, got %s", res.LogDir)
	}
	if !strings.Contains(filepath.ToSlash(res.DefaultDownloadDir), "Downloads/kamiyadown") {
		t.Fatalf("expected Linux DefaultDownloadDir under Downloads/kamiyadown, got %s", res.DefaultDownloadDir)
	}
}

func TestResolvePathsLinuxStaticAssetsIndependentOfExplicitDataDir(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home", "tester")
	customData := filepath.Join(t.TempDir(), "custom-data")
	makeStat := func(existing ...string) func(string) (os.FileInfo, error) {
		set := make(map[string]bool, len(existing))
		for _, p := range existing {
			set[filepath.ToSlash(filepath.Clean(p))] = true
		}
		return func(p string) (os.FileInfo, error) {
			if set[filepath.ToSlash(filepath.Clean(p))] {
				return nil, nil
			}
			return nil, os.ErrNotExist
		}
	}

	// Case A: /usr/bin/kamiyadown + /usr/share/kamiyadown/static WITH explicit --data-dir
	resA, err := ResolvePaths(PathEnv{
		GOOS:          "linux",
		ExePath:       "/usr/bin/kamiyadown",
		UserConfigDir: filepath.Join(home, ".config"),
		UserHomeDir:   home,
		FlagDataDir:   customData,
		Stat:          makeStat("/usr/share/kamiyadown/static"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !resA.ExplicitDataDir || resA.DataDir != filepath.Clean(customData) {
		t.Fatalf("Case A expected explicit DataDir %q, got %q", customData, resA.DataDir)
	}
	if filepath.ToSlash(resA.StaticDir) != "/usr/share/kamiyadown/static" {
		t.Fatalf("Case A expected /usr/share/kamiyadown/static, got %s", resA.StaticDir)
	}

	// Case B: extracted relocatable <prefix>/usr/bin/kamiyadown + <prefix>/usr/share/kamiyadown/static WITH explicit --data-dir
	prefix := filepath.Join(t.TempDir(), "extracted-deb")
	relStatic := filepath.Clean(filepath.Join(prefix, "usr", "share", "kamiyadown", "static"))
	resB, err := ResolvePaths(PathEnv{
		GOOS:          "linux",
		ExePath:       filepath.Join(prefix, "usr", "bin", "kamiyadown"),
		UserConfigDir: filepath.Join(home, ".config"),
		UserHomeDir:   home,
		FlagDataDir:   customData,
		Stat:          makeStat(relStatic),
	})
	if err != nil {
		t.Fatal(err)
	}
	if resB.DataDir != filepath.Clean(customData) || filepath.Clean(resB.StaticDir) != relStatic {
		t.Fatalf("Case B unexpected paths: DataDir=%q StaticDir=%q wantStatic=%q", resB.DataDir, resB.StaticDir, relStatic)
	}

	// Case C: extracted relocatable <prefix>/usr/bin/kamiyadown + <prefix>/usr/share/kamiyadown/static WITHOUT --data-dir
	resC, err := ResolvePaths(PathEnv{
		GOOS:          "linux",
		ExePath:       filepath.Join(prefix, "usr", "bin", "kamiyadown"),
		UserConfigDir: filepath.Join(home, ".config"),
		UserHomeDir:   home,
		Stat:          makeStat(relStatic),
	})
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Clean(resC.StaticDir) != relStatic {
		t.Fatalf("Case C expected relStatic %q, got %q", relStatic, resC.StaticDir)
	}
	if !strings.Contains(filepath.ToSlash(resC.DataDir), ".local/share/kamiyadown") {
		t.Fatalf("Case C expected XDG DataDir, got %s", resC.DataDir)
	}

	// Case D: portable <dir>/kamiyadown + <dir>/static WITH explicit --data-dir prefers <dir>/static
	portDir := filepath.Join(t.TempDir(), "portable")
	portStatic := filepath.Join(portDir, "static")
	resD, err := ResolvePaths(PathEnv{
		GOOS:        "linux",
		ExePath:     filepath.Join(portDir, "kamiyadown"),
		FlagDataDir: customData,
		Stat:        makeStat(portStatic, "/usr/share/kamiyadown/static"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Clean(resD.StaticDir) != filepath.Clean(portStatic) {
		t.Fatalf("Case D expected portable static %q, got %q", portStatic, resD.StaticDir)
	}
}

func TestServiceConfigPortPersistenceRoundTrip(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "测试 目录", "service-config.json")

	port, persist, err := ResolveEffectivePort(8098, false, 8098, cfgPath)
	if err != nil || port != 8098 || persist {
		t.Fatalf("default port mismatch: port=%d persist=%v err=%v", port, persist, err)
	}

	port, persist, err = ResolveEffectivePort(18626, true, 8098, cfgPath)
	if err != nil || port != 18626 || !persist {
		t.Fatalf("explicit port mismatch: port=%d persist=%v err=%v", port, persist, err)
	}
	if err := SaveServiceConfig(cfgPath, ServiceConfig{Port: port}); err != nil {
		t.Fatal(err)
	}

	// Restart without --port inherits saved port.
	port, persist, err = ResolveEffectivePort(8098, false, 8098, cfgPath)
	if err != nil || port != 18626 || persist {
		t.Fatalf("expected inherited port 18626, got port=%d persist=%v err=%v", port, persist, err)
	}

	// Explicit new --port overrides saved port and marks persist.
	port, persist, err = ResolveEffectivePort(18630, true, 8098, cfgPath)
	if err != nil || port != 18630 || !persist {
		t.Fatalf("expected override port 18630, got port=%d persist=%v err=%v", port, persist, err)
	}
}

func TestMigrateLegacyDataIfSafe(t *testing.T) {
	validSQLite := append([]byte(sqliteHeaderMagic), []byte("synthetic-sqlite-payload-for-test")...)

	// (a) Unambiguous valid SQLite -> migrated non-destructively.
	dirA := t.TempDir()
	srcA := filepath.Join(dirA, "legacy", "data.db")
	dstA := filepath.Join(dirA, "new", "data.db")
	if err := os.MkdirAll(filepath.Dir(srcA), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(srcA, validSQLite, 0600); err != nil {
		t.Fatal(err)
	}
	res, err := MigrateLegacyDataIfSafe(srcA, dstA)
	if err != nil || res.Action != "migrated" {
		t.Fatalf("expected migrated, got %+v err=%v", res, err)
	}
	if _, err := os.Stat(srcA); err != nil {
		t.Fatalf("legacy source must not be deleted: %v", err)
	}
	copied, err := os.ReadFile(dstA)
	if err != nil || string(copied) != string(validSQLite) {
		t.Fatalf("migrated copy mismatch: err=%v len=%d", err, len(copied))
	}

	// (b) Target already exists -> skipped_ambiguous, target unchanged.
	if err := os.WriteFile(dstA, []byte("keep-target"), 0600); err != nil {
		t.Fatal(err)
	}
	res, err = MigrateLegacyDataIfSafe(srcA, dstA)
	if err != nil || res.Action != "skipped_ambiguous" {
		t.Fatalf("expected skipped_ambiguous when target exists, got %+v err=%v", res, err)
	}
	kept, _ := os.ReadFile(dstA)
	if string(kept) != "keep-target" {
		t.Fatalf("target database was overwritten!")
	}

	// (c) Non-empty WAL sidecar -> skipped_ambiguous, target not created.
	dirC := t.TempDir()
	srcC := filepath.Join(dirC, "legacy", "data.db")
	dstC := filepath.Join(dirC, "new", "data.db")
	_ = os.MkdirAll(filepath.Dir(srcC), 0755)
	_ = os.WriteFile(srcC, validSQLite, 0600)
	_ = os.WriteFile(srcC+"-wal", []byte("active-wal"), 0600)
	res, err = MigrateLegacyDataIfSafe(srcC, dstC)
	if err != nil || res.Action != "skipped_ambiguous" {
		t.Fatalf("expected skipped_ambiguous with active WAL, got %+v err=%v", res, err)
	}
	if _, err := os.Stat(dstC); !os.IsNotExist(err) {
		t.Fatalf("target must not be created when legacy WAL is non-empty")
	}

	// (d) Corrupt non-SQLite file -> skipped_ambiguous.
	dirD := t.TempDir()
	srcD := filepath.Join(dirD, "data.db")
	dstD := filepath.Join(dirD, "new", "data.db")
	_ = os.WriteFile(srcD, []byte("not-a-sqlite-database-at-all"), 0600)
	res, err = MigrateLegacyDataIfSafe(srcD, dstD)
	if err != nil || res.Action != "skipped_ambiguous" {
		t.Fatalf("expected skipped_ambiguous for corrupt file, got %+v err=%v", res, err)
	}
}
