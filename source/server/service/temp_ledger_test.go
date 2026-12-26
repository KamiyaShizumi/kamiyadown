// SPDX-License-Identifier: AGPL-3.0-only
package service

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestTempArtifactLedgerOwnershipSafety(t *testing.T) {
	dataDir := t.TempDir()
	dlDir := t.TempDir()
	dataDirID := ComputeDataDirID(dataDir)

	// Instance 1 creates verified artifacts and crashes without unregistering.
	l1, err := InitTempArtifactLedger(dataDir, dataDirID, "inst-dead-1")
	if err != nil {
		t.Fatal(err)
	}
	workDir, err := os.MkdirTemp(dlDir, ".kamiyadown-work-10-*")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "video.part-1"), bytes.Repeat([]byte{0x11}, 2048), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := l1.RegisterWorkDir(10, workDir); err != nil {
		t.Fatal(err)
	}

	mergeTmp := filepath.Join(dlDir, ".kamiyadown-merge-10.mp4")
	if err := os.WriteFile(mergeTmp, bytes.Repeat([]byte{0x22}, 1024), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := l1.RegisterTempFile(10, "merge_temp", mergeTmp); err != nil {
		t.Fatal(err)
	}

	// Replaced file at exact recorded path (different OS FileIdentity) must be counted as skipped.
	replacedTmp := filepath.Join(dlDir, ".kamiyadown-merge-replaced.mp4")
	if err := os.WriteFile(replacedTmp, []byte("original-temp"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := l1.RegisterTempFile(11, "merge_temp", replacedTmp); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(replacedTmp)
	replacementBytes := []byte("user-replacement-must-survive")
	if err := os.WriteFile(replacedTmp, replacementBytes, 0600); err != nil {
		t.Fatal(err)
	}

	// Tampered owner marker inside workDir must be counted as skipped.
	tamperedDir, err := os.MkdirTemp(dlDir, ".kamiyadown-work-12-*")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l1.RegisterWorkDir(12, tamperedDir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tamperedDir, OwnerMarkerFileName), []byte(`{"artifactToken":"forged"}`), 0600); err != nil {
		t.Fatal(err)
	}

	// Unregistered lookalike user sentinels must NEVER be inspected or deleted.
	lookalikeWork := filepath.Join(dlDir, ".kamiyadown-work-user-sentinel")
	if err := os.MkdirAll(lookalikeWork, 0755); err != nil {
		t.Fatal(err)
	}
	lookalikeFile := filepath.Join(lookalikeWork, "keep.txt")
	if err := os.WriteFile(lookalikeFile, []byte("user-sentinel"), 0600); err != nil {
		t.Fatal(err)
	}
	lookalikeMerge := filepath.Join(dlDir, ".kamiyadown-merge-user-sentinel.mp4")
	if err := os.WriteFile(lookalikeMerge, []byte("user-merge-sentinel"), 0600); err != nil {
		t.Fatal(err)
	}

	// Instance 2 restarts with same dataDir and creates a live artifact.
	l2, err := InitTempArtifactLedger(dataDir, dataDirID, "inst-live-2")
	if err != nil {
		t.Fatal(err)
	}
	liveDir, err := os.MkdirTemp(dlDir, ".kamiyadown-work-20-*")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l2.RegisterWorkDir(20, liveDir); err != nil {
		t.Fatal(err)
	}

	ledgerPath := filepath.Join(dataDir, tempLedgerFileName)
	beforeInspect, err := os.ReadFile(ledgerPath)
	if err != nil {
		t.Fatal(err)
	}

	// Read-only InspectOrphans reports ONLY the 2 verified dead-instance artifacts & skips 2 tampered/replaced ones.
	sum, err := l2.InspectOrphans()
	if err != nil {
		t.Fatal(err)
	}
	if sum.Count != 2 || sum.SkippedCount != 2 || sum.TotalBytes <= 0 {
		t.Fatalf("unexpected orphan summary: %+v", sum)
	}

	// InspectOrphans must NEVER rewrite temp-artifacts.json.
	afterInspect, err := os.ReadFile(ledgerPath)
	if err != nil || !bytes.Equal(beforeInspect, afterInspect) {
		t.Fatalf("InspectOrphans mutated temp-artifacts.json: err=%v", err)
	}

	// Every single artifact and sentinel MUST survive untouched.
	for _, p := range []string{workDir, mergeTmp, tamperedDir, liveDir} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("InspectOrphans removed %s: %v", p, err)
		}
	}
	if got, err := os.ReadFile(replacedTmp); err != nil || !bytes.Equal(got, replacementBytes) {
		t.Fatalf("replaced file damaged: err=%v got=%q", err, got)
	}
	if got, err := os.ReadFile(lookalikeFile); err != nil || string(got) != "user-sentinel" {
		t.Fatalf("lookalike user work sentinel damaged: err=%v got=%q", err, got)
	}
	if got, err := os.ReadFile(lookalikeMerge); err != nil || string(got) != "user-merge-sentinel" {
		t.Fatalf("lookalike user merge sentinel damaged: err=%v got=%q", err, got)
	}
}

