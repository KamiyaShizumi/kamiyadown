package lan

import (
	"fmt"
	"math"
	"strings"
	"sync"

	"kamiyadown/task"
)

const (
	SpaceStatusSufficient   = "sufficient"
	SpaceStatusTight        = "tight"
	SpaceStatusInsufficient = "insufficient"
	SpaceStatusUnknown      = "unknown"

	SizeBasisKnown     = "known"
	SizeBasisEstimated = "estimated"
	SizeBasisUnknown   = "unknown"
)

var (
	diskSpaceMu              sync.RWMutex
	simulatedFreeBytes int64 = -1
	diskFreeSpaceFn          = osDiskFreeSpace
)

// SetSimulatedFreeBytes overrides OS free-space queries when bytes >= 0 (used only for isolated tests).
// Passing a negative value restores the platform free-space query.
func SetSimulatedFreeBytes(bytes int64) {
	diskSpaceMu.Lock()
	simulatedFreeBytes = bytes
	diskSpaceMu.Unlock()
}

// SetDiskFreeSpaceProviderForTest injects a custom free-space query and returns a restore function.
func SetDiskFreeSpaceProviderForTest(fn func(dir string) (int64, error)) func() {
	diskSpaceMu.Lock()
	prevFn := diskFreeSpaceFn
	prevSim := simulatedFreeBytes
	if fn != nil {
		diskFreeSpaceFn = fn
	}
	simulatedFreeBytes = -1
	diskSpaceMu.Unlock()
	return func() {
		diskSpaceMu.Lock()
		diskFreeSpaceFn = prevFn
		simulatedFreeBytes = prevSim
		diskSpaceMu.Unlock()
	}
}

func QueryDiskFreeSpace(dir string) (int64, error) {
	diskSpaceMu.RLock()
	sim := simulatedFreeBytes
	fn := diskFreeSpaceFn
	diskSpaceMu.RUnlock()
	if sim >= 0 {
		return sim, nil
	}
	return fn(dir)
}

type StagingSpaceItem struct {
	KnownBytes     int64  `json:"knownBytes,omitempty"`
	EstimatedBytes int64  `json:"estimatedBytes,omitempty"`
	DownloadType   string `json:"downloadType,omitempty"`
	OutputExt      string `json:"outputExt,omitempty"`
	IncludeDanmaku bool   `json:"includeDanmaku,omitempty"`
}

// StagingSpaceAssessment is sanitized for both local and LAN clients:
// it never includes host filesystem paths, drive letters, raw total disk capacity, or other tasks.
type StagingSpaceAssessment struct {
	Status                 string `json:"status"`
	StatusLabel            string `json:"statusLabel"`
	SizeBasis              string `json:"sizeBasis"`
	SizeBasisLabel         string `json:"sizeBasisLabel"`
	EstimatedOutputBytes   int64  `json:"estimatedOutputBytes"`
	RequiredPeakBytes      int64  `json:"requiredPeakBytes"`
	CanSubmit              bool   `json:"canSubmit"`
	DirectEligible         bool   `json:"directEligible"`
	DirectIneligibleReason string `json:"directIneligibleReason,omitempty"`
	LimitingFactor         string `json:"limitingFactor,omitempty"`
	Summary                string `json:"summary"`
	NextStep               string `json:"nextStep,omitempty"`
}

func spaceStatusLabel(status string) string {
	switch status {
	case SpaceStatusSufficient:
		return "空间足够"
	case SpaceStatusTight:
		return "可能不足"
	case SpaceStatusInsufficient:
		return "不足"
	default:
		return "暂时无法估算"
	}
}

func sizeBasisLabel(basis string) string {
	switch basis {
	case SizeBasisKnown:
		return "已知"
	case SizeBasisEstimated:
		return "估算"
	default:
		return "未知"
	}
}

func formatSpaceHuman(bytes int64) string {
	if bytes <= 0 {
		return "0 B"
	}
	if bytes < 1024 {
		return fmt.Sprintf("%d B", bytes)
	}
	if bytes < 1024*1024 {
		return fmt.Sprintf("%.1f KiB", float64(bytes)/1024.0)
	}
	if bytes < 1024*1024*1024 {
		return fmt.Sprintf("%.1f MiB", float64(bytes)/(1024.0*1024.0))
	}
	return fmt.Sprintf("%.2f GiB", float64(bytes)/(1024.0*1024.0*1024.0))
}

