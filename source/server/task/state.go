package task

import (
	"kamiyadown/bilibili"
	"kamiyadown/util"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"math"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type TrackSnapshot struct {
	State                 string  `json:"state"`
	Progress              float64 `json:"progress"`
	Downloaded            int64   `json:"downloaded"`
	Total                 int64   `json:"total"`
	Speed                 float64 `json:"speed"`
	Known                 bool    `json:"known"`
	Connections           int     `json:"connections"`
	ConfiguredConnections int     `json:"configuredConnections,omitempty"`
	EffectiveConnections  int     `json:"effectiveConnections,omitempty"`
	ThrottleReason        string  `json:"throttleReason,omitempty"`
	CooldownUntil         string  `json:"cooldownUntil,omitempty"`
	ChunksDone            int     `json:"chunksDone"`
	ChunksTotal           int     `json:"chunksTotal"`
	Host                  string  `json:"host,omitempty"`
	Codec                 string  `json:"codec,omitempty"`
	Label                 string  `json:"label,omitempty"`
	Bitrate               int     `json:"bitrate,omitempty"`
	Retries               int     `json:"retries"`
}

type MergeSnapshot struct {
	State     string  `json:"state"`
	Progress  float64 `json:"progress"`
	Speed     string  `json:"speed,omitempty"`
	OutTime   string  `json:"outTime,omitempty"`
	Container string  `json:"container,omitempty"`
}

type DanmakuSnapshot struct {
	State         string  `json:"state"` // waiting | fetching | converting | done | empty | error
	Progress      float64 `json:"progress"`
	DoneSegs      int     `json:"doneSegs"`
	TotalSegs     int     `json:"totalSegs"`
	TotalCount    int     `json:"totalCount"`
	AdvancedCount int     `json:"advancedCount"`
	Mode          string  `json:"mode,omitempty"` // embedded | sidecar
	Message       string  `json:"message,omitempty"`
}

type Task struct {
	TaskInDB
	persistMu     sync.Mutex
	mu            sync.RWMutex
	AudioProgress float64
	VideoProgress float64
	MergeProgress float64
	phase         string
	speed         float64
	downloaded    int64
	total         int64
	sampledAt     time.Time
	startedAt     time.Time
	audioTrack            *TrackSnapshot
	videoTrack            *TrackSnapshot
	mergeStage            *MergeSnapshot
	danmakuTrack          *DanmakuSnapshot
	configuredConnections int
	throttleEffective     int
	throttleReason        string
	throttleUntil         time.Time
	ctx                   context.Context
	cancel         context.CancelFunc
	canceledByUser bool
}

type Snapshot struct {
	TaskInDB
	AudioProgress     float64          `json:"audioProgress"`
	VideoProgress     float64          `json:"videoProgress"`
	MergeProgress     float64          `json:"mergeProgress"`
	Phase             string           `json:"phase"`
	DownloadSpeed     float64          `json:"downloadSpeed"`
	DownloadedBytes   int64            `json:"downloadedBytes"`
	TotalBytes        int64            `json:"totalBytes"`
	ProgressKnown     bool             `json:"progressKnown"`
	AudioTrack        *TrackSnapshot   `json:"audioTrack,omitempty"`
	VideoTrack        *TrackSnapshot   `json:"videoTrack,omitempty"`
	MergeStage        *MergeSnapshot   `json:"mergeStage,omitempty"`
	DanmakuTrack      *DanmakuSnapshot `json:"danmakuTrack,omitempty"`
	AvgSpeed              float64          `json:"avgSpeed"`
	ETASeconds            int              `json:"etaSeconds"`
	ElapsedSeconds        int              `json:"elapsedSeconds"`
	ActiveConnections     int              `json:"activeConnections"`
	ConfiguredConnections int              `json:"configuredConnections,omitempty"`
	EffectiveConnections  int              `json:"effectiveConnections,omitempty"`
	ThrottleReason        string           `json:"throttleReason,omitempty"`
	CooldownUntil         string           `json:"cooldownUntil,omitempty"`
	ErrorMessage          string           `json:"errorMessage,omitempty"`
}

var GlobalTaskList = []*Task{}
var GlobalTaskMux sync.Mutex
var taskWorkers sync.WaitGroup
var stopping bool
var GlobalDownloadSem = util.NewSemaphore(3)
var GlobalMergeSem = util.NewSemaphore(3)
const GlobalMediaConnLimit = 24
var GlobalMediaConnSem = util.NewSemaphore(GlobalMediaConnLimit)
var downloadThreads atomic.Int32
var terminalHooksMu sync.RWMutex
var terminalHooks []func(int64)

// AddTerminalHook registers a callback invoked when a task goroutine finishes (success, error, or cancel).
func AddTerminalHook(fn func(int64)) {
	if fn == nil {
		return
	}
	terminalHooksMu.Lock()
	terminalHooks = append(terminalHooks, fn)
	terminalHooksMu.Unlock()
}

func notifyTerminalHooks(taskID int64) {
	terminalHooksMu.RLock()
	hooks := append(([]func(int64))(nil), terminalHooks...)
	terminalHooksMu.RUnlock()
	for _, fn := range hooks {
		fn(taskID)
	}
}

func init() {
	downloadThreads.Store(4)
}

func SetDownloadThreads(n int) {
	if n < 1 {
		n = 1
	} else if n > 16 {
		n = 16
	}
	downloadThreads.Store(int32(n))
}

func GetDownloadThreads() int {
	return int(downloadThreads.Load())
}

// ActiveCount returns the number of tasks currently waiting or running in memory.
func ActiveCount() int {
	GlobalTaskMux.Lock()
	defer GlobalTaskMux.Unlock()
	n := 0
	for _, t := range GlobalTaskList {
		t.mu.RLock()
		st := t.Status
		ph := t.phase
		t.mu.RUnlock()
		if st == "done" || st == "error" || st == "canceled" {
			continue
		}
		if st == "waiting" || st == "running" || ph == "waiting" || ph == "audio" || ph == "video" || ph == "merge" {
			n++
		}
	}
	return n
}

// UpdateOwnerSession updates the in-memory owner session for a single recovered task.
func UpdateOwnerSession(taskID int64, ownerSession string) {
	GlobalTaskMux.Lock()
	for _, t := range GlobalTaskList {
		if t.ID == taskID {
			t.mu.Lock()
			t.OwnerSession = ownerSession
			t.mu.Unlock()
			break
		}
	}
	GlobalTaskMux.Unlock()
}

func SetMaxConcurrentDownloads(n int) {
	if n < 1 {
		n = 1
	} else if n > 8 {
		n = 8
	}
	GlobalDownloadSem.SetLimit(n)
}

func (t *Task) context() context.Context {
	t.mu.RLock()
	ctx := t.ctx
	t.mu.RUnlock()
	if ctx != nil {
		return ctx
	}
	return context.Background()
}

func (t *Task) cancelExecution() {
	t.mu.RLock()
	cancelFn := t.cancel
	t.mu.RUnlock()
	if cancelFn != nil {
		cancelFn()
	}
}

func (t *Task) initTracksLocked() {
	if t.DownloadType != "video" && t.audioTrack == nil {
		t.audioTrack = &TrackSnapshot{
			State:   "waiting",
			Known:   true,
			Codec:   t.AudioCodec,
			Label:   t.AudioLabel,
			Bitrate: t.AudioBitrate,
		}
	}
	if t.DownloadType != "audio" && t.videoTrack == nil {
		t.videoTrack = &TrackSnapshot{
			State:   "waiting",
			Known:   true,
			Codec:   t.VideoCodec,
			Label:   t.VideoLabel,
			Bitrate: t.VideoBitrate,
		}
	}
	if t.mergeStage == nil {
		t.mergeStage = &MergeSnapshot{
			State:     "waiting",
			Container: strings.TrimPrefix(strings.ToUpper(t.EffectiveOutputExt()), "."),
		}
	}
	if t.IncludeDanmaku && t.DownloadType != "audio" && t.danmakuTrack == nil {
		mode := "sidecar"
		if t.EffectiveOutputExt() == ".mkv" {
			mode = "embedded"
		}
		t.danmakuTrack = &DanmakuSnapshot{
			State: "waiting",
			Mode:  mode,
		}
	}
}

func (t *Task) trackLocked(media string) *TrackSnapshot {
	t.initTracksLocked()
	if media == "audio" {
		return t.audioTrack
	}
	return t.videoTrack
}

func isTerminalStatus(status TaskStatus) bool {
	return status == "done" || status == "error" || status == "canceled"
}

func (t *Task) setPhase(phase string) {
	t.mu.Lock()
	if isTerminalStatus(t.Status) {
		t.mu.Unlock()
		return
	}
	t.phase, t.speed = phase, 0
	t.downloaded, t.total = 0, 0
	t.initTracksLocked()
	if phase == "waiting_merge" || phase == "merging" {
		if t.mergeStage != nil {
			t.mergeStage.State = phase
		}
	}
	t.mu.Unlock()
}

func (t *Task) setConfiguredConnections(n int) {
	t.mu.Lock()
	t.configuredConnections = n
	t.mu.Unlock()
}

// SetOriginThrottle records task-level origin rate-limit state (used by subtitle, danmaku, and direct paths).
func (t *Task) SetOriginThrottle(configured, effective int, reason string, cooldownUntil time.Time) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if configured > 0 && t.configuredConnections == 0 {
		t.configuredConnections = configured
	}
	t.throttleEffective = effective
	t.throttleReason = reason
	if !cooldownUntil.IsZero() && bilibili.ThrottleNow().Before(cooldownUntil) {
		t.throttleUntil = cooldownUntil
	} else {
		t.throttleUntil = time.Time{}
	}
}

