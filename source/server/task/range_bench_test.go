package task

import (
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"kamiyadown/bilibili"
	"kamiyadown/util"
	"math"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const r67Seed int64 = 20261223

func buildDeterministicPayload(size int, seed uint64) ([]byte, string) {
	buf := make([]byte, size)
	x := seed
	for i := 0; i < size; i += 8 {
		x += 0x9e3779b97f4a7c15
		z := x
		z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
		z = (z ^ (z >> 27)) * 0x94d049bb133111eb
		z = z ^ (z >> 31)
		rem := size - i
		if rem >= 8 {
			buf[i+0] = byte(z)
			buf[i+1] = byte(z >> 8)
			buf[i+2] = byte(z >> 16)
			buf[i+3] = byte(z >> 24)
			buf[i+4] = byte(z >> 32)
			buf[i+5] = byte(z >> 40)
			buf[i+6] = byte(z >> 48)
			buf[i+7] = byte(z >> 56)
		} else {
			for j := 0; j < rem; j++ {
				buf[i+j] = byte(z >> (uint(j) * 8))
			}
		}
	}
	sum := sha256.Sum256(buf)
	return buf, hex.EncodeToString(sum[:])
}

func fileSHA256(path string) (string, int64, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", 0, err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), int64(len(data)), nil
}

type r67ServerConfig struct {
	Payload            []byte
	ETag               string
	BaseRTT            time.Duration
	JitterMax          time.Duration
	PerConnBPS         int64
	SharedBPS          int64
	MaxInFlight429     int64 // >0: return 429 Retry-After: 1 when active connections exceed this
	InjectSingle429At  int64 // >0: inject one 429 Retry-After: 1 on this 1-based request number
	TruncateRangeCount int64 // >0: deterministically abort first N non-probe range responses at 50%
	TruncateSingleAt   int64 // >0: abort 1st full-stream (non-probe) response after N bytes
	Seed               int64
}

type r67Server struct {
	srv               *httptest.Server
	totalRequests     atomic.Int64
	range206Requests  atomic.Int64
	http429Count      atomic.Int64
	disconnectInjects atomic.Int64
	bytesServed       atomic.Int64
	inFlight          atomic.Int64
	peakInFlight      atomic.Int64
	reqSeq            atomic.Int64
	truncUsed         atomic.Int64
	singleTruncDone   atomic.Bool
	sharedLimiter     *sharedRateLimiter
	jitterMu          sync.Mutex
	rng               *rand.Rand
}

func newR67Server(cfg r67ServerConfig) *r67Server {
	s := &r67Server{
		sharedLimiter: newSharedRateLimiter(cfg.SharedBPS),
		rng:           rand.New(rand.NewSource(cfg.Seed)),
	}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seq := s.reqSeq.Add(1)
		s.totalRequests.Add(1)
		cur := s.inFlight.Add(1)
		defer s.inFlight.Add(-1)
		for {
			prev := s.peakInFlight.Load()
			if cur <= prev || s.peakInFlight.CompareAndSwap(prev, cur) {
				break
			}
		}

		// Deterministic RTT + uniform jitter delay.
		delay := cfg.BaseRTT
		if cfg.JitterMax > 0 {
			s.jitterMu.Lock()
			j := time.Duration(s.rng.Int63n(int64(cfg.JitterMax) + 1))
			s.jitterMu.Unlock()
			delay += j
		}
		if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-r.Context().Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}

		// Optional 429 injection.
		if (cfg.MaxInFlight429 > 0 && cur > cfg.MaxInFlight429) || (cfg.InjectSingle429At > 0 && seq == cfg.InjectSingle429At) {
			s.http429Count.Add(1)
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte("rate limited"))
			return
		}

		total := len(cfg.Payload)
		rngHeader := r.Header.Get("Range")
		ifRange := strings.TrimSpace(r.Header.Get("If-Range"))
		useRange := rngHeader != "" && (ifRange == "" || ifRange == cfg.ETag)

		start, end := 0, total-1
		isPartial := false
		if useRange {
			ps, pe, ok := parseRangeHeader(rngHeader, total)
			if !ok {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", total))
				http.Error(w, "invalid range", http.StatusRequestedRangeNotSatisfiable)
				return
			}
			start, end = ps, pe
			isPartial = true
		}

		slice := cfg.Payload[start : end+1]
		w.Header().Set("Accept-Ranges", "bytes")
		if cfg.ETag != "" {
			w.Header().Set("ETag", cfg.ETag)
		}
		if isPartial {
			s.range206Requests.Add(1)
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, total))
			w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
			w.WriteHeader(http.StatusPartialContent)
		} else {
			w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
			w.WriteHeader(http.StatusOK)
		}

		// Decide deterministic mid-stream truncation.
		abortAfter := -1
		isProbe := isPartial && start == 0 && len(slice) <= int(probeChunkBytes)
		if isPartial && !isProbe && cfg.TruncateRangeCount > 0 && len(slice) >= 512*1024 {
			if n := s.truncUsed.Add(1); n <= cfg.TruncateRangeCount {
				abortAfter = len(slice) / 2
			}
		} else if !isPartial && cfg.TruncateSingleAt > 0 && s.singleTruncDone.CompareAndSwap(false, true) {
			abortAfter = int(cfg.TruncateSingleAt)
		}

		perConn := newSharedRateLimiter(cfg.PerConnBPS)
		const writeChunk = 64 * 1024
		sent := 0
		for off := 0; off < len(slice); off += writeChunk {
			if r.Context().Err() != nil {
				return
			}
			stop := off + writeChunk
			if stop > len(slice) {
				stop = len(slice)
			}
			if abortAfter > 0 && stop >= abortAfter {
				stop = abortAfter
			}
			chunk := slice[off:stop]
			if perConn != nil {
				if err := perConn.wait(r.Context(), len(chunk)); err != nil {
					return
				}
			}
			if s.sharedLimiter != nil {
				if err := s.sharedLimiter.wait(r.Context(), len(chunk)); err != nil {
					return
				}
			}
			n, err := w.Write(chunk)
			s.bytesServed.Add(int64(n))
			sent += n
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			if err != nil {
				return
			}
			if abortAfter > 0 && sent >= abortAfter {
				s.disconnectInjects.Add(1)
				// Hard-close underlying TCP connection so client sees unexpected EOF / reset.
				if hj, ok := w.(http.Hijacker); ok {
					if conn, _, herr := hj.Hijack(); herr == nil {
						_ = conn.Close()
						return
					}
				}
				return
			}
		}
	}))
	return s
}

