package lan

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStagingSpaceAssessmentStatusesAndBasis(t *testing.T) {
	dir := t.TempDir()
	ledger := NewStagingReservationLedger()

	t.Run("sufficient_known", func(t *testing.T) {
		restore := SetDiskFreeSpaceProviderForTest(func(string) (int64, error) {
			return 100 * 1024 * 1024, nil
		})
		defer restore()

		a := ledger.Assess(dir, 2048, []StagingSpaceItem{{
			KnownBytes:   5 * 1024 * 1024,
			DownloadType: "merge",
			OutputExt:    ".mp4",
		}})
		if a.Status != SpaceStatusSufficient || a.StatusLabel != "空间足够" || !a.CanSubmit {
			t.Fatalf("unexpected status: %+v", a)
		}
		if a.SizeBasis != SizeBasisKnown || a.SizeBasisLabel != "已知" {
			t.Fatalf("unexpected basis: %+v", a)
		}
		if a.RequiredPeakBytes <= a.EstimatedOutputBytes*2 {
			t.Fatalf("expected peak bytes to include remux temp overhead: %+v", a)
		}
	})

	t.Run("tight_estimated", func(t *testing.T) {
		_, peak, basis := ComputePeakStagingBytes(StagingSpaceItem{
			EstimatedBytes: 10 * 1024 * 1024,
			DownloadType:   "merge",
			OutputExt:      ".mp4",
		})
		if basis != SizeBasisEstimated {
			t.Fatalf("basis=%s, want estimated", basis)
		}
		restore := SetDiskFreeSpaceProviderForTest(func(string) (int64, error) {
			return peak + 512*1024, nil // fits peak, inside 25% safety margin
		})
		defer restore()

		a := ledger.Assess(dir, 2048, []StagingSpaceItem{{
			EstimatedBytes: 10 * 1024 * 1024,
			DownloadType:   "merge",
			OutputExt:      ".mp4",
		}})
		if a.Status != SpaceStatusTight || a.StatusLabel != "可能不足" || !a.CanSubmit {
			t.Fatalf("expected tight & submittable, got %+v", a)
		}
		if a.SizeBasis != SizeBasisEstimated || a.SizeBasisLabel != "估算" {
			t.Fatalf("unexpected basis: %+v", a)
		}
	})

	t.Run("insufficient_disk_and_sanitized", func(t *testing.T) {
		restore := SetDiskFreeSpaceProviderForTest(func(string) (int64, error) {
			return 2 * 1024 * 1024, nil
		})
		defer restore()

		a := ledger.Assess(dir, 2048, []StagingSpaceItem{{
			EstimatedBytes: 5 * 1024 * 1024,
			DownloadType:   "merge",
			OutputExt:      ".mp4",
		}})
		if a.Status != SpaceStatusInsufficient || a.StatusLabel != "不足" || a.CanSubmit {
			t.Fatalf("expected insufficient & blocked, got %+v", a)
		}
		if a.LimitingFactor != "disk" || !a.DirectEligible {
			t.Fatalf("expected disk limit & directEligible=true, got %+v", a)
		}
		raw, _ := json.Marshal(a)
		text := string(raw)
		if strings.Contains(text, dir) || strings.Contains(text, ":\\") || strings.Contains(text, ".kamiyadown-staging") {
			t.Fatalf("assessment leaked host path: %s", text)
		}
	})

	t.Run("insufficient_quota", func(t *testing.T) {
		restore := SetDiskFreeSpaceProviderForTest(func(string) (int64, error) {
			return 500 * 1024 * 1024, nil
		})
		defer restore()

		stageDir := StageDir(dir)
		if err := os.MkdirAll(stageDir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(stageDir, "existing.mp4"), make([]byte, 900*1024), 0600); err != nil {
			t.Fatal(err)
		}
		a := ledger.Assess(dir, 1, []StagingSpaceItem{{ // 1 MiB quota, 900 KiB already used
			EstimatedBytes: 300 * 1024,
			DownloadType:   "merge",
			OutputExt:      ".mp4",
		}})
		if a.Status != SpaceStatusInsufficient || a.LimitingFactor != "quota" || a.CanSubmit {
			t.Fatalf("expected quota insufficient, got %+v", a)
		}
	})

	t.Run("unknown_size_allows_degraded_submit", func(t *testing.T) {
		restore := SetDiskFreeSpaceProviderForTest(func(string) (int64, error) {
			return 50 * 1024 * 1024, nil
		})
		defer restore()

		a := ledger.Assess(dir, 2048, []StagingSpaceItem{{
			DownloadType: "merge",
			OutputExt:    ".mp4",
		}})
		if a.Status != SpaceStatusUnknown || a.StatusLabel != "暂时无法估算" || !a.CanSubmit {
			t.Fatalf("expected unknown & submittable, got %+v", a)
		}
		if a.SizeBasis != SizeBasisUnknown || a.SizeBasisLabel != "未知" {
			t.Fatalf("unexpected basis: %+v", a)
		}
	})

	t.Run("unknown_disk_error_allows_degraded_submit", func(t *testing.T) {
		restore := SetDiskFreeSpaceProviderForTest(func(string) (int64, error) {
			return 0, errors.New("statfs failed")
		})
		defer restore()

		a := ledger.Assess(dir, 2048, []StagingSpaceItem{{
			EstimatedBytes: 1024 * 1024,
			DownloadType:   "merge",
			OutputExt:      ".mp4",
		}})
		if a.Status != SpaceStatusUnknown || !a.CanSubmit {
			t.Fatalf("expected unknown when disk query fails, got %+v", a)
		}
	})
}

