package main

import (
	"kamiyadown/util"
	"path/filepath"
	"testing"
)

func TestOldDatabaseMigrationAndRecovery(t *testing.T) {
	db, err := util.OpenDatabase(filepath.Join(t.TempDir(), "old.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE task(id INTEGER PRIMARY KEY,status TEXT);INSERT INTO task VALUES(1,'waiting'),(2,'running'),(3,'done')`); err != nil {
		t.Fatal(err)
	}
	if err := addMissingColumns(db); err != nil {
		t.Fatal(err)
	}
	if err := addMissingColumns(db); err != nil {
		t.Fatal("migration is not repeatable")
	}
	if err := initHistoryTask(db); err != nil {
		t.Fatal(err)
	}
	var failed, done int
	db.QueryRow(`SELECT COUNT(*) FROM task WHERE status='error' AND download_type='merge'`).Scan(&failed)
	db.QueryRow(`SELECT COUNT(*) FROM task WHERE status='done'`).Scan(&done)
	if failed != 2 || done != 1 {
		t.Fatal("historical tasks were not recovered correctly")
	}
}