func TestIndependentUnknownNestedFileNeverRemoved(t *testing.T) {
	dataDir := t.TempDir()
	dlDir := t.TempDir()
	dataDirID := ComputeDataDirID(dataDir)

	l1, err := InitTempArtifactLedger(dataDir, dataDirID, "inst-dead-1")
	if err != nil {
		t.Fatal(err)
	}
	workDir, err := os.MkdirTemp(dlDir, ".kamiyadown-work-test-*")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l1.RegisterWorkDir(99, workDir); err != nil {
		t.Fatal(err)
	}
	nestedPath := filepath.Join(workDir, "unrelated-user-notes.txt")
	want := []byte("important-user-notes-must-survive")
	if err := os.WriteFile(nestedPath, want, 0600); err != nil {
		t.Fatal(err)
	}

	l2, err := InitTempArtifactLedger(dataDir, dataDirID, "inst-live-2")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l2.InspectOrphans(); err != nil {
		t.Fatal(err)
	}
	got, rerr := os.ReadFile(nestedPath)
	if rerr != nil || !bytes.Equal(got, want) {
		t.Fatalf("unregistered nested user file lost: err=%v got=%q", rerr, got)
	}
}

func TestIndependentCorruptLedgerNeverOverwritten(t *testing.T) {
	dataDir := t.TempDir()
	dlDir := t.TempDir()
	dataDirID := ComputeDataDirID(dataDir)
	ledgerPath := filepath.Join(dataDir, tempLedgerFileName)
	corruptSentinel := []byte("corrupt-sentinel-bytes-do-not-overwrite\x00\xff")
	if err := os.WriteFile(ledgerPath, corruptSentinel, 0600); err != nil {
		t.Fatal(err)
	}

	l, err := InitTempArtifactLedger(dataDir, dataDirID, "inst-1")
	if !errors.Is(err, ErrCorruptTempLedger) {
		t.Fatalf("expected ErrCorruptTempLedger, got l=%v err=%v", l, err)
	}
	if l != nil {
		t.Fatalf("expected nil ledger on corrupt init")
	}
	if GetRecoveryReport().LedgerWarning == "" {
		t.Fatalf("expected non-empty RecoveryReport.LedgerWarning on corrupt ledger")
	}

	workDir, merr := os.MkdirTemp(dlDir, ".kamiyadown-work-corrupt-*")
	if merr != nil {
		t.Fatal(merr)
	}
	mergeTmp := filepath.Join(dlDir, "merge.tmp")
	if err := os.WriteFile(mergeTmp, []byte("tmp"), 0600); err != nil {
		t.Fatal(err)
	}

	// Nil-safe direct call & package-level helpers MUST ALL fail closed without touching disk.
	if _, rerr := l.RegisterWorkDir(1, workDir); !errors.Is(rerr, ErrCorruptTempLedger) {
		t.Fatalf("expected nil RegisterWorkDir to return ErrCorruptTempLedger, got %v", rerr)
	}
	if _, rerr := RegisterWorkDir(1, workDir); !errors.Is(rerr, ErrCorruptTempLedger) {
		t.Fatalf("expected active degraded RegisterWorkDir to return ErrCorruptTempLedger, got %v", rerr)
	}
	if _, err := os.Stat(filepath.Join(workDir, OwnerMarkerFileName)); !os.IsNotExist(err) {
		t.Fatalf("degraded ledger must not write owner marker into workDir: %v", err)
	}
	if _, rerr := RegisterTempFile(1, "merge_temp", mergeTmp); !errors.Is(rerr, ErrCorruptTempLedger) {
		t.Fatalf("expected active degraded RegisterTempFile to return ErrCorruptTempLedger, got %v", rerr)
	}
	UnregisterTempArtifact("nonexistent-token")
	if _, ierr := GetTempArtifactLedger().InspectOrphans(); !errors.Is(ierr, ErrCorruptTempLedger) {
		t.Fatalf("expected degraded InspectOrphans to return ErrCorruptTempLedger, got %v", ierr)
	}

	got, rerr := os.ReadFile(ledgerPath)
	if rerr != nil || !bytes.Equal(got, corruptSentinel) {
		t.Fatalf("corrupt recovery metadata overwritten: err=%v got=%q", rerr, got)
	}
}

