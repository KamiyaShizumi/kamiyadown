// SPDX-License-Identifier: AGPL-3.0-only
package service

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func TestIndependentERecoveryClosedDBFails(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if rep, err := RecoverPersistedTasks(db, time.Now()); err == nil {
		t.Fatalf("database read/write failure falsely reported recovery success: %+v", rep)
	}
}

func TestIndependentERecoveryUpdateFailure(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.ExecContext(context.Background(), `create table task(id integer primary key,status text,delivery_mode text,stage_status text,error_message text); insert into task values(1,'waiting','local','',''),(2,'waiting','staged','staging',''); create trigger prevent_update before update on task begin select raise(ABORT,'injected recovery failure'); end;`); err != nil {
		t.Fatal(err)
	}
	rep, err := RecoverPersistedTasks(db, time.Now())
	if err == nil {
		t.Fatalf("failed UPDATE falsely reported recovery success: %+v", rep)
	}
	if !strings.Contains(err.Error(), "injected recovery failure") {
		t.Fatalf("expected underlying trigger error, got: %v", err)
	}
	var count int
	if err := db.QueryRow(`select count(*) from task where status='waiting'`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("original rows changed: count=%d err=%v", count, err)
	}
}

func TestR73ERecoveryLocalOnlyUpdateTriggerFails(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.ExecContext(context.Background(), `create table task(id integer primary key,status text,delivery_mode text,stage_status text,error_message text); insert into task values(1,'running','local','',''); create trigger prevent_local_update before update on task when NEW.delivery_mode='local' begin select raise(ABORT,'local recovery abort'); end;`); err != nil {
		t.Fatal(err)
	}
	rep, err := RecoverPersistedTasks(db, time.Now())
	if err == nil {
		t.Fatalf("failed local UPDATE falsely reported recovery success: %+v", rep)
	}
	if !strings.Contains(err.Error(), "local recovery abort") {
		t.Fatalf("expected local abort error, got: %v", err)
	}
}

func TestR73ERecoveryHealthyDBStillSucceeds(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.ExecContext(context.Background(), `create table task(id integer primary key,status text,delivery_mode text,stage_status text,error_message text); insert into task values(1,'running','local','',''),(2,'waiting','staged','staging',''),(3,'done','local','','');`); err != nil {
		t.Fatal(err)
	}
	rep, err := RecoverPersistedTasks(db, time.Now())
	if err != nil {
		t.Fatalf("healthy recovery failed: %v", err)
	}
	if rep.LegacyLANCount != 1 || rep.InterruptedLocalCount != 1 {
		t.Fatalf("unexpected recovery counts: %+v", rep)
	}
}
