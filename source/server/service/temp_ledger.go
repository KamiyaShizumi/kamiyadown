// SPDX-License-Identifier: AGPL-3.0-only
package service

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	// OwnerMarkerFileName is placed inside every task-owned work directory created by kamiyadown.
	OwnerMarkerFileName = ".kamiyadown-owner.json"
	tempLedgerFileName  = "temp-artifacts.json"
)

// ErrCorruptTempLedger is returned whenever temp-artifacts.json cannot be safely read or parsed.
// The original file is always preserved untouched and ledger writes are disabled (fail-closed).
var ErrCorruptTempLedger = errors.New("临时文件台账损坏，已保留原始文件并禁用台账写入；请手动检查或移走 temp-artifacts.json 后重启")

// TempArtifactEntry records a single temp directory or file created by this process for read-only crash reporting.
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

// OrphanTempSummary reports provably-owned orphan temp artifacts without deleting or modifying anything.
type OrphanTempSummary struct {
	Count        int   `json:"count"`
	TotalBytes   int64 `json:"totalBytes"`
	SkippedCount int   `json:"skippedCount"`
}

// TempArtifactLedger persists exact per-instance temp paths and OS file identities inside DataDir
// strictly for read-only orphan reporting. It never deletes files or directories, never scans
// arbitrary user directories, and fails closed if temp-artifacts.json is corrupt or unreadable.
type TempArtifactLedger struct {
	mu            sync.Mutex
	ledgerPath    string
	dataDirID     string
	instanceToken string
	entries       []TempArtifactEntry
	corrupt       bool
	corruptErr    error
}

var (
	activeLedgerMu sync.RWMutex
	activeLedger   *TempArtifactLedger
)

func isValidTempFileKind(kind string) bool {
	return kind == "merge_temp" || kind == "sidecar_temp"
}

func newArtifactToken() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return hex.EncodeToString([]byte(time.Now().UTC().Format(time.RFC3339Nano)))
	}
	return hex.EncodeToString(b[:])
}

// InitTempArtifactLedger initializes the process-wide ledger for the current DataDir and instanceToken.
// If temp-artifacts.json exists and is unreadable, corrupt, or non-regular, it fails closed:
// installs a degraded read-only/disabled active ledger so package-level helpers never overwrite
// the original file, records a warning on RecoveryReport, and returns (nil, err).
func InitTempArtifactLedger(dataDir, dataDirID, instanceToken string) (*TempArtifactLedger, error) {
	if strings.TrimSpace(dataDir) == "" || strings.TrimSpace(dataDirID) == "" || strings.TrimSpace(instanceToken) == "" {
		return nil, errors.New("temp artifact ledger requires non-empty dataDir, dataDirID, and instanceToken")
	}
	l := &TempArtifactLedger{
		ledgerPath:    filepath.Join(dataDir, tempLedgerFileName),
		dataDirID:     dataDirID,
		instanceToken: instanceToken,
	}
	if err := l.loadLocked(); err != nil {
		activeLedgerMu.Lock()
		activeLedger = l
		activeLedgerMu.Unlock()
		SetRecoveryLedgerWarning(err.Error())
		return nil, err
	}
	SetRecoveryLedgerWarning("")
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
	info, lerr := os.Lstat(l.ledgerPath)
	if errors.Is(lerr, os.ErrNotExist) {
		l.entries = nil
		return nil
	}
	if lerr != nil {
		l.corrupt = true
		l.corruptErr = lerr
		return fmt.Errorf("%w: %v", ErrCorruptTempLedger, lerr)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		l.corrupt = true
		l.corruptErr = errors.New("ledger path is not a regular file")
		return fmt.Errorf("%w: 台账路径不是普通文件", ErrCorruptTempLedger)
	}
	raw, err := os.ReadFile(l.ledgerPath)
	if err != nil {
		l.corrupt = true
		l.corruptErr = err
		return fmt.Errorf("%w: %v", ErrCorruptTempLedger, err)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		l.corrupt = true
		l.corruptErr = errors.New("ledger content is not a JSON array")
		return fmt.Errorf("%w: 台账内容不是有效的 JSON 数组", ErrCorruptTempLedger)
	}
	var list []TempArtifactEntry
	if err := json.Unmarshal(raw, &list); err != nil {
		l.corrupt = true
		l.corruptErr = err
		return fmt.Errorf("%w: %v", ErrCorruptTempLedger, err)
	}
	l.entries = list
	return nil
}