// ReportTaskOriginThrottle updates origin rate-limit telemetry on an active task by ID.
func ReportTaskOriginThrottle(taskID int64, configured, effective int, reason string, cooldownUntil time.Time) {
	if taskID <= 0 {
		return
	}
	GlobalTaskMux.Lock()
	var target *Task
	for _, tk := range GlobalTaskList {
		if tk.ID == taskID {
			target = tk
			break
		}
	}
	GlobalTaskMux.Unlock()
	if target != nil {
		target.SetOriginThrottle(configured, effective, reason, cooldownUntil)
	}
}

const maxTaskThrottleOutcomes = 512

type taskThrottleOutcome struct {
	ConfiguredConnections int
	EffectiveConnections  int
	ThrottleReason        string
	CooldownUntil         string
	DirectDualTrackAbort  bool
	UpdatedAt             time.Time
}

var (
	taskThrottleOutcomesMu sync.RWMutex
	taskThrottleOutcomes   = make(map[int64]taskThrottleOutcome)
)

func sanitizeThrottleReason(reason string) string {
	s := strings.TrimSpace(reason)
	if s == "" {
		return ""
	}
	cleaned, untrusted := redactSensitiveText(s)
	if untrusted {
		return "上游限流（细节已隐藏）"
	}
	return truncateRunes(cleaned, 200)
}

// RecordTaskThrottleOutcome stores a bounded, sanitized per-task throttle outcome
// (used especially by direct-stream tasks that do not reside in GlobalTaskList).
// CooldownUntil is retained even after expiry so the UI can distinguish an expired
// cooldown from a non-throttled failure without falsely claiming auto-resume.
func RecordTaskThrottleOutcome(taskID int64, configured, effective int, reason string, cooldownUntil time.Time, directDualTrackAbort bool) {
	if taskID <= 0 {
		return
	}
	cleanReason := sanitizeThrottleReason(reason)
	untilStr := ""
	if !cooldownUntil.IsZero() {
		untilStr = cooldownUntil.UTC().Format(time.RFC3339Nano)
	}
	now := time.Now()
	taskThrottleOutcomesMu.Lock()
	defer taskThrottleOutcomesMu.Unlock()
	if prev, ok := taskThrottleOutcomes[taskID]; ok {
		if configured <= 0 {
			configured = prev.ConfiguredConnections
		}
		if effective <= 0 {
			effective = prev.EffectiveConnections
		}
		if cleanReason == "" {
			cleanReason = prev.ThrottleReason
		}
		if untilStr == "" {
			untilStr = prev.CooldownUntil
		}
		directDualTrackAbort = directDualTrackAbort || prev.DirectDualTrackAbort
	} else if len(taskThrottleOutcomes) >= maxTaskThrottleOutcomes {
		var oldestID int64
		var oldestAt time.Time
		first := true
		for id, entry := range taskThrottleOutcomes {
			if first || entry.UpdatedAt.Before(oldestAt) {
				oldestID = id
				oldestAt = entry.UpdatedAt
				first = false
			}
		}
		if !first {
			delete(taskThrottleOutcomes, oldestID)
		}
	}
	taskThrottleOutcomes[taskID] = taskThrottleOutcome{
		ConfiguredConnections: configured,
		EffectiveConnections:  effective,
		ThrottleReason:        cleanReason,
		CooldownUntil:         untilStr,
		DirectDualTrackAbort:  directDualTrackAbort,
		UpdatedAt:             now,
	}
}

