// SPDX-License-Identifier: AGPL-3.0-only
package service

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

const (
	AppName         = "kamiyadown"
	LocalMode       = "local"
	ProtocolVersion = 2
)

var (
	dataDirIDMu sync.RWMutex
	dataDirID   string
)

// ComputeDataDirID returns a deterministic, privacy-safe SHA-256 prefix (32 hex chars)
// identifying a canonical data directory without exposing any local filesystem path.
func ComputeDataDirID(dir string) string {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return ""
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		abs = filepath.Clean(trimmed)
	} else {
		abs = filepath.Clean(abs)
	}
	if runtime.GOOS == "windows" {
		abs = strings.ToLower(abs)
	}
	sum := sha256.Sum256([]byte("kamiyadown:datadir:v1:" + abs))
	return hex.EncodeToString(sum[:])[:32]
}

// SetDataDirID records the active backend's safe dataDirId hash.
func SetDataDirID(dir string) string {
	id := ComputeDataDirID(dir)
	dataDirIDMu.Lock()
	dataDirID = id
	dataDirIDMu.Unlock()
	return id
}

// GetDataDirID returns the active backend's safe dataDirId hash.
func GetDataDirID() string {
	dataDirIDMu.RLock()
	id := dataDirID
	dataDirIDMu.RUnlock()
	return id
}