func clampInt64(v, lo, hi int64) int64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// ComputePeakStagingBytes estimates peak temporary disk usage during download + FFmpeg remux.
func ComputePeakStagingBytes(item StagingSpaceItem) (outputBytes, peakBytes int64, basis string) {
	switch {
	case item.KnownBytes > 0:
		outputBytes = item.KnownBytes
		basis = SizeBasisKnown
	case item.EstimatedBytes > 0:
		outputBytes = item.EstimatedBytes
		basis = SizeBasisEstimated
	default:
		return 0, 0, SizeBasisUnknown
	}
	muxOverhead := clampInt64(outputBytes/20, 64*1024, 8*1024*1024)
	var danmakuOverhead int64
	if item.IncludeDanmaku && strings.ToLower(strings.TrimSpace(item.DownloadType)) != "audio" {
		if outputBytes < 1024*1024 {
			danmakuOverhead = 256 * 1024
		} else {
			danmakuOverhead = 2 * 1024 * 1024
		}
	}
	peakBytes = outputBytes*2 + muxOverhead + danmakuOverhead
	return outputBytes, peakBytes, basis
}

// EstimateTaskMediaBytes derives known/estimated output bytes from task input fields or stream bitrates.
func EstimateTaskMediaBytes(t task.TaskInDB) (knownBytes, estimatedBytes int64) {
	if t.KnownBytes > 0 {
		return t.KnownBytes, 0
	}
	if t.EstimatedBytes > 0 {
		return 0, t.EstimatedBytes
	}
	if t.Duration <= 0 {
		return 0, 0
	}
	dt := strings.ToLower(strings.TrimSpace(t.DownloadType))
	if dt == "" {
		dt = "merge"
	}
	var totalBw int64
	if dt != "audio" && t.VideoBitrate > 0 {
		totalBw += int64(t.VideoBitrate)
	}
	if dt != "video" && t.AudioBitrate > 0 {
		totalBw += int64(t.AudioBitrate)
	}
	if totalBw <= 0 {
		return 0, 0
	}
	factor := 1.006
	switch strings.ToLower(t.EffectiveOutputExt()) {
	case ".mp4":
		factor = 1.008
	case ".mkv":
		factor = 1.004
	case ".m4a":
		factor = 1.006
	case ".flac":
		factor = 1.002
	}
	est := int64(math.Round(float64(t.Duration) * (float64(totalBw) / 8.0) * factor))
	if est < 0 {
		est = 0
	}
	return 0, est
}

type stagingReservation struct {
	peakBytes int64
	unknown   bool
}

type StagingReservationLedger struct {
	mu               sync.Mutex
	nextToken        uint64
	pendingBatches   map[uint64][]stagingReservation
	taskReservations map[int64]stagingReservation
}

func NewStagingReservationLedger() *StagingReservationLedger {
	return &StagingReservationLedger{
		pendingBatches:   make(map[uint64][]stagingReservation),
		taskReservations: make(map[int64]stagingReservation),
	}
}

var GlobalStagingReservations = NewStagingReservationLedger()

func init() {
	task.AddTerminalHook(func(taskID int64) {
		GlobalStagingReservations.Release(taskID)
		GlobalManager.InvalidateStagingCache()
	})
}

func (l *StagingReservationLedger) totalReservedLocked() (reservedBytes int64, unknownCount int) {
	for _, batch := range l.pendingBatches {
		for _, r := range batch {
			reservedBytes += r.peakBytes
			if r.unknown {
				unknownCount++
			}
		}
	}
	for _, r := range l.taskReservations {
		reservedBytes += r.peakBytes
		if r.unknown {
			unknownCount++
		}
	}
	return reservedBytes, unknownCount
}

func (l *StagingReservationLedger) TotalReserved() (reservedBytes int64, unknownCount int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.totalReservedLocked()
}