// ApplyThrottleOutcomes enriches task list rows with recorded throttle metadata.
// Non-running tasks always report ActiveConnections = 0.
func ApplyThrottleOutcomes(tasks []TaskInDB) {
	if len(tasks) == 0 {
		return
	}
	taskThrottleOutcomesMu.RLock()
	defer taskThrottleOutcomesMu.RUnlock()
	if len(taskThrottleOutcomes) == 0 {
		return
	}
	for i := range tasks {
		out, ok := taskThrottleOutcomes[tasks[i].ID]
		if !ok {
			continue
		}
		tasks[i].ConfiguredConnections = out.ConfiguredConnections
		tasks[i].EffectiveConnections = out.EffectiveConnections
		tasks[i].ThrottleReason = out.ThrottleReason
		tasks[i].CooldownUntil = out.CooldownUntil
		tasks[i].DirectDualTrackAbort = out.DirectDualTrackAbort
		if tasks[i].Status != "running" {
			tasks[i].ActiveConnections = 0
		}
	}
}

func ClearTaskThrottleOutcome(taskID int64) {
	if taskID <= 0 {
		return
	}
	taskThrottleOutcomesMu.Lock()
	delete(taskThrottleOutcomes, taskID)
	taskThrottleOutcomesMu.Unlock()
}

func (t *Task) setTrackThrottle(media string, configured, effective int, reason string, cooldownUntil time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if configured > 0 {
		t.configuredConnections = configured
	}
	tr := t.trackLocked(media)
	if tr == nil {
		return
	}
	if configured > 0 {
		tr.ConfiguredConnections = configured
	}
	if effective > 0 {
		tr.EffectiveConnections = effective
	}
	tr.ThrottleReason = reason
	if !cooldownUntil.IsZero() && bilibili.ThrottleNow().Before(cooldownUntil) {
		tr.CooldownUntil = cooldownUntil.UTC().Format(time.RFC3339Nano)
	} else {
		tr.CooldownUntil = ""
	}
}

func (t *Task) setTrackMeta(media, host string, connections, chunksDone, chunksTotal, retries int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	tr := t.trackLocked(media)
	if tr == nil {
		return
	}
	if host != "" {
		tr.Host = host
	}
	if connections >= 0 {
		tr.Connections = connections
	}
	if chunksDone >= 0 {
		tr.ChunksDone = chunksDone
	}
	if chunksTotal >= 0 {
		tr.ChunksTotal = chunksTotal
	}
	if retries >= 0 {
		tr.Retries = retries
	}
}

func finitePercent(current, total int64) float64 {
	if total <= 0 {
		return 0
	}
	return math.Min(1, math.Max(0, float64(current)/float64(total)))
}

func (t *Task) reportDownload(media string, current, total int64, speed float64, at time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.startedAt.IsZero() {
		t.startedAt = at
	}
	t.sampledAt = at
	cleanSpeed := math.Max(0, speed)
	if math.IsNaN(cleanSpeed) || math.IsInf(cleanSpeed, 0) {
		cleanSpeed = 0
	}
	pct := finitePercent(current, total)
	tr := t.trackLocked(media)
	if tr != nil {
		tr.State = "downloading"
		tr.Downloaded = current
		tr.Total = total
		tr.Known = total > 0
		tr.Progress = pct
		tr.Speed = cleanSpeed
	}
	if media == "audio" {
		t.AudioProgress = pct
	} else {
		t.VideoProgress = pct
	}
	t.recomputeAggregateLocked(media, current, total, cleanSpeed)
}

func (t *Task) recomputeAggregateLocked(lastMedia string, lastCurrent, lastTotal int64, lastSpeed float64) {
	if isTerminalStatus(t.Status) {
		return
	}
	audioActive := t.audioTrack != nil && t.audioTrack.State == "downloading"
	videoActive := t.videoTrack != nil && t.videoTrack.State == "downloading"

	if audioActive && videoActive {
		t.phase = "video"
		t.speed = t.audioTrack.Speed + t.videoTrack.Speed
		t.downloaded = t.audioTrack.Downloaded + t.videoTrack.Downloaded
		if t.audioTrack.Known && t.videoTrack.Known && t.audioTrack.Total > 0 && t.videoTrack.Total > 0 {
			t.total = t.audioTrack.Total + t.videoTrack.Total
		} else {
			t.total = -1
		}
		return
	}
	if videoActive {
		t.phase = "video"
		t.speed = t.videoTrack.Speed
		t.downloaded = t.videoTrack.Downloaded
		t.total = t.videoTrack.Total
		return
	}
	if audioActive {
		t.phase = "audio"
		t.speed = t.audioTrack.Speed
		t.downloaded = t.audioTrack.Downloaded
		t.total = t.audioTrack.Total
		return
	}
	t.phase = lastMedia
	t.speed = lastSpeed
	t.downloaded = lastCurrent
	t.total = lastTotal
}

func (t *Task) completeDownload(media string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	tr := t.trackLocked(media)
	if tr != nil {
		tr.State = "done"
		tr.Progress = 1
		tr.Speed = 0
		tr.Connections = 0
		if tr.Total > 0 && tr.Downloaded < tr.Total {
			tr.Downloaded = tr.Total
		}
	}
	if media == "audio" {
		t.AudioProgress = 1
	} else {
		t.VideoProgress = 1
	}
	t.speed = 0
}

func (t *Task) reportDanmaku(state string, progress float64, doneSegs, totalSegs, totalCount, advCount int, mode, msg string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.initTracksLocked()
	if t.danmakuTrack == nil {
		t.danmakuTrack = &DanmakuSnapshot{}
	}
	t.danmakuTrack.State = state
	t.danmakuTrack.Progress = progress
	t.danmakuTrack.DoneSegs = doneSegs
	t.danmakuTrack.TotalSegs = totalSegs
	t.danmakuTrack.TotalCount = totalCount
	t.danmakuTrack.AdvancedCount = advCount
	if mode != "" {
		t.danmakuTrack.Mode = mode
	}
	if msg != "" {
		t.danmakuTrack.Message = msg
	}
}