func (s *r67Server) close() {
	s.srv.Close()
}

// TestRangeBenchProdCapsEnforced verifies production caps remain strictly 16 per stream
// and 24 globally, and threads=1 executes strictly single-stream.
func TestRangeBenchProdCapsEnforced(t *testing.T) {
	if prodMaxDownloadThreads != 16 {
		t.Fatalf("expected prodMaxDownloadThreads=16, got %d", prodMaxDownloadThreads)
	}
	if maxDownloadThreads != 16 {
		t.Fatalf("expected default maxDownloadThreads=16, got %d", maxDownloadThreads)
	}
	if GlobalMediaConnLimit != 24 {
		t.Fatalf("expected GlobalMediaConnLimit=24, got %d", GlobalMediaConnLimit)
	}

	payload, wantSHA := buildDeterministicPayload(40*1024*1024, uint64(r67Seed))
	etag := `"r67-prodcap-40m"`
	srv := newR67Server(r67ServerConfig{
		Payload:    payload,
		ETag:       etag,
		BaseRTT:    2 * time.Millisecond,
		PerConnBPS: 20 * 1024 * 1024,
		Seed:       r67Seed,
	})
	defer srv.close()

	client := &bilibili.BiliClient{}
	dir := t.TempDir()

	// 1. threads=1 must stay strictly single-stream.
	tk1 := &Task{TaskInDB: TaskInDB{ID: 1, TaskInitOption: TaskInitOption{Folder: dir}}}
	if err := DownloadMediaWithOptions(client, []string{srv.srv.URL + "/cap1.bin"}, tk1, "video", DownloadOptions{Threads: 1}); err != nil {
		t.Fatalf("threads=1 download failed: %v", err)
	}
	if got := srv.peakInFlight.Load(); got != 1 {
		t.Fatalf("threads=1 expected peakInFlight=1, got %d", got)
	}
	gotSHA, gotLen, err := fileSHA256(filepath.Join(dir, "1.video"))
	if err != nil || gotLen != int64(len(payload)) || gotSHA != wantSHA {
		t.Fatalf("threads=1 integrity mismatch: len=%d sha=%s err=%v", gotLen, gotSHA, err)
	}

	// 2. threads=32 under untouched production caps must clamp to <= 16.
	srv.peakInFlight.Store(0)
	tk2 := &Task{TaskInDB: TaskInDB{ID: 2, TaskInitOption: TaskInitOption{Folder: dir}}}
	if err := DownloadMediaWithOptions(client, []string{srv.srv.URL + "/cap32.bin"}, tk2, "video", DownloadOptions{Threads: 32}); err != nil {
		t.Fatalf("threads=32 (clamped) download failed: %v", err)
	}
	if got := srv.peakInFlight.Load(); got > 16 {
		t.Fatalf("production cap violated: threads=32 achieved peakInFlight=%d (>16)", got)
	}
	if got := srv.peakInFlight.Load(); got < 8 {
		t.Fatalf("expected concurrent clamp around 16 on 40 MiB file, got peakInFlight=%d", got)
	}
	gotSHA, gotLen, err = fileSHA256(filepath.Join(dir, "2.video"))
	if err != nil || gotLen != int64(len(payload)) || gotSHA != wantSHA {
		t.Fatalf("threads=32 integrity mismatch: len=%d sha=%s err=%v", gotLen, gotSHA, err)
	}
}