func (l *StagingReservationLedger) assessLocked(downloadFolder string, stageMaxMB int, items []StagingSpaceItem) (StagingSpaceAssessment, []int64, []string) {
	if stageMaxMB <= 0 {
		stageMaxMB = 2048
	}
	stageDir := StageDir(downloadFolder)
	diskFree, diskErr := QueryDiskFreeSpace(stageDir)
	stageUsed, _, usageErr := StagingUsage(downloadFolder)
	activeReserved, activeUnknown := l.totalReservedLocked()

	capBytes := int64(stageMaxMB) * 1024 * 1024
	quotaAvail := capBytes - stageUsed - activeReserved
	diskOK := diskErr == nil && diskFree >= 0
	diskAvail := diskFree - activeReserved

	effectiveAvail := quotaAvail
	limitingFactor := "quota"
	if diskOK && diskAvail <= quotaAvail {
		effectiveAvail = diskAvail
		limitingFactor = "disk"
	}

	perItemPeak := make([]int64, len(items))
	perItemBasis := make([]string, len(items))
	var totalOutput, totalPeak int64
	hasUnknown := len(items) == 0
	hasEstimated := false
	allKnown := len(items) > 0
	directEligible := len(items) > 0
	directReason := ""

	for i, item := range items {
		outB, peakB, basis := ComputePeakStagingBytes(item)
		perItemPeak[i] = peakB
		perItemBasis[i] = basis
		totalOutput += outB
		totalPeak += peakB
		switch basis {
		case SizeBasisKnown:
			// keep allKnown as-is
		case SizeBasisEstimated:
			hasEstimated = true
			allKnown = false
		default:
			hasUnknown = true
			allKnown = false
		}
		if directEligible {
			if err := ValidateDirectMode(item.DownloadType, item.OutputExt, item.IncludeDanmaku); err != nil {
				directEligible = false
				directReason = err.Error()
			}
		}
	}

	sizeBasis := SizeBasisUnknown
	switch {
	case hasUnknown:
		sizeBasis = SizeBasisUnknown
	case allKnown:
		sizeBasis = SizeBasisKnown
	case hasEstimated:
		sizeBasis = SizeBasisEstimated
	}

	var margin int64
	if totalPeak > 0 {
		switch sizeBasis {
		case SizeBasisKnown:
			margin = clampInt64(totalPeak/10, 64*1024, 32*1024*1024)
		case SizeBasisEstimated:
			margin = clampInt64(totalPeak/4, 128*1024, 64*1024*1024)
		}
		if maxMargin := totalPeak / 2; margin > maxMargin {
			margin = maxMargin
		}
	}

	a := StagingSpaceAssessment{
		SizeBasis:              sizeBasis,
		SizeBasisLabel:         sizeBasisLabel(sizeBasis),
		EstimatedOutputBytes:   totalOutput,
		RequiredPeakBytes:      totalPeak,
		DirectEligible:         directEligible,
		DirectIneligibleReason: directReason,
		LimitingFactor:         limitingFactor,
	}

	limitLabel := "主机暂存配额"
	if limitingFactor == "disk" {
		limitLabel = "主机可用磁盘空间"
	}

	diskExhausted := diskOK && diskAvail <= 0
	quotaExhausted := quotaAvail <= 0
	knownInsufficient := totalPeak > 0 && ((diskOK && totalPeak > diskAvail) || totalPeak > quotaAvail)

	switch {
	case diskExhausted || quotaExhausted || knownInsufficient:
		a.Status = SpaceStatusInsufficient
		a.CanSubmit = false
		if totalPeak > 0 {
			a.Summary = fmt.Sprintf("%s不足（%s成品约 %s，含混流临时峰值约 %s）。",
				limitLabel, a.SizeBasisLabel, formatSpaceHuman(totalOutput), formatSpaceHuman(totalPeak))
		} else {
			a.Summary = fmt.Sprintf("%s不足，无法启动新的主机暂存任务。", limitLabel)
		}
		if directEligible {
			a.NextStep = "请先清理主机空间或旧暂存后再试，也可主动改选「直传」（不留主机副本）。"
		} else {
			a.NextStep = "请先清理主机空间、旧暂存或降低画质后再试；当前选项暂不支持直传。"
		}

	case sizeBasis == SizeBasisUnknown || !diskOK || usageErr != nil:
		a.Status = SpaceStatusUnknown
		a.CanSubmit = true
		if !diskOK || usageErr != nil {
			a.Summary = "暂时无法读取主机剩余空间，将允许降级提交。"
		} else {
			a.Summary = "媒体体积暂时无法估算（缺少码率或文件大小），将允许降级提交。"
		}
		a.NextStep = "写入途中若空间不足，任务会正常中止并仅释放本任务临时占用，不会删除已有文件。"

	case effectiveAvail < totalPeak+margin || activeUnknown > 0:
		a.Status = SpaceStatusTight
		a.CanSubmit = true
		if activeUnknown > 0 {
			a.Summary = fmt.Sprintf("主机空间余量可能不足（%s成品约 %s，含混流峰值约 %s；另有并发任务体积未知）。",
				a.SizeBasisLabel, formatSpaceHuman(totalOutput), formatSpaceHuman(totalPeak))
		} else {
			a.Summary = fmt.Sprintf("%s余量偏紧（%s成品约 %s，含混流峰值约 %s）。",
				limitLabel, a.SizeBasisLabel, formatSpaceHuman(totalOutput), formatSpaceHuman(totalPeak))
		}
		if directEligible {
			a.NextStep = "可继续暂存，若担心中途空间不足，建议先清理空间或主动改选「直传」。"
		} else {
			a.NextStep = "可继续暂存，若担心中途空间不足，建议先清理旧暂存或降低画质。"
		}

	default:
		a.Status = SpaceStatusSufficient
		a.CanSubmit = true
		a.Summary = fmt.Sprintf("%s充足（%s成品约 %s，含混流临时峰值约 %s）。",
			limitLabel, a.SizeBasisLabel, formatSpaceHuman(totalOutput), formatSpaceHuman(totalPeak))
	}

	a.StatusLabel = spaceStatusLabel(a.Status)
	return a, perItemPeak, perItemBasis
}