func (t *Task) reportMerge(progress float64, speed, outTime string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.MergeProgress = progress
	t.initTracksLocked()
	t.mergeStage.State = "merging"
	t.mergeStage.Progress = progress
	if speed != "" {
		t.mergeStage.Speed = speed
	}
	if outTime != "" {
		t.mergeStage.OutTime = outTime
	}
}

func (t *Task) Snapshot() Snapshot {
	t.mu.RLock()
	defer t.mu.RUnlock()
	data := t.TaskInDB
	// Signed media URLs are unnecessary in progress responses.
	data.Audio, data.Video = "", ""
	data.AudioBackupURLs, data.VideoBackupURLs = nil, nil
	if t.Status != "waiting" {
		data.QueueHeld = false
	}

	speed := t.speed
	stale := time.Since(t.sampledAt) > 3*time.Second
	if t.Status != "running" || (t.phase != "audio" && t.phase != "video") || stale {
		speed = 0
	}

	var audioCopy *TrackSnapshot
	if t.audioTrack != nil {
		c := *t.audioTrack
		if t.Status != "running" || c.State != "downloading" || stale {
			c.Speed = 0
		}
		if t.Status != "running" {
			c.Connections = 0
		}
		audioCopy = &c
	}
	var videoCopy *TrackSnapshot
	if t.videoTrack != nil {
		c := *t.videoTrack
		if t.Status != "running" || c.State != "downloading" || stale {
			c.Speed = 0
		}
		if t.Status != "running" {
			c.Connections = 0
		}
		videoCopy = &c
	}
	var mergeCopy *MergeSnapshot
	if t.mergeStage != nil {
		c := *t.mergeStage
		mergeCopy = &c
	}
	var danmakuCopy *DanmakuSnapshot
	if t.danmakuTrack != nil {
		c := *t.danmakuTrack
		danmakuCopy = &c
	}

	activeConns := 0
	effectiveConns := 0
	throttleReason := ""
	var latestCooldown time.Time
	now := time.Now()
	var totalDownloaded, totalExpected int64
	knownAll := true
	collectThrottle := func(c *TrackSnapshot) {
		if c == nil {
			return
		}
		if c.CooldownUntil != "" {
			if parsed, err := time.Parse(time.RFC3339Nano, c.CooldownUntil); err == nil && now.Before(parsed) {
				if parsed.After(latestCooldown) {
					latestCooldown = parsed
				}
			} else {
				c.CooldownUntil = ""
			}
		}
		if t.Status != "running" {
			c.CooldownUntil = ""
		}
		if c.EffectiveConnections > 0 && (effectiveConns == 0 || c.EffectiveConnections < effectiveConns) {
			effectiveConns = c.EffectiveConnections
		}
		if c.ThrottleReason != "" && throttleReason == "" {
			throttleReason = c.ThrottleReason
		}
	}
	if audioCopy != nil {
		activeConns += audioCopy.Connections
		collectThrottle(audioCopy)
		totalDownloaded += audioCopy.Downloaded
		if audioCopy.Known && audioCopy.Total > 0 {
			totalExpected += audioCopy.Total
		} else if audioCopy.State == "downloading" {
			knownAll = false
		}
	}
	if videoCopy != nil {
		activeConns += videoCopy.Connections
		collectThrottle(videoCopy)
		totalDownloaded += videoCopy.Downloaded
		if videoCopy.Known && videoCopy.Total > 0 {
			totalExpected += videoCopy.Total
		} else if videoCopy.State == "downloading" {
			knownAll = false
		}
	}
	configuredConns := t.configuredConnections
	if t.throttleEffective > 0 && (effectiveConns == 0 || t.throttleEffective < effectiveConns) {
		effectiveConns = t.throttleEffective
	}
	if throttleReason == "" && t.throttleReason != "" {
		throttleReason = t.throttleReason
	}
	if !t.throttleUntil.IsZero() && now.Before(t.throttleUntil) && t.throttleUntil.After(latestCooldown) {
		latestCooldown = t.throttleUntil
	}
	if effectiveConns == 0 && configuredConns > 0 {
		effectiveConns = configuredConns
	}
	cooldownUntilStr := ""
	if !latestCooldown.IsZero() && t.Status == "running" {
		cooldownUntilStr = latestCooldown.UTC().Format(time.RFC3339Nano)
	}
	if t.Status != "running" && throttleReason == "" {
		cooldownUntilStr = ""
	}

	elapsed := 0
	avgSpeed := 0.0
	if !t.startedAt.IsZero() {
		elapsed = int(math.Max(0, time.Since(t.startedAt).Seconds()))
		if elapsed > 0 && totalDownloaded > 0 && (t.phase == "audio" || t.phase == "video") {
			avgSpeed = float64(totalDownloaded) / float64(elapsed)
		}
	}
	eta := 0
	if speed > 0 && knownAll && totalExpected > totalDownloaded {
		eta = int(math.Ceil(float64(totalExpected-totalDownloaded) / speed))
	}

	progressKnown := (t.phase == "merging" && t.Duration > 0) || t.total > 0
	return Snapshot{
		TaskInDB:          data,
		AudioProgress:     t.AudioProgress,
		VideoProgress:     t.VideoProgress,
		MergeProgress:     t.MergeProgress,
		Phase:             t.phase,
		DownloadSpeed:     speed,
		DownloadedBytes:   t.downloaded,
		TotalBytes:        t.total,
		ProgressKnown:     progressKnown,
		AudioTrack:        audioCopy,
		VideoTrack:        videoCopy,
		MergeStage:        mergeCopy,
		DanmakuTrack:      danmakuCopy,
		AvgSpeed:          avgSpeed,
		ETASeconds:            eta,
		ElapsedSeconds:        elapsed,
		ActiveConnections:     activeConns,
		ConfiguredConnections: configuredConns,
		EffectiveConnections:  effectiveConns,
		ThrottleReason:        throttleReason,
		CooldownUntil:         cooldownUntilStr,
		ErrorMessage:          t.ErrorMessage,
	}
}

func Snapshots() []Snapshot {
	GlobalTaskMux.Lock()
	tasks := append([]*Task(nil), GlobalTaskList...)
	GlobalTaskMux.Unlock()
	result := make([]Snapshot, 0, len(tasks))
	for _, t := range tasks {
		result = append(result, t.Snapshot())
	}
	return result
}

