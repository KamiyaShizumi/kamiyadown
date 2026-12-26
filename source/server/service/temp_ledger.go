// SPDX-License-Identifier: AGPL-3.0-only
package service

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	// OwnerMarkerFileName is placed inside every task-owned work directory created by kamiyadown.
	OwnerMarkerFileName = ".kamiyadown-owner.json"
	tempLedgerFileName  = "temp-artifacts.json"
)

// TempArtifactEntry records a single temp directory or file created by this process for provable-ownership recovery.
type TempArtifactEntry struct {
	ArtifactToken string       `json:"artifactToken"`
	DataDirID     string       `json:"dataDirId"`
	InstanceToken string       `json:"instanceToken"`
	TaskID        int64        `json:"taskId"`
	Kind          string       `json:"kind"` // work_dir | merge_temp | sidecar_temp
	Path          string       `json:"path"`
	ParentRealDir string       `json:"parentRealDir"`
	Identity      FileIdentity `json:"identity"`
	CreatedAt     string       `json:"createdAt"`
}

type tempOwnerMarker struct {
	App           string `json:"app"`
	DataDirID     string `json:"dataDirId"`
	InstanceToken string `json:"instanceToken"`
	TaskID        int64  `json:"taskId"`
	ArtifactToken string `json:"artifactToken"`
	Kind          string `json:"kind"`
	CreatedAt     string `json:"createdAt"`
}

// OrphanTempSummary reports provably-owned orphan temp artifacts without deleting anything.
type OrphanTempSummary struct {
	Count        int   `json:"count"`
	TotalBytes   int64 `json:"totalBytes"`
	SkippedCount int   `json:"skippedCount"`
}

// OrphanCleanupResult reports the outcome of an explicit cleanup of verified orphan temp artifacts.
type OrphanCleanupResult struct {
	RemovedCount   int   `json:"removedCount"`
	RemovedBytes   int64 `json:"removedBytes"`
	SkippedCount   int   `json:"skippedCount"`
	RemainingCount int   `json:"remainingCount"`
}

// TempArtifactLedger persists exact per-instance temp paths and OS file identities inside DataDir.
// It never scans arbitrary user directories and never matches files by name pattern.
type TempArtifactLedger struct {
	mu            sync.Mutex
	ledgerPath    string
	dataDirID     string
	instanceToken string
	entries       []TempArtifactEntry
}

var (
	activeLedgerMu sync.RWMutex
	activeLedger   *TempArtifactLedger
)

func newArtifactToken() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return hex.EncodeToString([]byte(time.Now().UTC().Format(time.RFC3339Nano)))
	}
	return hex.EncodeToString(b[:])
}

// InitTempArtifactLedger initializes the process-wide ledger for the current DataDir and instanceToken.
func InitTempArtifactLedger(dataDir, dataDirID, instanceToken string) (*TempArtifactLedger, error) {
	l := &TempArtifactLedger{
		ledgerPath:    filepath.Join(dataDir, tempLedgerFileName),
		dataDirID:     dataDirID,
		instanceToken: instanceToken,
	}
	if err := l.loadLocked(); err != nil {
		return nil, err
	}
	activeLedgerMu.Lock()
	activeLedger = l
	activeLedgerMu.Unlock()
	return l, nil
}

// GetTempArtifactLedger returns the active ledger (or nil in isolated unit tests).
func GetTempArtifactLedger() *TempArtifactLedger {
	activeLedgerMu.RLock()
	defer activeLedgerMu.RUnlock()
	return activeLedger
}

// RegisterWorkDir registers a newly created task work directory on the active ledger (if initialized).
func RegisterWorkDir(taskID int64, dirPath string) (string, error) {
	l := GetTempArtifactLedger()
	if l == nil {
		return "", nil
	}
	return l.RegisterWorkDir(taskID, dirPath)
}

// RegisterTempFile registers a newly created merge/sidecar temp file on the active ledger (if initialized).
func RegisterTempFile(taskID int64, kind, filePath string) (string, error) {
	l := GetTempArtifactLedger()
	if l == nil {
		return "", nil
	}
	return l.RegisterTempFile(taskID, kind, filePath)
}

// UnregisterTempArtifact removes an entry from the active ledger after normal cleanup or promotion.
func UnregisterTempArtifact(token string) {
	if token == "" {
		return
	}
	if l := GetTempArtifactLedger(); l != nil {
		l.Unregister(token)
	}
}

