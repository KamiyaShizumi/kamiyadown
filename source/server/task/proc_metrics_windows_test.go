//go:build windows

package task

import (
	"runtime"
	"syscall"
	"unsafe"
)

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

type processMemoryCounters struct {
	CB                         uint32
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
}

type ioCounters struct {
	ReadOperationCount  uint64
	WriteOperationCount uint64
	OtherOperationCount uint64
	ReadTransferCount   uint64
	WriteTransferCount  uint64
	OtherTransferCount  uint64
}

var (
	modKernel32                  = syscall.NewLazyDLL("kernel32.dll")
	procGetProcessIoCounters     = modKernel32.NewProc("GetProcessIoCounters")
	modPsapi                     = syscall.NewLazyDLL("psapi.dll")
	procGetProcessMemoryInfo     = modPsapi.NewProc("GetProcessMemoryInfo")
)

func filetimeToMs(ft syscall.Filetime) float64 {
	// FILETIME is in 100-nanosecond intervals.
	v := (uint64(ft.HighDateTime) << 32) | uint64(ft.LowDateTime)
	return float64(v) / 10000.0
}

func readProcMetrics() procMetrics {
	m := procMetrics{
		CPUMs:               -1,
		WorkingSetBytes:     -1,
		PeakWorkingSetBytes: -1,
		IOReadBytes:         -1,
		IOWriteBytes:        -1,
	}

	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	m.GoHeapAllocBytes = int64(ms.HeapAlloc)
	m.GoTotalAllocBytes = int64(ms.TotalAlloc)
	m.GoNumGC = ms.NumGC

	h, err := syscall.GetCurrentProcess()
	if err != nil {
		return m
	}

	var creation, exit, kernel, user syscall.Filetime
	if err := syscall.GetProcessTimes(h, &creation, &exit, &kernel, &user); err == nil {
		m.CPUMs = filetimeToMs(kernel) + filetimeToMs(user)
	}

	var pmc processMemoryCounters
	pmc.CB = uint32(unsafe.Sizeof(pmc))
	if r1, _, _ := procGetProcessMemoryInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&pmc)), uintptr(pmc.CB)); r1 != 0 {
		m.WorkingSetBytes = int64(pmc.WorkingSetSize)
		m.PeakWorkingSetBytes = int64(pmc.PeakWorkingSetSize)
	}

	var ioc ioCounters
	if r1, _, _ := procGetProcessIoCounters.Call(uintptr(h), uintptr(unsafe.Pointer(&ioc))); r1 != 0 {
		m.IOReadBytes = int64(ioc.ReadTransferCount)
		m.IOWriteBytes = int64(ioc.WriteTransferCount)
	}

	return m
}