func pruneHistory() {
	GlobalTaskMux.Lock()
	defer GlobalTaskMux.Unlock()
	// Retain recent terminal states long enough for polling clients, while
	// keeping memory and response size independent of the application's age.
	keep := make([]*Task, 0, len(GlobalTaskList))
	completed := 0
	for i := len(GlobalTaskList) - 1; i >= 0; i-- {
		t := GlobalTaskList[i]
		t.mu.RLock()
		terminal := t.Status == "done" || t.Status == "error" || t.Status == "canceled"
		t.mu.RUnlock()
		if terminal {
			completed++
			if completed > 256 {
				continue
			}
		}
		keep = append(keep, t)
	}
	for left, right := 0, len(keep)-1; left < right; left, right = left+1, right-1 {
		keep[left], keep[right] = keep[right], keep[left]
	}
	GlobalTaskList = keep
}

func (t *Task) wasCanceledByUser() bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.canceledByUser
}

func FindActiveRetryKey(key, ownerSession string, restrictOwner bool) (id int64, status string, stageStatus string, ok bool) {
	if key == "" {
		return 0, "", "", false
	}
	GlobalTaskMux.Lock()
	tasks := append([]*Task(nil), GlobalTaskList...)
	GlobalTaskMux.Unlock()
	for _, t := range tasks {
		t.mu.RLock()
		active := t.Status == "waiting" || t.Status == "running"
		ownerMatch := !restrictOwner || t.OwnerSession == ownerSession
		rk := ""
		tid := t.ID
		st := string(t.Status)
		stageSt := t.StageStatus
		if active && ownerMatch {
			rk = t.RetryKey()
		}
		t.mu.RUnlock()
		if active && ownerMatch && rk == key {
			return tid, st, stageSt, true
		}
	}
	return 0, "", "", false
}

func HasActiveRetryKey(key string) bool {
	_, _, _, ok := FindActiveRetryKey(key, "", false)
	return ok
}

func overlayLiveTaskState(taskID int64, ownerSession string, restrictOwner bool) (status string, stageStatus string, ok bool) {
	GlobalTaskMux.Lock()
	defer GlobalTaskMux.Unlock()
	for _, t := range GlobalTaskList {
		if t.ID != taskID {
			continue
		}
		t.mu.RLock()
		match := !restrictOwner || t.OwnerSession == ownerSession
		st := string(t.Status)
		stageSt := t.StageStatus
		t.mu.RUnlock()
		if match {
			return st, stageSt, true
		}
		return "", "", false
	}
	return "", "", false
}

var ErrTaskForbidden = errors.New("无权操作其他设备或主机的任务")

type PrioritizeResult struct {
	TaskID        int64 `json:"taskId"`
	QueuePosition int   `json:"queuePosition"`
	QueuePriority int64 `json:"queuePriority"`
	AlreadyFirst  bool  `json:"alreadyFirst"`
}

// Prioritize moves a waiting non-direct task to the front of the download wait queue without preempting running tasks.
func Prioritize(db *sql.DB, id int64, ownerSession string, restrictOwner bool) (PrioritizeResult, error) {
	if id <= 0 {
		return PrioritizeResult{}, errors.New("请提供有效的任务编号")
	}
	GlobalTaskMux.Lock()
	var target *Task
	for _, t := range GlobalTaskList {
		if t.ID == id {
			target = t
			break
		}
	}
	GlobalTaskMux.Unlock()
	if target == nil {
		return PrioritizeResult{}, errors.New("该任务不在等待队列中或已结束")
	}

	target.mu.RLock()
	owner := target.OwnerSession
	status := target.Status
	mode := target.EffectiveDeliveryMode()
	curPrio := target.QueuePriority
	held := target.QueueHeld
	target.mu.RUnlock()

	if restrictOwner && owner != ownerSession {
		return PrioritizeResult{}, ErrTaskForbidden
	}
	if mode == "direct" {
		return PrioritizeResult{}, errors.New("直传任务在设备确认领取后开始，不参与后台等待队列")
	}
	if status != "waiting" {
		return PrioritizeResult{}, errors.New("该任务已在运行中或已结束，无法调整顺序")
	}
	if held {
		return PrioritizeResult{}, errors.New("该任务已暂缓排队，请先恢复排队再调整顺序")
	}

	prio, alreadyFirst, ok := GlobalDownloadSem.Promote(id)
	if !ok {
		target.mu.Lock()
		if target.Status != "waiting" {
			target.mu.Unlock()
			return PrioritizeResult{}, errors.New("该任务已开始运行或已结束，无法调整顺序")
		}
		if curPrio <= 0 {
			curPrio = 1
		}
		target.QueuePriority = curPrio
		prio = curPrio
		target.mu.Unlock()
		if db != nil {
			_ = UpdateQueuePriority(db, id, prio)
		}
		return PrioritizeResult{TaskID: id, QueuePosition: 1, QueuePriority: prio, AlreadyFirst: false}, nil
	}

	target.mu.Lock()
	target.QueuePriority = prio
	target.mu.Unlock()
	if db != nil {
		_ = UpdateQueuePriority(db, id, prio)
	}

	// Compute relative 1-based waiting position scoped to the caller's visible tasks.
	visiblePos := 0
	pos := 0
	GlobalTaskMux.Lock()
	owners := make(map[int64]string, len(GlobalTaskList))
	for _, t := range GlobalTaskList {
		t.mu.RLock()
		owners[t.ID] = t.OwnerSession
		t.mu.RUnlock()
	}
	GlobalTaskMux.Unlock()
	for _, w := range GlobalDownloadSem.WaitingEntries() {
		if w.Held {
			continue
		}
		if restrictOwner && owners[w.ID] != ownerSession {
			continue
		}
		pos++
		if w.ID == id {
			visiblePos = pos
			break
		}
	}
	return PrioritizeResult{
		TaskID:        id,
		QueuePosition: visiblePos,
		QueuePriority: prio,
		AlreadyFirst:  alreadyFirst,
	}, nil
}

type HoldResult struct {
	TaskID         int64 `json:"taskId"`
	QueueHeld      bool  `json:"queueHeld"`
	QueuePosition  int   `json:"queuePosition"`
	AlreadyInState bool  `json:"alreadyInState"`
}

func findTaskByID(id int64) *Task {
	GlobalTaskMux.Lock()
	defer GlobalTaskMux.Unlock()
	for _, t := range GlobalTaskList {
		if t.ID == id {
			return t
		}
	}
	return nil
}