type r67Row struct {
	Scenario            string  `json:"scenario"`
	Rep                 int     `json:"rep"`
	ThreadsConfig       int     `json:"threads_config"`
	PathMode            string  `json:"path_mode"`
	PayloadBytes        int64   `json:"payload_bytes"`
	Success             bool    `json:"success"`
	SHA256Match         bool    `json:"sha256_match"`
	WallMs              float64 `json:"wall_ms"`
	NetMiBs             float64 `json:"net_mib_s"`
	PeakActiveConns     int64   `json:"peak_active_conns"`
	TotalRequests       int64   `json:"total_requests"`
	Range206Requests    int64   `json:"range_206_requests"`
	RetryCount          int     `json:"retry_count"`
	HTTP429Count        int64   `json:"http_429_count"`
	DisconnectInjects   int64   `json:"disconnect_injects"`
	BytesServed         int64   `json:"bytes_served"`
	CPUMs               float64 `json:"cpu_ms"`
	WorkingSetBytes     int64   `json:"working_set_bytes"`
	PeakWorkingSetBytes int64   `json:"peak_working_set_bytes"`
	WinIOReadBytes      int64   `json:"win_io_read_bytes"`
	WinIOWriteBytes     int64   `json:"win_io_write_bytes"`
	GoHeapAllocBytes    int64   `json:"go_heap_alloc_bytes"`
	ErrorMsg            string  `json:"error_msg"`
}

