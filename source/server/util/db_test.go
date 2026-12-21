package util

import (
	"os"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func TestOpenDatabaseSupportsSpacesUnicodeAndSpecialChars(t *testing.T) {
	cases := []string{
		"测试 数据 目录 (space & 日本語)",
		"hash #1 and percent 50%",
	}
	for _, dirName := range cases {
		dir := filepath.Join(t.TempDir(), dirName)
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		dbPath := filepath.Join(dir, "data.db")

		db, err := OpenDatabase(dbPath)
		if err != nil {
			t.Fatalf("open %q failed: %v", dbPath, err)
		}
		if _, err := db.Exec(`CREATE TABLE kv (k TEXT PRIMARY KEY, v TEXT)`); err != nil {
			db.Close()
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO kv(k, v) VALUES('hello', '世界 123')`); err != nil {
			db.Close()
			t.Fatal(err)
		}
		_ = db.Close()

		db2, err := OpenDatabase(dbPath)
		if err != nil {
			t.Fatalf("reopen %q failed: %v", dbPath, err)
		}
		var got string
		err = db2.QueryRow(`SELECT v FROM kv WHERE k = 'hello'`).Scan(&got)
		_ = db2.Close()
		if err != nil || got != "世界 123" {
			t.Fatalf("roundtrip mismatch for %q: got=%q err=%v", dbPath, got, err)
		}
	}
}
