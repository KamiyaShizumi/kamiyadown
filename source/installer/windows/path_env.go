// SPDX-License-Identifier: AGPL-3.0-only
//go:build windows

package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	defaultEnvRegKey = `Environment`
	wmSettingChange  = 0x001A
	smtoAbortIfHung  = 0x0002
	hwndBroadcast    = 0xFFFF
)

var pSendMessageTimeoutW = user32.NewProc("SendMessageTimeoutW")

func normalizePathEntry(p string) string {
	cleaned := strings.TrimSpace(strings.Trim(p, `"`))
	if cleaned == "" {
		return ""
	}
	cleaned = filepath.Clean(cleaned)
	cleaned = strings.TrimRight(cleaned, `\/`)
	return strings.ToLower(cleaned)
}

// addPathEntryPreservingRaw appends target only if no equivalent entry already exists.
// Every existing raw token (empty slots, quotes, %VAR%, duplicates, whitespace, order) is preserved verbatim.
func addPathEntryPreservingRaw(current, target string) (next string, changed bool, addedRaw string) {
	normTarget := normalizePathEntry(target)
	if normTarget == "" {
		return current, false, ""
	}
	if current != "" {
		for _, part := range strings.Split(current, ";") {
			if normalizePathEntry(part) == normTarget {
				return current, false, ""
			}
		}
	}
	addedRaw = filepath.Clean(strings.TrimSpace(target))
	if current == "" {
		return addedRaw, true, addedRaw
	}
	return current + ";" + addedRaw, true, addedRaw
}

// removeOwnedPathEntryPreservingRaw removes exactly one installer-owned raw token.
// Every other raw token (empty slots, quotes, %VAR%, duplicates, whitespace, order) is preserved verbatim.
// If multiple equivalent entries exist or the matching entry no longer matches ownedRaw, it is treated
// as ambiguous and preserved without modification.
func removeOwnedPathEntryPreservingRaw(current, ownedRaw string) (next string, changed bool, keptAmbiguous bool) {
	if strings.TrimSpace(ownedRaw) == "" || current == "" {
		return current, false, false
	}
	normOwned := normalizePathEntry(ownedRaw)
	if normOwned == "" {
		return current, false, false
	}
	parts := strings.Split(current, ";")
	var matchIndices []int
	for i, part := range parts {
		if normalizePathEntry(part) == normOwned {
			matchIndices = append(matchIndices, i)
		}
	}
	if len(matchIndices) == 0 {
		return current, false, false
	}
	if len(matchIndices) > 1 {
		return current, false, true
	}
	idx := matchIndices[0]
	if !strings.EqualFold(parts[idx], ownedRaw) {
		return current, false, true
	}
	kept := make([]string, 0, len(parts)-1)
	kept = append(kept, parts[:idx]...)
	kept = append(kept, parts[idx+1:]...)
	return strings.Join(kept, ";"), true, false
}

func pathContainsEquivalent(current, target string) bool {
	normTarget := normalizePathEntry(target)
	if normTarget == "" || current == "" {
		return false
	}
	for _, part := range strings.Split(current, ";") {
		if normalizePathEntry(part) == normTarget {
			return true
		}
	}
	return false
}

func broadcastEnvironmentChange() {
	envPtr := utf16Ptr("Environment")
	var result uintptr
	_, _, _ = pSendMessageTimeoutW.Call(
		hwndBroadcast,
		wmSettingChange,
		0,
		uintptr(unsafe.Pointer(envPtr)),
		smtoAbortIfHung,
		1500,
		uintptr(unsafe.Pointer(&result)),
	)
}

func readUserPathKey(envKey string) (val string, valType uint32, exists bool, err error) {
	if strings.TrimSpace(envKey) == "" {
		envKey = defaultEnvRegKey
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, envKey, registry.QUERY_VALUE)
	if err != nil {
		if err == registry.ErrNotExist {
			return "", registry.EXPAND_SZ, false, nil
		}
		return "", registry.EXPAND_SZ, false, fmt.Errorf("打开注册表环境键失败: %w", err)
	}
	defer k.Close()

	val, vt, err := k.GetStringValue("Path")
	if err != nil {
		if err == registry.ErrNotExist {
			return "", registry.EXPAND_SZ, false, nil
		}
		return "", registry.EXPAND_SZ, false, fmt.Errorf("读取用户 PATH 失败: %w", err)
	}
	return val, vt, true, nil
}

func writeUserPathKey(envKey, next string, valType uint32) error {
	if strings.TrimSpace(envKey) == "" {
		envKey = defaultEnvRegKey
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, envKey, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("打开注册表环境键失败: %w", err)
	}
	defer k.Close()

	if valType == registry.SZ {
		err = k.SetStringValue("Path", next)
	} else {
		err = k.SetExpandStringValue("Path", next)
	}
	if err != nil {
		return fmt.Errorf("写入用户 PATH 失败: %w", err)
	}
	if strings.EqualFold(envKey, defaultEnvRegKey) {
		broadcastEnvironmentChange()
	}
	return nil
}

func ensureUserPathEntry(envKey, targetDir string) (added bool, addedRaw string, err error) {
	current, valType, _, err := readUserPathKey(envKey)
	if err != nil {
		return false, "", err
	}
	next, changed, raw := addPathEntryPreservingRaw(current, targetDir)
	if !changed {
		return false, "", nil
	}
	if err := writeUserPathKey(envKey, next, valType); err != nil {
		return false, "", err
	}
	return true, raw, nil
}

func removeOwnedUserPathEntry(envKey, ownedRaw string) (removed bool, keptAmbiguous bool, err error) {
	current, valType, exists, err := readUserPathKey(envKey)
	if err != nil || !exists {
		return false, false, err
	}
	next, changed, ambiguous := removeOwnedPathEntryPreservingRaw(current, ownedRaw)
	if !changed {
		return false, ambiguous, nil
	}
	if err := writeUserPathKey(envKey, next, valType); err != nil {
		return false, false, err
	}
	return true, false, nil
}

// Silence unused import warning if windows is only referenced via main.go helpers.
var _ = windows.Handle(0)