func (l *TempArtifactLedger) saveEntriesLocked(entries []TempArtifactEntry) error {
	if l.corrupt {
		return fmt.Errorf("%w: %v", ErrCorruptTempLedger, l.corruptErr)
	}
	if info, lerr := os.Lstat(l.ledgerPath); lerr == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			l.corrupt = true
			l.corruptErr = errors.New("ledger path is not a regular file")
			return fmt.Errorf("%w: 台账路径不是普通文件", ErrCorruptTempLedger)
		}
	} else if !errors.Is(lerr, os.ErrNotExist) {
		return lerr
	}
	dir := filepath.Dir(l.ledgerPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	if entries == nil {
		entries = []TempArtifactEntry{}
	}
	raw, err := json.MarshalIndent(entries, "", "  ")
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
	if err := tmp.Sync(); err != nil {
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

// RegisterWorkDir records a task-owned work directory and writes its owner marker.
// On a corrupt/degraded ledger it refuses all disk writes (including the marker) and returns ErrCorruptTempLedger.
// If persisting the ledger fails, in-memory state is unchanged and the newly written marker is removed.
func (l *TempArtifactLedger) RegisterWorkDir(taskID int64, dirPath string) (string, error) {
	if l == nil {
		return "", ErrCorruptTempLedger
	}
	l.mu.Lock()
	if l.corrupt {
		err := fmt.Errorf("%w: %v", ErrCorruptTempLedger, l.corruptErr)
		l.mu.Unlock()
		return "", err
	}
	l.mu.Unlock()

	if strings.TrimSpace(dirPath) == "" || !filepath.IsAbs(dirPath) {
		return "", errors.New("work dir path must be absolute")
	}
	info, err := os.Lstat(dirPath)
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", errors.New("work dir must be a real directory (not a symlink or file)")
	}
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

	token := newArtifactToken()
	nowStr := time.Now().UTC().Format(time.RFC3339Nano)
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
	markerPath := filepath.Join(dirPath, OwnerMarkerFileName)
	if err := os.WriteFile(markerPath, append(markerRaw, '\n'), 0600); err != nil {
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
	defer l.mu.Unlock()
	if l.corrupt {
		_ = os.Remove(markerPath)
		return "", fmt.Errorf("%w: %v", ErrCorruptTempLedger, l.corruptErr)
	}
	candidate := make([]TempArtifactEntry, len(l.entries)+1)
	copy(candidate, l.entries)
	candidate[len(l.entries)] = entry
	if err := l.saveEntriesLocked(candidate); err != nil {
		_ = os.Remove(markerPath)
		return "", err
	}
	l.entries = candidate
	return token, nil
}

// RegisterTempFile records a task-owned merge or sidecar temp file.
// Only kinds "merge_temp" and "sidecar_temp" and absolute regular file paths are accepted.
func (l *TempArtifactLedger) RegisterTempFile(taskID int64, kind, filePath string) (string, error) {
	if l == nil {
		return "", ErrCorruptTempLedger
	}
	l.mu.Lock()
	if l.corrupt {
		err := fmt.Errorf("%w: %v", ErrCorruptTempLedger, l.corruptErr)
		l.mu.Unlock()
		return "", err
	}
	l.mu.Unlock()

	if !isValidTempFileKind(kind) {
		return "", fmt.Errorf("invalid temp artifact kind: %q", kind)
	}
	if strings.TrimSpace(filePath) == "" || !filepath.IsAbs(filePath) {
		return "", errors.New("temp file path must be absolute")
	}
	info, err := os.Lstat(filePath)
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return "", errors.New("temp file must be a regular file (not a symlink or directory)")
	}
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

	token := newArtifactToken()
	nowStr := time.Now().UTC().Format(time.RFC3339Nano)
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
	defer l.mu.Unlock()
	if l.corrupt {
		return "", fmt.Errorf("%w: %v", ErrCorruptTempLedger, l.corruptErr)
	}
	candidate := make([]TempArtifactEntry, len(l.entries)+1)
	copy(candidate, l.entries)
	candidate[len(l.entries)] = entry
	if err := l.saveEntriesLocked(candidate); err != nil {
		return "", err
	}
	l.entries = candidate
	return token, nil
}

// Unregister removes an entry by token after normal in-process cleanup/promotion.
// No-op on nil or corrupt ledger; in-memory state is only updated if persistence succeeds.
func (l *TempArtifactLedger) Unregister(token string) {
	if l == nil || token == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.corrupt {
		return
	}
	candidate := make([]TempArtifactEntry, 0, len(l.entries))
	changed := false
	for _, e := range l.entries {
		if e.ArtifactToken == token {
			changed = true
			continue
		}
		candidate = append(candidate, e)
	}
	if !changed {
		return
	}
	if err := l.saveEntriesLocked(candidate); err != nil {
		return
	}
	l.entries = candidate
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
	if !isValidTempFileKind(e.Kind) || curID.IsDir || !info.Mode().IsRegular() {
		return 0, true, false
	}
	return info.Size(), true, true
}

// InspectOrphans performs a strictly read-only check of dead-instance ledger entries and returns
// their count and size. It never deletes any file or directory and never writes to temp-artifacts.json.
func (l *TempArtifactLedger) InspectOrphans() (OrphanTempSummary, error) {
	if l == nil {
		return OrphanTempSummary{}, ErrCorruptTempLedger
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.corrupt {
		return OrphanTempSummary{}, fmt.Errorf("%w: %v", ErrCorruptTempLedger, l.corruptErr)
	}
	var sum OrphanTempSummary
	for _, e := range l.entries {
		if e.InstanceToken == l.instanceToken {
			continue
		}
		sz, exists, ok := verifyEntryOwnership(e, l.dataDirID)
		if !exists {
			continue
		}
		if ok {
			sum.Count++
			sum.TotalBytes += sz
		} else {
			sum.SkippedCount++
		}
	}
	return sum, nil
}