type r67GroupSummary struct {
	Scenario             string  `json:"scenario"`
	ThreadsConfig        int     `json:"threads_config"`
	PathMode             string  `json:"path_mode"`
	N                    int     `json:"n"`
	SuccessCount         int     `json:"success_count"`
	WallMsP50            float64 `json:"wall_ms_p50"`
	WallMsP90            float64 `json:"wall_ms_p90"`
	WallMsMin            float64 `json:"wall_ms_min"`
	WallMsMax            float64 `json:"wall_ms_max"`
	NetMiBsP50           float64 `json:"net_mib_s_p50"`
	NetMiBsP10           float64 `json:"net_mib_s_p10"`
	PeakActiveConnsMed   float64 `json:"peak_active_conns_median"`
	TotalRequestsMed     float64 `json:"total_requests_median"`
	TotalRetries         int     `json:"total_retries"`
	TotalHTTP429         int64   `json:"total_http_429"`
	TotalDisconnects     int64   `json:"total_disconnects"`
	BytesAmplification   float64 `json:"bytes_amplification_median"`
	CPUMsP50             float64 `json:"cpu_ms_p50"`
	PeakWorkingSetMaxMiB float64 `json:"peak_working_set_max_mib"`
	WinIOWriteMiBMed     float64 `json:"win_io_write_mib_median"`
}

type r67Report struct {
	GeneratedAt    string            `json:"generated_at"`
	GoVersion      string            `json:"go_version"`
	GOOS           string            `json:"goos"`
	GOARCH         string            `json:"goarch"`
	NumCPU         int               `json:"num_cpu"`
	Seed           int64             `json:"seed"`
	ProdMaxThreads int               `json:"prod_max_threads"`
	ProdGlobalSem  int               `json:"prod_global_sem"`
	OverrideNote   string            `json:"override_note"`
	PercentileNote string            `json:"percentile_note"`
	IOCounterNote  string            `json:"io_counter_note"`
	ThreadLevels   []int             `json:"thread_levels"`
	Scenarios      []string          `json:"scenarios"`
	Summaries      []r67GroupSummary `json:"summaries"`
	Rows           []r67Row          `json:"rows"`
}

func percentileLinear(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	if len(sorted) == 1 {
		return sorted[0]
	}
	idx := p * float64(len(sorted)-1)
	lo := int(math.Floor(idx))
	hi := int(math.Ceil(idx))
	if lo == hi {
		return sorted[lo]
	}
	frac := idx - float64(lo)
	return sorted[lo]*(1-frac) + sorted[hi]*frac
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func round3(v float64) float64 {
	return math.Round(v*1000) / 1000
}

func scheduleOrder(base []int, rep int, rng *rand.Rand) []int {
	out := append([]int(nil), base...)
	switch rep % 3 {
	case 0:
		return out
	case 1:
		for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
			out[i], out[j] = out[j], out[i]
		}
		return out
	default:
		rng.Shuffle(len(out), func(i, j int) {
			out[i], out[j] = out[j], out[i]
		})
		return out
	}
}