func (l *TempArtifactLedger) loadLocked() error {
	raw, err := os.ReadFile(l.ledgerPath)
	if errors.Is(err, os.ErrNotExist) {
		l.entries = nil
		return nil
	}
	if err != nil {
		return err
	}
	if len(raw) == 0 {
		l.entries = nil
		return nil
	}
	var list []TempArtifactEntry
	if err := json.Unmarshal(raw, &list); err != nil {
		// Preserve unreadable/corrupt ledger without deleting anything; start empty in memory.
		l.entries = nil
		return nil
	}
	l.entries = list
	return nil
}

func (l *TempArtifactLedger) saveLocked() error {
	dir := filepath.Dir(l.ledgerPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(l.entries, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".temp-ledger-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		_ = tmp.Close()
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, l.ledgerPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func (l *TempArtifactLedger) RegisterWorkDir(taskID int64, dirPath string) (string, error) {
	token := newArtifactToken()
	nowStr := time.Now().UTC().Format(time.RFC3339Nano)
	parentReal, err := filepath.EvalSymlinks(filepath.Dir(dirPath))
	if err != nil {
		return "", err
	}
	id, err := GetFileIdentity(dirPath)
	if err != nil || !id.IsDir {
		if err == nil {
			err = errors.New("work dir identity is not a directory")
		}
		return "", err
	}
	marker := tempOwnerMarker{
		App:           AppName,
		DataDirID:     l.dataDirID,
		InstanceToken: l.instanceToken,
		TaskID:        taskID,
		ArtifactToken: token,
		Kind:          "work_dir",
		CreatedAt:     nowStr,
	}
	markerRaw, err := json.MarshalIndent(marker, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dirPath, OwnerMarkerFileName), append(markerRaw, '\n'), 0600); err != nil {
		return "", err
	}
	entry := TempArtifactEntry{
		ArtifactToken: token,
		DataDirID:     l.dataDirID,
		InstanceToken: l.instanceToken,
		TaskID:        taskID,
		Kind:          "work_dir",
		Path:          filepath.Clean(dirPath),
		ParentRealDir: filepath.Clean(parentReal),
		Identity:      id,
		CreatedAt:     nowStr,
	}
	l.mu.Lock()
	l.entries = append(l.entries, entry)
	err = l.saveLocked()
	l.mu.Unlock()
	if err != nil {
		return "", err
	}
	return token, nil
}

func (l *TempArtifactLedger) RegisterTempFile(taskID int64, kind, filePath string) (string, error) {
	token := newArtifactToken()
	nowStr := time.Now().UTC().Format(time.RFC3339Nano)
	parentReal, err := filepath.EvalSymlinks(filepath.Dir(filePath))
	if err != nil {
		return "", err
	}
	id, err := GetFileIdentity(filePath)
	if err != nil || id.IsDir {
		if err == nil {
			err = errors.New("temp file identity is a directory")
		}
		return "", err
	}
	entry := TempArtifactEntry{
		ArtifactToken: token,
		DataDirID:     l.dataDirID,
		InstanceToken: l.instanceToken,
		TaskID:        taskID,
		Kind:          kind,
		Path:          filepath.Clean(filePath),
		ParentRealDir: filepath.Clean(parentReal),
		Identity:      id,
		CreatedAt:     nowStr,
	}
	l.mu.Lock()
	l.entries = append(l.entries, entry)
	err = l.saveLocked()
	l.mu.Unlock()
	if err != nil {
		return "", err
	}
	return token, nil
}

func (l *TempArtifactLedger) Unregister(token string) {
	if token == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	out := l.entries[:0]
	changed := false
	for _, e := range l.entries {
		if e.ArtifactToken == token {
			changed = true
			continue
		}
		out = append(out, e)
	}
	l.entries = out
	if changed {
		_ = l.saveLocked()
	}
}

func verifyEntryOwnership(e TempArtifactEntry, expectedDataDirID string) (bytes int64, exists bool, verified bool) {
	if e.DataDirID != expectedDataDirID || e.ArtifactToken == "" || e.InstanceToken == "" {
		return 0, true, false
	}
	info, err := os.Lstat(e.Path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, false, false
	}
	if err != nil {
		return 0, true, false
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return 0, true, false
	}
	parentReal, perr := filepath.EvalSymlinks(filepath.Dir(e.Path))
	if perr != nil || filepath.Clean(parentReal) != filepath.Clean(e.ParentRealDir) {
		return 0, true, false
	}
	curID, ierr := GetFileIdentity(e.Path)
	if ierr != nil || curID != e.Identity {
		return 0, true, false
	}
	if e.Kind == "work_dir" {
		if !curID.IsDir {
			return 0, true, false
		}
		markerPath := filepath.Join(e.Path, OwnerMarkerFileName)
		mInfo, merr := os.Lstat(markerPath)
		if merr != nil || mInfo.Mode()&os.ModeSymlink != 0 || !mInfo.Mode().IsRegular() {
			return 0, true, false
		}
		raw, rerr := os.ReadFile(markerPath)
		if rerr != nil {
			return 0, true, false
		}
		var m tempOwnerMarker
		if json.Unmarshal(raw, &m) != nil {
			return 0, true, false
		}
		if m.App != AppName || m.DataDirID != e.DataDirID || m.InstanceToken != e.InstanceToken ||
			m.TaskID != e.TaskID || m.ArtifactToken != e.ArtifactToken || m.Kind != "work_dir" {
			return 0, true, false
		}
		// Refuse cleanup if any symlink or reparse point exists anywhere inside work_dir.
		var total int64
		hasSymlink := false
		werr := filepath.WalkDir(e.Path, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.Type()&os.ModeSymlink != 0 {
				hasSymlink = true
				return errors.New("symlink inside workdir")
			}
			if !d.IsDir() {
				if fi, serr := d.Info(); serr == nil {
					total += fi.Size()
				}
			}
			return nil
		})
		if werr != nil || hasSymlink {
			return 0, true, false
		}
		return total, true, true
	}
	if curID.IsDir || !info.Mode().IsRegular() {
		return 0, true, false
	}
	return info.Size(), true, true
}

// InspectOrphans verifies all dead-instance ledger entries and returns their count & size
// WITHOUT deleting any file or directory. Only metadata entries whose exact path no longer exists are pruned.
func (l *TempArtifactLedger) InspectOrphans() (OrphanTempSummary, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var sum OrphanTempSummary
	kept := make([]TempArtifactEntry, 0, len(l.entries))
	changed := false
	for _, e := range l.entries {
		if e.InstanceToken == l.instanceToken {
			kept = append(kept, e)
			continue
		}
		sz, exists, ok := verifyEntryOwnership(e, l.dataDirID)
		if !exists {
			changed = true
			continue
		}
		kept = append(kept, e)
		if ok {
			sum.Count++
			sum.TotalBytes += sz
		} else {
			sum.SkippedCount++
		}
	}
	l.entries = kept
	if changed {
		if err := l.saveLocked(); err != nil {
			return sum, err
		}
	}
	return sum, nil
}

// CleanupVerifiedOrphans explicitly removes ONLY dead-instance ledger entries whose OS identity,
// parent real path, symlink checks, and (for work_dir) owner marker all match.
func (l *TempArtifactLedger) CleanupVerifiedOrphans() (OrphanCleanupResult, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var res OrphanCleanupResult
	kept := make([]TempArtifactEntry, 0, len(l.entries))
	changed := false
	for _, e := range l.entries {
		if e.InstanceToken == l.instanceToken {
			kept = append(kept, e)
			continue
		}
		sz, exists, ok := verifyEntryOwnership(e, l.dataDirID)
		if !exists {
			changed = true
			continue
		}
		if !ok {
			kept = append(kept, e)
			res.SkippedCount++
			res.RemainingCount++
			continue
		}
		var remErr error
		if e.Kind == "work_dir" {
			remErr = os.RemoveAll(e.Path)
		} else {
			remErr = os.Remove(e.Path)
		}
		if remErr != nil && !errors.Is(remErr, os.ErrNotExist) {
			kept = append(kept, e)
			res.SkippedCount++
			res.RemainingCount++
			continue
		}
		res.RemovedCount++
		res.RemovedBytes += sz
		changed = true
	}
	l.entries = kept
	if changed {
		if err := l.saveLocked(); err != nil {
			return res, err
		}
	}
	return res, nil
}