func (l *StagingReservationLedger) Assess(downloadFolder string, stageMaxMB int, items []StagingSpaceItem) StagingSpaceAssessment {
	l.mu.Lock()
	defer l.mu.Unlock()
	a, _, _ := l.assessLocked(downloadFolder, stageMaxMB, items)
	return a
}

// TryReserveBatch atomically checks available space (minus already-reserved concurrent staging)
// and reserves capacity for the entire batch before database insertion.
func (l *StagingReservationLedger) TryReserveBatch(downloadFolder string, stageMaxMB int, items []StagingSpaceItem) (token uint64, perItemPeak []int64, perItemBasis []string, assessment StagingSpaceAssessment, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	assessment, perItemPeak, perItemBasis = l.assessLocked(downloadFolder, stageMaxMB, items)
	if !assessment.CanSubmit {
		return 0, perItemPeak, perItemBasis, assessment, false
	}
	entries := make([]stagingReservation, len(items))
	for i := range items {
		entries[i] = stagingReservation{
			peakBytes: perItemPeak[i],
			unknown:   perItemBasis[i] == SizeBasisUnknown,
		}
	}
	l.nextToken++
	token = l.nextToken
	l.pendingBatches[token] = entries
	return token, perItemPeak, perItemBasis, assessment, true
}

func (l *StagingReservationLedger) CommitBatch(token uint64, taskIDs []int64) {
	if token == 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	entries, exists := l.pendingBatches[token]
	if !exists {
		return
	}
	delete(l.pendingBatches, token)
	for i, id := range taskIDs {
		if id <= 0 || i >= len(entries) {
			continue
		}
		l.taskReservations[id] = entries[i]
	}
}

func (l *StagingReservationLedger) CancelBatch(token uint64) {
	if token == 0 {
		return
	}
	l.mu.Lock()
	delete(l.pendingBatches, token)
	l.mu.Unlock()
}

func (l *StagingReservationLedger) Release(taskID int64) bool {
	if taskID <= 0 {
		return false
	}
	l.mu.Lock()
	_, existed := l.taskReservations[taskID]
	if existed {
		delete(l.taskReservations, taskID)
	}
	l.mu.Unlock()
	return existed
}

func (l *StagingReservationLedger) ResetForTest() {
	l.mu.Lock()
	l.nextToken = 0
	l.pendingBatches = make(map[uint64][]stagingReservation)
	l.taskReservations = make(map[int64]stagingReservation)
	l.mu.Unlock()
}
