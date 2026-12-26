// Modified by the kamiyadown contributors; derived from iuroc/bilidown v2.1.1 (Apache-2.0 upstream). See source/UPSTREAM-MODIFICATIONS.md.

package bilibili

import (
	"kamiyadown/util"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

func TestWbiSignPreservesInput(t *testing.T) {
	original := map[string]string{"title": "中文 空格", "cid": "123"}
	signed := WbiSign(original, "fixture-key")
	if signed.Get("wts") == "" || len(signed.Get("w_rid")) != 32 || signed.Get("title") != original["title"] {
		t.Fatal("invalid signature result")
	}
	if len(original) != 2 {
		t.Fatal("input map mutated")
	}
	if _, err := url.ParseQuery(signed.Encode()); err != nil {
		t.Fatal(err)
	}
}
func TestMalformedCachedWbiKeyReturnsError(t *testing.T) {
	db, err := util.OpenDatabase(filepath.Join(t.TempDir(), "keys.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.Exec(`CREATE TABLE field(name TEXT PRIMARY KEY,value TEXT)`)
	for _, key := range []string{"short", strings.Repeat("a", 64)} {
		if err := saveWbiKey(db, key); err != nil {
			t.Fatal(err)
		}
		result, err := (&BiliClient{}).GetMixinKey(db)
		if len(key) != 64 && err == nil {
			t.Fatal("invalid key accepted")
		}
		if len(key) == 64 && (err != nil || len(result) != 32) {
			t.Fatal("valid key rejected")
		}
	}
	if err := util.SaveFields(db, [][2]string{{"wbi_key_update_at", "1"}}); err != nil {
		t.Fatal(err)
	}
	key, err := getWbiKeyFromDB(db)
	if err != nil || key != "" {
		t.Fatal("expired key reused")
	}
}
