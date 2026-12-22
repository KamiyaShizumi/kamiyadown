//go:build !windows

package task

import "runtime"

type procMetrics struct {
	CPUMs               float64
	WorkingSetBytes     int64
	PeakWorkingSetBytes int64
	IOReadBytes         int64
	IOWriteBytes        int64
	GoHeapAllocBytes    int64
	GoTotalAllocBytes   int64
	GoNumGC             uint32
}

func readProcMetrics() procMetrics {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return procMetrics{
		CPUMs:               -1,
		WorkingSetBytes:     -1,
		PeakWorkingSetBytes: -1,
		IOReadBytes:         -1,
		IOWriteBytes:        -1,
		GoHeapAllocBytes:    int64(ms.HeapAlloc),
		GoTotalAllocBytes:   int64(ms.TotalAlloc),
		GoNumGC:             ms.NumGC,
	}
}