func TestR73FLedgerValidationAndSaveFailureNoFalseRegistration(t *testing.T) {
	dataDir := t.TempDir()
	dlDir := t.TempDir()
	dataDirID := ComputeDataDirID(dataDir)

	l, err := InitTempArtifactLedger(dataDir, dataDirID, "inst-val-1")
	if err != nil {
		t.Fatal(err)
	}

	tmpFile := filepath.Join(dlDir, "merge.mp4")
	if err := os.WriteFile(tmpFile, []byte("payload"), 0600); err != nil {
		t.Fatal(err)
	}
	workDir, err := os.MkdirTemp(dlDir, ".kamiyadown-work-val-*")
	if err != nil {
		t.Fatal(err)
	}

	// Invalid kind and relative paths must be rejected without creating entries.
	if _, err := l.RegisterTempFile(1, "bad_kind", tmpFile); err == nil {
		t.Fatalf("expected invalid kind rejected")
	}
	if _, err := l.RegisterTempFile(1, "work_dir", tmpFile); err == nil {
		t.Fatalf("expected work_dir kind rejected by RegisterTempFile")
	}
	if _, err := l.RegisterTempFile(1, "merge_temp", "relative/merge.mp4"); err == nil {
		t.Fatalf("expected relative temp file path rejected")
	}
	if _, err := l.RegisterWorkDir(1, "relative/work"); err == nil {
		t.Fatalf("expected relative workDir path rejected")
	}
	if len(l.entries) != 0 {
		t.Fatalf("expected 0 entries after invalid inputs, got %d", len(l.entries))
	}

	// Simulate ledger save failure by replacing temp-artifacts.json with a directory.
	ledgerPath := filepath.Join(dataDir, tempLedgerFileName)
	if err := os.Mkdir(ledgerPath, 0755); err != nil {
		t.Fatal(err)
	}
	if tok, err := l.RegisterWorkDir(2, workDir); err == nil || tok != "" {
		t.Fatalf("expected RegisterWorkDir failure when ledger path is unwritable dir: tok=%q err=%v", tok, err)
	}
	if _, err := os.Stat(filepath.Join(workDir, OwnerMarkerFileName)); !os.IsNotExist(err) {
		t.Fatalf("expected marker rolled back after failed save: %v", err)
	}
	if tok, err := l.RegisterTempFile(2, "merge_temp", tmpFile); err == nil || tok != "" {
		t.Fatalf("expected RegisterTempFile failure on corrupt/dir ledger: tok=%q err=%v", tok, err)
	}
	if len(l.entries) != 0 {
		t.Fatalf("expected 0 phantom in-memory entries after failed saves, got %d", len(l.entries))
	}
}