func TestStagingReservationPreventsDoubleCountingAndReleases(t *testing.T) {
	dir := t.TempDir()
	restore := SetDiskFreeSpaceProviderForTest(func(string) (int64, error) {
		return 10 * 1024 * 1024, nil // 10 MiB simulated free space
	})
	defer restore()

	ledger := NewStagingReservationLedger()
	item := StagingSpaceItem{
		KnownBytes:   3 * 1024 * 1024, // peak ~6.15 MiB
		DownloadType: "merge",
		OutputExt:    ".mp4",
	}

	tok1, _, _, a1, ok1 := ledger.TryReserveBatch(dir, 2048, []StagingSpaceItem{item})
	if !ok1 || tok1 == 0 || !a1.CanSubmit {
		t.Fatalf("first reservation should succeed, got ok=%v a=%+v", ok1, a1)
	}
	// Second concurrent reservation must see reduced free space and fail.
	_, _, _, a2, ok2 := ledger.TryReserveBatch(dir, 2048, []StagingSpaceItem{item})
	if ok2 || a2.Status != SpaceStatusInsufficient {
		t.Fatalf("second concurrent reservation should be rejected as insufficient, got ok=%v a=%+v", ok2, a2)
	}

	// Commit task #101, verify still reserved, then release and verify space restored.
	ledger.CommitBatch(tok1, []int64{101})
	reserved, unk := ledger.TotalReserved()
	if reserved <= 0 || unk != 0 {
		t.Fatalf("unexpected reserved state after commit: reserved=%d unk=%d", reserved, unk)
	}
	if !ledger.Release(101) {
		t.Fatal("expected Release(101) to return true")
	}
	tok3, _, _, a3, ok3 := ledger.TryReserveBatch(dir, 2048, []StagingSpaceItem{item})
	if !ok3 || tok3 == 0 || !a3.CanSubmit {
		t.Fatalf("reservation after release should succeed, got ok=%v a=%+v", ok3, a3)
	}
	ledger.CancelBatch(tok3)

	// Active unknown reservation downgrades otherwise-sufficient check to tight.
	tokU, _, _, aU, okU := ledger.TryReserveBatch(dir, 2048, []StagingSpaceItem{{
		DownloadType: "merge",
		OutputExt:    ".mp4",
	}})
	if !okU || aU.Status != SpaceStatusUnknown {
		t.Fatalf("unknown reservation should succeed as unknown, got ok=%v a=%+v", okU, aU)
	}
	aTight := ledger.Assess(dir, 2048, []StagingSpaceItem{{
		KnownBytes:   512 * 1024,
		DownloadType: "merge",
		OutputExt:    ".mp4",
	}})
	if aTight.Status != SpaceStatusTight {
		t.Fatalf("expected active unknown task to downgrade sufficient -> tight, got %+v", aTight)
	}
	ledger.CancelBatch(tokU)
}