// Hold pauses a waiting non-direct task without occupying a download slot.
// Running tasks cannot be held and will never be falsely reported as held.
func Hold(id int64, ownerSession string, restrictOwner bool) (HoldResult, error) {
	if id <= 0 {
		return HoldResult{}, errors.New("请提供有效的任务编号")
	}
	target := findTaskByID(id)
	if target == nil {
		return HoldResult{}, errors.New("该任务不在等待队列中或已结束")
	}
	target.mu.RLock()
	owner := target.OwnerSession
	status := target.Status
	mode := target.EffectiveDeliveryMode()
	target.mu.RUnlock()

	if restrictOwner && owner != ownerSession {
		return HoldResult{}, ErrTaskForbidden
	}
	if mode == "direct" {
		return HoldResult{}, errors.New("直传任务在设备确认领取后开始，不支持暂缓排队")
	}
	if status != "waiting" {
		return HoldResult{}, errors.New("该任务已在运行中或已结束，无法暂缓")
	}
	alreadyHeld, ok := GlobalDownloadSem.Hold(id)
	if !ok {
		return HoldResult{}, errors.New("该任务已拿到下载槽正在运行或已结束，无法暂缓")
	}
	target.mu.Lock()
	target.QueueHeld = true
	if target.Status == "waiting" {
		target.phase = "held"
	}
	target.mu.Unlock()
	return HoldResult{TaskID: id, QueueHeld: true, QueuePosition: 0, AlreadyInState: alreadyHeld}, nil
}

// Resume returns a held waiting task back to the active queue under its existing task ID.
func Resume(id int64, ownerSession string, restrictOwner bool) (HoldResult, error) {
	if id <= 0 {
		return HoldResult{}, errors.New("请提供有效的任务编号")
	}
	target := findTaskByID(id)
	if target == nil {
		return HoldResult{}, errors.New("该任务不在等待队列中或已结束")
	}
	target.mu.RLock()
	owner := target.OwnerSession
	status := target.Status
	mode := target.EffectiveDeliveryMode()
	target.mu.RUnlock()

	if restrictOwner && owner != ownerSession {
		return HoldResult{}, ErrTaskForbidden
	}
	if mode == "direct" {
		return HoldResult{}, errors.New("直传任务在设备确认领取后开始，无需恢复排队")
	}
	if status != "waiting" {
		return HoldResult{}, errors.New("该任务已在运行中或已结束，无需恢复排队")
	}
	alreadyWaiting, ok := GlobalDownloadSem.Resume(id)
	if !ok {
		return HoldResult{}, errors.New("该任务已拿到下载槽正在运行或已结束，无需恢复排队")
	}
	target.mu.Lock()
	target.QueueHeld = false
	if target.phase == "held" {
		target.phase = "waiting"
	}
	target.mu.Unlock()

	visiblePos := 0
	pos := 0
	GlobalTaskMux.Lock()
	owners := make(map[int64]string, len(GlobalTaskList))
	for _, t := range GlobalTaskList {
		t.mu.RLock()
		owners[t.ID] = t.OwnerSession
		t.mu.RUnlock()
	}
	GlobalTaskMux.Unlock()
	for _, w := range GlobalDownloadSem.WaitingEntries() {
		if w.Held {
			continue
		}
		if restrictOwner && owners[w.ID] != ownerSession {
			continue
		}
		pos++
		if w.ID == id {
			visiblePos = pos
			break
		}
	}
	return HoldResult{TaskID: id, QueueHeld: false, QueuePosition: visiblePos, AlreadyInState: alreadyWaiting}, nil
}

// ApplyQueuePositions populates relative 1-based QueuePosition, live QueuePriority, and QueueHeld for waiting tasks in list.
// Because callers pass owner-scoped slices for LAN sessions, no other user's tasks are ever counted or exposed.
func ApplyQueuePositions(list []TaskInDB) {
	if len(list) == 0 {
		return
	}
	idxByID := make(map[int64]int, len(list))
	for i := range list {
		list[i].QueuePosition = 0
		list[i].QueueHeld = false
		if list[i].Status == "waiting" && list[i].EffectiveDeliveryMode() != "direct" {
			idxByID[list[i].ID] = i
		}
	}
	if len(idxByID) == 0 {
		return
	}
	pos := 0
	for _, w := range GlobalDownloadSem.WaitingEntries() {
		if idx, ok := idxByID[w.ID]; ok {
			if w.Held {
				list[idx].QueueHeld = true
				list[idx].QueuePosition = 0
			} else {
				pos++
				list[idx].QueueHeld = false
				list[idx].QueuePosition = pos
			}
			if w.Priority > list[idx].QueuePriority {
				list[idx].QueuePriority = w.Priority
			}
		}
	}
}

// ApplySnapshotQueuePositions populates relative 1-based QueuePosition, live QueuePriority, and QueueHeld for snapshots in list.
func ApplySnapshotQueuePositions(list []Snapshot) {
	if len(list) == 0 {
		return
	}
	idxByID := make(map[int64]int, len(list))
	for i := range list {
		list[i].QueuePosition = 0
		list[i].QueueHeld = false
		if list[i].Status == "waiting" && list[i].EffectiveDeliveryMode() != "direct" {
			idxByID[list[i].ID] = i
		}
	}
	if len(idxByID) == 0 {
		return
	}
	pos := 0
	for _, w := range GlobalDownloadSem.WaitingEntries() {
		if idx, ok := idxByID[w.ID]; ok {
			if w.Held {
				list[idx].QueueHeld = true
				list[idx].QueuePosition = 0
				list[idx].Phase = "held"
			} else {
				pos++
				list[idx].QueueHeld = false
				list[idx].QueuePosition = pos
			}
			if w.Priority > list[idx].QueuePriority {
				list[idx].QueuePriority = w.Priority
			}
		}
	}
}

func Cancel(id int64) bool {
	GlobalTaskMux.Lock()
	var target *Task
	for _, t := range GlobalTaskList {
		if t.ID == id {
			target = t
			break
		}
	}
	GlobalTaskMux.Unlock()
	if target == nil {
		return false
	}
	target.mu.Lock()
	active := target.Status == "waiting" || target.Status == "running"
	cancelFn := target.cancel
	if active && cancelFn != nil {
		target.canceledByUser = true
	}
	target.mu.Unlock()
	if !active || cancelFn == nil {
		return false
	}
	cancelFn()
	return true
}