func TestRangeConcurrencyBenchmarkSuite(t *testing.T) {
	if os.Getenv("KAMIYADOWN_RUN_R67_BENCH") != "1" {
		t.Skip("set KAMIYADOWN_RUN_R67_BENCH=1 to run r67 range concurrency benchmark")
	}

	outDir := strings.TrimSpace(os.Getenv("KAMIYADOWN_BENCH_OUT"))
	if outDir == "" {
		outDir = t.TempDir()
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatalf("mkdir outDir: %v", err)
	}

	// Deterministic payloads built once in memory.
	payload4M, sha4M := buildDeterministicPayload(4*1024*1024, uint64(r67Seed+1))
	payload32M, sha32M := buildDeterministicPayload(32*1024*1024, uint64(r67Seed+2))
	payload64M, sha64M := buildDeterministicPayload(64*1024*1024, uint64(r67Seed+3))

	type scenarioDef struct {
		name    string
		payload []byte
		wantSHA string
		etag    string
		reps    int
		cfgFn   func(threads int, rep int) r67ServerConfig
	}

	scenarios := []scenarioDef{
		{
			name:    "S1_small_4m_lowrtt",
			payload: payload4M,
			wantSHA: sha4M,
			etag:    `"r67-4m-20261223"`,
			reps:    5,
			cfgFn: func(threads, rep int) r67ServerConfig {
				return r67ServerConfig{
					Payload: payload4M,
					ETag:    `"r67-4m-20261223"`,
					Seed:    r67Seed + int64(rep*100+threads),
				}
			},
		},
		{
			name:    "S2_large_64m_perconn_lowrtt",
			payload: payload64M,
			wantSHA: sha64M,
			etag:    `"r67-64m-20261223"`,
			reps:    5,
			cfgFn: func(threads, rep int) r67ServerConfig {
				return r67ServerConfig{
					Payload:    payload64M,
					ETag:       `"r67-64m-20261223"`,
					BaseRTT:    2 * time.Millisecond,
					PerConnBPS: 12 * 1024 * 1024,
					Seed:       r67Seed + 1000 + int64(rep*100+threads),
				}
			},
		},
		{
			name:    "S3_large_64m_perconn_highrtt_jitter",
			payload: payload64M,
			wantSHA: sha64M,
			etag:    `"r67-64m-20261223"`,
			reps:    3,
			cfgFn: func(threads, rep int) r67ServerConfig {
				return r67ServerConfig{
					Payload:    payload64M,
					ETag:       `"r67-64m-20261223"`,
					BaseRTT:    45 * time.Millisecond,
					JitterMax:  35 * time.Millisecond,
					PerConnBPS: 10 * 1024 * 1024,
					Seed:       r67Seed + 2000 + int64(rep*100+threads),
				}
			},
		},
		{
			name:    "S4_large_64m_shared_cap",
			payload: payload64M,
			wantSHA: sha64M,
			etag:    `"r67-64m-20261223"`,
			reps:    3,
			cfgFn: func(threads, rep int) r67ServerConfig {
				return r67ServerConfig{
					Payload:   payload64M,
					ETag:      `"r67-64m-20261223"`,
					BaseRTT:   10 * time.Millisecond,
					JitterMax: 10 * time.Millisecond,
					SharedBPS: 48 * 1024 * 1024,
					Seed:      r67Seed + 3000 + int64(rep*100+threads),
				}
			},
		},
		{
			name:    "S5_32m_ratelimit_429",
			payload: payload32M,
			wantSHA: sha32M,
			etag:    `"r67-32m-20261223"`,
			reps:    3,
			cfgFn: func(threads, rep int) r67ServerConfig {
				return r67ServerConfig{
					Payload:           payload32M,
					ETag:              `"r67-32m-20261223"`,
					BaseRTT:           5 * time.Millisecond,
					PerConnBPS:        16 * 1024 * 1024,
					MaxInFlight429:    8,
					InjectSingle429At: 3,
					Seed:              r67Seed + 4000 + int64(rep*100+threads),
				}
			},
		},
		{
			name:    "S6_32m_disconnect_resume",
			payload: payload32M,
			wantSHA: sha32M,
			etag:    `"r67-32m-20261223"`,
			reps:    3,
			cfgFn: func(threads, rep int) r67ServerConfig {
				return r67ServerConfig{
					Payload:            payload32M,
					ETag:               `"r67-32m-20261223"`,
					BaseRTT:            5 * time.Millisecond,
					PerConnBPS:         16 * 1024 * 1024,
					TruncateRangeCount: 2,
					TruncateSingleAt:   8 * 1024 * 1024,
					Seed:               r67Seed + 5000 + int64(rep*100+threads),
				}
			},
		},
	}

	threadLevels := []int{1, 2, 4, 8, 12, 16, 24, 32}
	schedRNG := rand.New(rand.NewSource(r67Seed + 999))
	tmpDir := t.TempDir()
	client := &bilibili.BiliClient{}

	var rows []r67Row
	var taskID int64

	for _, sc := range scenarios {
		t.Logf("=== Scenario %s (size=%d MiB, reps=%d) ===", sc.name, len(sc.payload)/(1024*1024), sc.reps)
		for rep := 0; rep < sc.reps; rep++ {
			order := scheduleOrder(threadLevels, rep, schedRNG)
			for _, threads := range order {
				pathMode := "prod_path"
				origMax := maxDownloadThreads
				origSem := GlobalMediaConnSem
				if threads > prodMaxDownloadThreads {
					pathMode = "test_override"
					maxDownloadThreads = 32
					GlobalMediaConnSem = util.NewSemaphore(48)
				}

				srv := newR67Server(sc.cfgFn(threads, rep))
				taskID++
				tk := &Task{TaskInDB: TaskInDB{ID: taskID, TaskInitOption: TaskInitOption{Folder: tmpDir}}}
				outPath := filepath.Join(tmpDir, fmt.Sprintf("%d.video", taskID))

				m0 := readProcMetrics()
				t0 := time.Now()
				dlErr := DownloadMediaWithOptions(client, []string{srv.srv.URL + "/" + sc.name + ".bin"}, tk, "video", DownloadOptions{Threads: threads})
				wall := time.Since(t0)
				m1 := readProcMetrics()

				// Restore globals immediately after each run.
				maxDownloadThreads = origMax
				GlobalMediaConnSem = origSem

				snap := tk.Snapshot()
				retries := 0
				if snap.VideoTrack != nil {
					retries = snap.VideoTrack.Retries
				}

				shaMatch := false
				if dlErr == nil {
					gotSHA, gotLen, ferr := fileSHA256(outPath)
					if ferr != nil {
						dlErr = ferr
					} else if gotLen == int64(len(sc.payload)) && gotSHA == sc.wantSHA {
						shaMatch = true
					} else {
						dlErr = fmt.Errorf("integrity mismatch: len=%d want=%d sha=%s", gotLen, len(sc.payload), gotSHA)
					}
				}
				_ = os.Remove(outPath)

				wallMs := float64(wall.Microseconds()) / 1000.0
				netMiBs := 0.0
				if wall.Seconds() > 0 && dlErr == nil {
					netMiBs = (float64(len(sc.payload)) / (1024 * 1024)) / wall.Seconds()
				}
				cpuMs := -1.0
				if m0.CPUMs >= 0 && m1.CPUMs >= 0 {
					cpuMs = m1.CPUMs - m0.CPUMs
				}
				ioRead := int64(-1)
				if m0.IOReadBytes >= 0 && m1.IOReadBytes >= 0 {
					ioRead = m1.IOReadBytes - m0.IOReadBytes
				}
				ioWrite := int64(-1)
				if m0.IOWriteBytes >= 0 && m1.IOWriteBytes >= 0 {
					ioWrite = m1.IOWriteBytes - m0.IOWriteBytes
				}
				errMsg := ""
				if dlErr != nil {
					errMsg = dlErr.Error()
				}

				row := r67Row{
					Scenario:            sc.name,
					Rep:                 rep + 1,
					ThreadsConfig:       threads,
					PathMode:            pathMode,
					PayloadBytes:        int64(len(sc.payload)),
					Success:             dlErr == nil && shaMatch,
					SHA256Match:         shaMatch,
					WallMs:              round2(wallMs),
					NetMiBs:             round3(netMiBs),
					PeakActiveConns:     srv.peakInFlight.Load(),
					TotalRequests:       srv.totalRequests.Load(),
					Range206Requests:    srv.range206Requests.Load(),
					RetryCount:          retries,
					HTTP429Count:        srv.http429Count.Load(),
					DisconnectInjects:   srv.disconnectInjects.Load(),
					BytesServed:         srv.bytesServed.Load(),
					CPUMs:               round2(cpuMs),
					WorkingSetBytes:     m1.WorkingSetBytes,
					PeakWorkingSetBytes: m1.PeakWorkingSetBytes,
					WinIOReadBytes:      ioRead,
					WinIOWriteBytes:     ioWrite,
					GoHeapAllocBytes:    m1.GoHeapAllocBytes,
					ErrorMsg:            errMsg,
				}
				srv.close()
				rows = append(rows, row)
				t.Logf("  %s rep=%d t=%2d [%s] ok=%v wall=%.1fms net=%.2fMiB/s peak=%d req=%d r206=%d retry=%d 429=%d disc=%d served=%d err=%q",
					sc.name, row.Rep, row.ThreadsConfig, row.PathMode, row.Success, row.WallMs, row.NetMiBs,
					row.PeakActiveConns, row.TotalRequests, row.Range206Requests, row.RetryCount,
					row.HTTP429Count, row.DisconnectInjects, row.BytesServed, row.ErrorMsg)
			}
		}
	}

	// Build grouped summaries.
	var summaries []r67GroupSummary
	scNames := make([]string, 0, len(scenarios))
	for _, sc := range scenarios {
		scNames = append(scNames, sc.name)
		for _, threads := range threadLevels {
			var grp []r67Row
			for _, r := range rows {
				if r.Scenario == sc.name && r.ThreadsConfig == threads {
					grp = append(grp, r)
				}
			}
			if len(grp) == 0 {
				continue
			}
			var wallOK, netOK, peaks, reqs, amps, cpus, ioWrites []float64
			var retries int
			var h429, discs int64
			var maxPeakWS int64
			successCount := 0
			for _, r := range grp {
				retries += r.RetryCount
				h429 += r.HTTP429Count
				discs += r.DisconnectInjects
				if r.PeakWorkingSetBytes > maxPeakWS {
					maxPeakWS = r.PeakWorkingSetBytes
				}
				peaks = append(peaks, float64(r.PeakActiveConns))
				reqs = append(reqs, float64(r.TotalRequests))
				if r.CPUMs >= 0 {
					cpus = append(cpus, r.CPUMs)
				}
				if r.WinIOWriteBytes >= 0 {
					ioWrites = append(ioWrites, float64(r.WinIOWriteBytes)/(1024*1024))
				}
				if r.Success {
					successCount++
					wallOK = append(wallOK, r.WallMs)
					netOK = append(netOK, r.NetMiBs)
					amps = append(amps, float64(r.BytesServed)/float64(r.PayloadBytes))
				}
			}
			sort.Float64s(wallOK)
			sort.Float64s(netOK)
			sort.Float64s(peaks)
			sort.Float64s(reqs)
			sort.Float64s(amps)
			sort.Float64s(cpus)
			sort.Float64s(ioWrites)

			sum := r67GroupSummary{
				Scenario:           sc.name,
				ThreadsConfig:      threads,
				PathMode:           grp[0].PathMode,
				N:                  len(grp),
				SuccessCount:       successCount,
				TotalRetries:       retries,
				TotalHTTP429:       h429,
				TotalDisconnects:   discs,
				PeakActiveConnsMed: round2(percentileLinear(peaks, 0.50)),
				TotalRequestsMed:   round2(percentileLinear(reqs, 0.50)),
			}
			if len(wallOK) > 0 {
				sum.WallMsP50 = round2(percentileLinear(wallOK, 0.50))
				sum.WallMsP90 = round2(percentileLinear(wallOK, 0.90))
				sum.WallMsMin = round2(wallOK[0])
				sum.WallMsMax = round2(wallOK[len(wallOK)-1])
			}
			if len(netOK) > 0 {
				sum.NetMiBsP50 = round3(percentileLinear(netOK, 0.50))
				sum.NetMiBsP10 = round3(percentileLinear(netOK, 0.10))
			}
			if len(amps) > 0 {
				sum.BytesAmplification = round3(percentileLinear(amps, 0.50))
			}
			if len(cpus) > 0 {
				sum.CPUMsP50 = round2(percentileLinear(cpus, 0.50))
			}
			if maxPeakWS > 0 {
				sum.PeakWorkingSetMaxMiB = round2(float64(maxPeakWS) / (1024 * 1024))
			} else {
				sum.PeakWorkingSetMaxMiB = -1
			}
			if len(ioWrites) > 0 {
				sum.WinIOWriteMiBMed = round2(percentileLinear(ioWrites, 0.50))
			} else {
				sum.WinIOWriteMiBMed = -1
			}
			summaries = append(summaries, sum)
		}
	}

	// Write raw.csv.
	csvPath := filepath.Join(outDir, "raw.csv")
	cf, err := os.Create(csvPath)
	if err != nil {
		t.Fatalf("create raw.csv: %v", err)
	}
	cw := csv.NewWriter(cf)
	_ = cw.Write([]string{
		"scenario", "rep", "threads_config", "path_mode", "payload_bytes",
		"success", "sha256_match", "wall_ms", "net_mib_s", "peak_active_conns",
		"total_requests", "range_206_requests", "retry_count", "http_429_count",
		"disconnect_injects", "bytes_served", "cpu_ms", "working_set_bytes",
		"peak_working_set_bytes", "win_io_read_bytes", "win_io_write_bytes",
		"go_heap_alloc_bytes", "error_msg",
	})
	for _, r := range rows {
		_ = cw.Write([]string{
			r.Scenario, strconv.Itoa(r.Rep), strconv.Itoa(r.ThreadsConfig), r.PathMode, strconv.FormatInt(r.PayloadBytes, 10),
			strconv.FormatBool(r.Success), strconv.FormatBool(r.SHA256Match), fmt.Sprintf("%.2f", r.WallMs), fmt.Sprintf("%.3f", r.NetMiBs),
			strconv.FormatInt(r.PeakActiveConns, 10), strconv.FormatInt(r.TotalRequests, 10), strconv.FormatInt(r.Range206Requests, 10),
			strconv.Itoa(r.RetryCount), strconv.FormatInt(r.HTTP429Count, 10), strconv.FormatInt(r.DisconnectInjects, 10),
			strconv.FormatInt(r.BytesServed, 10), fmt.Sprintf("%.2f", r.CPUMs), strconv.FormatInt(r.WorkingSetBytes, 10),
			strconv.FormatInt(r.PeakWorkingSetBytes, 10), strconv.FormatInt(r.WinIOReadBytes, 10), strconv.FormatInt(r.WinIOWriteBytes, 10),
			strconv.FormatInt(r.GoHeapAllocBytes, 10), r.ErrorMsg,
		})
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		_ = cf.Close()
		t.Fatalf("flush raw.csv: %v", err)
	}
	_ = cf.Close()

	// Write summary.json.
	rep := r67Report{
		GeneratedAt:    time.Now().Format(time.RFC3339),
		GoVersion:      runtime.Version(),
		GOOS:           runtime.GOOS,
		GOARCH:         runtime.GOARCH,
		NumCPU:         runtime.NumCPU(),
		Seed:           r67Seed,
		ProdMaxThreads: prodMaxDownloadThreads,
		ProdGlobalSem:  GlobalMediaConnLimit,
		OverrideNote:   "1..16 run via untouched prod_path (maxDownloadThreads=16, GlobalMediaConnLimit=24); 24 and 32 run via test_override (maxDownloadThreads=32, GlobalMediaConnSem=48) strictly inside this test only.",
		PercentileNote: "Linear-interpolated percentiles over small samples (n=3 or n=5); p90/p10 are sensitive to single outliers and should be interpreted alongside min/max.",
		IOCounterNote:  "On Windows, GetProcessIoCounters reports process-wide ReadTransferCount/WriteTransferCount including both loopback socket I/O and disk file I/O (in-process test server + client share the process).",
		ThreadLevels:   threadLevels,
		Scenarios:      scNames,
		Summaries:      summaries,
		Rows:           rows,
	}
	jb, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		t.Fatalf("marshal summary.json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "summary.json"), jb, 0o644); err != nil {
		t.Fatalf("write summary.json: %v", err)
	}
	t.Logf("Wrote %s (%d rows) and summary.json", csvPath, len(rows))
}
