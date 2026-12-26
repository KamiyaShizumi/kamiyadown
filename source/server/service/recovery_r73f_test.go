// SPDX-License-Identifier: AGPL-3.0-only
package service

import (
	"database/sql"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func TestIndependentFRecoveryMustRollbackEntireFailure(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	schema := `create table task(id integer primary key,status text,delivery_mode text,stage_status text,error_message text);
insert into task values(1,'waiting','staged','staging',''),(2,'running','local','','');
create trigger fail_local before update on task when OLD.delivery_mode='local' begin select raise(ABORT,'injected local write failure'); end;`
	if _, err = db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	old := GetRecoveryReport()
	if _, err := RecoverPersistedTasks(db, time.Now().UTC()); err == nil {
		t.Fatal("expected local UPDATE error")
	}
	var state, stage string
	if err := db.QueryRow(`select status,stage_status from task where id=1`).Scan(&state, &stage); err != nil {
		t.Fatal(err)
	}
	if state != "waiting" || stage != "staging" {
		t.Fatalf("partial recovery committed legacy row despite local failure: status=%s stage=%s", state, stage)
	}
	if got := GetRecoveryReport(); got != old {
		t.Fatalf("failed recovery changed successful report: %+v", got)
	}
}

func TestR73FRecoveryIdempotentAndPreservesDoneRows(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	schema := `create table task(id integer primary key,status text,delivery_mode text,stage_status text,error_message text);
insert into task values(1,'done','local','',''),(2,'waiting','staged','staging',''),(3,'running','local','','');`
	if _, err = db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	rep1, err := RecoverPersistedTasks(db, time.Now().UTC())
	if err != nil {
		t.Fatalf("first recovery failed: %v", err)
	}
	if rep1.LegacyLANCount != 1 || rep1.InterruptedLocalCount != 1 {
		t.Fatalf("unexpected first recovery counts: %+v", rep1)
	}
	var doneStatus string
	if err := db.QueryRow(`select status from task where id=1`).Scan(&doneStatus); err != nil || doneStatus != "done" {
		t.Fatalf("done row altered: status=%s err=%v", doneStatus, err)
	}
	rep2, err := RecoverPersistedTasks(db, time.Now().UTC())
	if err != nil {
		t.Fatalf("second recovery failed: %v", err)
	}
	if rep2.LegacyLANCount != 0 || rep2.InterruptedLocalCount != 0 {
		t.Fatalf("second recovery should be idempotent, got: %+v", rep2)
	}
}