func Forget(id int64) {
	ClearTaskThrottleOutcome(id)
	GlobalTaskMux.Lock()
	defer GlobalTaskMux.Unlock()
	for i, t := range GlobalTaskList {
		if t.ID == id {
			GlobalTaskList = append(GlobalTaskList[:i], GlobalTaskList[i+1:]...)
			return
		}
	}
}

var (
	ErrTaskRowNotFound        = errors.New("task row not found")
	ErrTaskRowCountUnexpected = errors.New("unexpected task row count updated")
)

const PostCommitPersistFailureMsg = "输出文件已安全生成并保留，但任务完成状态持久化失败，请检查数据库或重启后核对。"

type postCommitStatusError struct {
	cause error
}

func (e *postCommitStatusError) Error() string {
	return PostCommitPersistFailureMsg
}

func (e *postCommitStatusError) Unwrap() error {
	return e.cause
}

func isMissingColumnError(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "no such column")
}

var (
	reRedactURL        = regexp.MustCompile(`(?i)\b(?:https?|wss?|ftp)://[^\s"'<>)\]}]+`)
	reRedactHeader     = regexp.MustCompile(`(?i)\b(?:set-cookie|cookie|authorization|proxy-authorization)\s*:\s*[^\r\n]+`)
	reRedactAuthScheme = regexp.MustCompile(`(?i)\b(?:bearer|basic)\s+[^\s"',;}\]]+`)
	reRedactJSONSecret = regexp.MustCompile(`(?i)"(sessdata|bili_jct|dedeuserid(?:__ckmd5)?|buvid[34]|access_token|refresh_token|access_key|csrf(?:_?token)?|qrcode_key|download_?token|recovery_?code|auth_key|api_?key|secret|password|passwd|token|sign|signature|cookie|authorization|session(?:_?id)?)"\s*:\s*(?:"(?:\\.|[^"\\])*"|[^,\}\]\s]+)`)
	reRedactKVSecret   = regexp.MustCompile(`(?i)\b(sessdata|bili_jct|dedeuserid(?:__ckmd5)?|buvid[34]|access_token|refresh_token|access_key|csrf(?:_?token)?|qrcode_key|download_?token|recovery_?code|auth_key|api_?key|secret|password|passwd|token|sign|signature|session(?:_?id)?)\s*=\s*[^\s&"',;}\]<>]+`)
	reRedactJWT        = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\b`)
	reRedactQuery      = regexp.MustCompile(`(?i)\?[a-z0-9_.\-%]+=[^\s"'<>)\]}]+`)
	reRedactOpaqueKV   = regexp.MustCompile(`=[A-Za-z0-9._\-+/=]{24,}`)
	reRedactSpaces     = regexp.MustCompile(`\s+`)
	reRedactDupCred    = regexp.MustCompile(`(\[已隐藏凭据\][\s,;:]*){2,}`)
	reHTTPCodeExplicit = regexp.MustCompile(`(?i)\bHTTP(?:/[0-9.]+)?\s+([45]\d{2})\b`)
	reHTTPCodeKnown    = regexp.MustCompile(`\b(401|403|404|429|500|502|503|504)\b`)
	rePlaceholderStrip = regexp.MustCompile(`\[已隐藏地址\]|\[已隐藏凭据\]|\[已隐藏参数\]`)
	reMeaningfulWord   = regexp.MustCompile(`[\p{L}\p{N}]{2,}`)
)

func truncateRunes(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes])
}

func redactSensitiveText(msg string) (cleaned string, untrusted bool) {
	if msg == "" {
		return "", false
	}
	s := strings.ReplaceAll(msg, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.TrimSpace(s)
	if s == "" {
		return "", false
	}

	s = reRedactURL.ReplaceAllString(s, "[已隐藏地址]")
	s = reRedactHeader.ReplaceAllString(s, "[已隐藏凭据]")
	s = reRedactAuthScheme.ReplaceAllString(s, "[已隐藏凭据]")
	s = reRedactJSONSecret.ReplaceAllString(s, "[已隐藏凭据]")
	s = reRedactKVSecret.ReplaceAllString(s, "[已隐藏凭据]")
	s = reRedactJWT.ReplaceAllString(s, "[已隐藏凭据]")
	s = reRedactQuery.ReplaceAllString(s, "[已隐藏参数]")
	s = reRedactDupCred.ReplaceAllString(s, "[已隐藏凭据] ")
	s = strings.TrimSpace(reRedactSpaces.ReplaceAllString(s, " "))

	lower := strings.ToLower(s)
	residualMarkers := []string{
		"://", "sessdata", "bili_jct", "dedeuserid", "access_token",
		"refresh_token", "cookie:", "authorization:", "set-cookie:",
	}
	for _, m := range residualMarkers {
		if strings.Contains(lower, m) {
			return s, true
		}
	}
	if strings.Contains(s, "{") && strings.Contains(s, "}") && strings.Contains(s, ":") {
		return s, true
	}
	if reRedactOpaqueKV.MatchString(s) {
		return s, true
	}
	stripped := strings.TrimSpace(rePlaceholderStrip.ReplaceAllString(s, " "))
	strippedLower := strings.ToLower(stripped)
	if stripped == "" || strippedLower == "fail" || strippedLower == "error" || !reMeaningfulWord.MatchString(stripped) {
		return s, true
	}
	return s, false
}

func extractSafeErrorCategory(raw string) (string, bool) {
	if m := reHTTPCodeExplicit.FindStringSubmatch(raw); len(m) == 2 {
		return fmt.Sprintf("请求失败（HTTP %s，细节已隐藏）", m[1]), true
	}
	if m := reHTTPCodeKnown.FindStringSubmatch(raw); len(m) == 2 {
		return fmt.Sprintf("请求失败（HTTP %s，细节已隐藏）", m[1]), true
	}
	lower := strings.ToLower(raw)
	if strings.Contains(lower, "timeout") || strings.Contains(lower, "deadline exceeded") || strings.Contains(raw, "超时") {
		return "网络请求超时（细节已隐藏）", true
	}
	for _, netMark := range []string{"connection refused", "connection reset", "no such host", "dial ", "tls", "eof", "network"} {
		if strings.Contains(lower, netMark) {
			return "网络错误（细节已隐藏）", true
		}
	}
	for _, dbMark := range []string{"sqlite", "database is locked", "database is closed", "sql:", "constraint failed", "task row not found", "nil database"} {
		if strings.Contains(lower, dbMark) {
			return "数据库状态持久化失败（已隐藏敏感细节）", true
		}
	}
	return "", false
}

func sanitizeTaskErrorMessage(msg string) string {
	if msg == "" {
		return ""
	}
	if msg == PostCommitPersistFailureMsg {
		return msg
	}
	cleaned, untrusted := redactSensitiveText(msg)
	if !untrusted {
		return truncateRunes(cleaned, 300)
	}
	if cat, ok := extractSafeErrorCategory(msg); ok {
		return cat
	}
	return "任务失败（细节已隐藏）"
}

func sanitizePersistenceMessage(msg string) string {
	if msg == "" {
		return ""
	}
	cleaned, untrusted := redactSensitiveText(msg)
	if untrusted {
		return "数据库状态持久化失败（已隐藏敏感细节）"
	}
	return truncateRunes(cleaned, 300)
}

func execSingleTaskRowUpdate(db *sql.DB, query string, args ...any) error {
	if db == nil {
		return errors.New("nil database handle")
	}
	res, err := db.Exec(query, args...)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrTaskRowNotFound
	}
	if affected != 1 {
		return fmt.Errorf("%w: %d", ErrTaskRowCountUnexpected, affected)
	}
	return nil
}

