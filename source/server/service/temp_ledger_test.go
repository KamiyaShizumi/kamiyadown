// SPDX-License-Identifier: AGPL-3.0-only
package service

import (
	"bytes"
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

	// Replaced file at exact recorded path (different OS FileIdentity) must be REFUSED.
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

	// Tampered owner marker inside workDir must be REFUSED.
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

	// 1. InspectOrphans reports ONLY the 2 verified dead-instance artifacts & skips 2 tampered/replaced ones.
	sum, err := l2.InspectOrphans()
	if err != nil {
		t.Fatal(err)
	}
	if sum.Count != 2 || sum.SkippedCount != 2 || sum.TotalBytes <= 0 {
		t.Fatalf("unexpected orphan summary: %+v", sum)
	}
	// Default-preserve: verified orphans must still exist before explicit cleanup.
	if _, err := os.Stat(workDir); err != nil {
		t.Fatalf("InspectOrphans auto-deleted workDir: %v", err)
	}
	if _, err := os.Stat(mergeTmp); err != nil {
		t.Fatalf("InspectOrphans auto-deleted mergeTmp: %v", err)
	}

	// 2. Explicit CleanupVerifiedOrphans removes ONLY the 2 verified orphans.
	res, err := l2.CleanupVerifiedOrphans()
	if err != nil {
		t.Fatal(err)
	}
	if res.RemovedCount != 2 || res.SkippedCount != 2 || res.RemainingCount != 2 {
		t.Fatalf("unexpected cleanup result: %+v", res)
	}
	if _, err := os.Stat(workDir); !os.IsNotExist(err) {
		t.Fatalf("verified orphan workDir still exists: %v", err)
	}
	if _, err := os.Stat(mergeTmp); !os.IsNotExist(err) {
		t.Fatalf("verified orphan mergeTmp still exists: %v", err)
	}

	// 3. Replaced file, tampered workDir, liveDir, and unregistered lookalikes MUST ALL survive intact!
	if got, err := os.ReadFile(replacedTmp); err != nil || !bytes.Equal(got, replacementBytes) {
		t.Fatalf("replaced file damaged: err=%v got=%q", err, got)
	}
	if _, err := os.Stat(tamperedDir); err != nil {
		t.Fatalf("tampered workDir deleted: %v", err)
	}
	if _, err := os.Stat(liveDir); err != nil {
		t.Fatalf("live instance workDir deleted: %v", err)
	}
	if got, err := os.ReadFile(lookalikeFile); err != nil || string(got) != "user-sentinel" {
		t.Fatalf("lookalike user work sentinel damaged: err=%v got=%q", err, got)
	}
	if got, err := os.ReadFile(lookalikeMerge); err != nil || string(got) != "user-merge-sentinel" {
		t.Fatalf("lookalike user merge sentinel damaged: err=%v got=%q", err, got)
	}
}
