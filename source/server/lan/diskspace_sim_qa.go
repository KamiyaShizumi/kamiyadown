//go:build kamiyadown_qa

package lan

import "sync/atomic"

var simulatedFreeBytes atomic.Int64

func init() {
	simulatedFreeBytes.Store(-1)
}

// SetSimulatedFreeBytes overrides OS free-space queries when bytes >= 0
// (available only in explicit -tags kamiyadown_qa isolated test builds).
func SetSimulatedFreeBytes(bytes int64) {
	simulatedFreeBytes.Store(bytes)
}

func simulatedFreeSpaceOverride() (int64, bool) {
	v := simulatedFreeBytes.Load()
	if v >= 0 {
		return v, true
	}
	return 0, false
}