func ensureTaskRowExists(db *sql.DB, taskID int64) error {
	if db == nil {
		return errors.New("nil database handle")
	}
	var exists int
	err := db.QueryRow(`SELECT 1 FROM task WHERE id = ?`, taskID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrTaskRowNotFound
	}
	return err
}

func (t *Task) applyTerminalMemoryStateLocked(status TaskStatus, errMsg string) {
	t.Status = status
	if status == "done" || status == "error" || status == "canceled" {
		t.phase = string(status)
		t.speed = 0
		if t.audioTrack != nil {
			t.audioTrack.Connections = 0
			if (status == "error" || status == "canceled") && t.audioTrack.State == "downloading" {
				t.audioTrack.State = string(status)
			}
		}
		if t.videoTrack != nil {
			t.videoTrack.Connections = 0
			if (status == "error" || status == "canceled") && t.videoTrack.State == "downloading" {
				t.videoTrack.State = string(status)
			}
		}
		if t.mergeStage != nil {
			if status == "done" {
				t.mergeStage.State = "done"
				t.mergeStage.Progress = 1
			} else if t.mergeStage.State == "merging" || t.mergeStage.State == "waiting_merge" {
				t.mergeStage.State = string(status)
			}
		}
		if t.danmakuTrack != nil && status == "canceled" && (t.danmakuTrack.State == "fetching" || t.danmakuTrack.State == "converting" || t.danmakuTrack.State == "waiting") {
			t.danmakuTrack.State = "canceled"
		}
		if errMsg != "" {
			t.ErrorMessage = errMsg
		}
	}
}

func (t *Task) markPersistenceLostTerminal(errMsg string) {
	t.persistMu.Lock()
	defer t.persistMu.Unlock()
	t.mu.Lock()
	defer t.mu.Unlock()
	if !isTerminalStatus(t.Status) {
		t.applyTerminalMemoryStateLocked("error", sanitizeTaskErrorMessage(errMsg))
	}
}

func (t *Task) persistStageState(db *sql.DB, stageStatus string, stageBytes int64, stageExpiresAt string, errMsg string) error {
	t.persistMu.Lock()
	err := UpdateStageState(db, t.ID, stageStatus, stageBytes, stageExpiresAt, errMsg)
	if err == nil {
		t.mu.Lock()
		t.StageStatus = stageStatus
		t.StageBytes = stageBytes
		if stageExpiresAt != "" {
			t.StageExpiresAt = stageExpiresAt
		}
		t.mu.Unlock()
	}
	t.persistMu.Unlock()
	return err
}

func (t *Task) persistStageSpaceStatus(db *sql.DB, spaceStatus, sizeBasis string) error {
	t.persistMu.Lock()
	err := UpdateStageSpaceStatus(db, t.ID, spaceStatus, sizeBasis)
	if err == nil {
		t.mu.Lock()
		t.StageSpaceStatus = spaceStatus
		t.StageSizeBasis = sizeBasis
		t.mu.Unlock()
	}
	t.persistMu.Unlock()
	return err
}

func (t *Task) UpdateStatus(db *sql.DB, status TaskStatus, failures ...error) error {
	var errMsg string
	for _, failure := range failures {
		if failure != nil {
			errMsg = sanitizeTaskErrorMessage(failure.Error())
			break
		}
	}
	err := func() error {
		t.persistMu.Lock()
		defer t.persistMu.Unlock()
		t.mu.RLock()
		dmStatus := t.DanmakuStatus
		dmCount := t.DanmakuCount
		t.mu.RUnlock()

		var execErr error
		if errMsg != "" {
			execErr = execSingleTaskRowUpdate(db,
				`UPDATE task SET status = ?, error_message = ?, danmaku_status = ?, danmaku_count = ? WHERE id = ?`,
				status, errMsg, dmStatus, dmCount, t.ID,
			)
			if isMissingColumnError(execErr) {
				execErr = execSingleTaskRowUpdate(db, `UPDATE task SET status = ? WHERE id = ?`, status, t.ID)
			}
		} else {
			execErr = execSingleTaskRowUpdate(db,
				`UPDATE task SET status = ?, danmaku_status = ?, danmaku_count = ? WHERE id = ?`,
				status, dmStatus, dmCount, t.ID,
			)
			if isMissingColumnError(execErr) {
				execErr = execSingleTaskRowUpdate(db, `UPDATE task SET status = ? WHERE id = ?`, status, t.ID)
			}
		}
		if execErr != nil {
			return execErr
		}

		t.mu.Lock()
		t.applyTerminalMemoryStateLocked(status, errMsg)
		t.mu.Unlock()
		return nil
	}()
	if err != nil {
		return err
	}

	if status != "canceled" {
		for _, failure := range failures {
			if failure == nil {
				continue
			}
			safeMsg := sanitizeTaskErrorMessage(failure.Error())
			if logErr := util.CreateLog(db, fmt.Sprintf("Task-%d-Error: %s", t.ID, safeMsg)); logErr != nil {
				log.Printf("cannot persist task failure: %s", sanitizePersistenceMessage(logErr.Error()))
			}
		}
	}
	return nil
}

func Shutdown(ctx context.Context) error {
	GlobalTaskMux.Lock()
	stopping = true
	for _, t := range GlobalTaskList {
		t.cancelExecution()
	}
	GlobalTaskMux.Unlock()
	done := make(chan struct{})
	go func() { taskWorkers.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
