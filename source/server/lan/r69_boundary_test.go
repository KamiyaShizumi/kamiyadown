package lan

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"kamiyadown/bilibili"
	"kamiyadown/task"
	"kamiyadown/util"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func seedTaskAndClaim(t *testing.T, db *sql.DB, taskID int64, code string) {
	t.Helper()
	now := time.Now().UTC().Format(time.RFC3339)
	exp := time.Now().UTC().Add(1 * time.Hour).Format(time.RFC3339)
	if _, err := db.Exec(`INSERT OR REPLACE INTO task (id, bvid, cid, format, title, owner, cover, status, folder, duration, download_type, delivery_mode, stage_status, create_at)
		VALUES (?, 'BV1xx411c7mD', 1001, 80, 'r69-test', 'owner', 'http://127.0.0.1/c.jpg', 'waiting', ?, 4, 'merge', 'direct', 'awaiting_claim', ?)`,
		taskID, t.TempDir(), now); err != nil {
		t.Fatalf("seed task %d failed: %v", taskID, err)
	}
	if _, err := db.Exec(`INSERT OR REPLACE INTO lan_claim (code, task_id, mode, status, expires_at, created_at)
		VALUES (?, ?, 'direct', 'confirmed', ?, ?)`,
		code, taskID, exp, now); err != nil {
		t.Fatalf("seed claim %s failed: %v", code, err)
	}
}

func mustReadTaskAndClaim(t *testing.T, db *sql.DB, taskID int64, code string) (taskStatus, taskStage, claimStatus, claimErr string) {
	t.Helper()
	var errMsg sql.NullString
	if err := db.QueryRow(`SELECT status, stage_status, error_message FROM task WHERE id = ?`, taskID).Scan(&taskStatus, &taskStage, &errMsg); err != nil {
		t.Fatalf("task row %d missing or scan failed: %v", taskID, err)
	}
	var cErr sql.NullString
	if err := db.QueryRow(`SELECT status, last_error FROM lan_claim WHERE code = ?`, code).Scan(&claimStatus, &cErr); err != nil {
		t.Fatalf("lan_claim row %s missing or scan failed: %v", code, err)
	}
	return taskStatus, taskStage, claimStatus, cErr.String
}

type failAfterWriter struct {
	header http.Header
	code   int
	buf    bytes.Buffer
	limit  int
	failed bool
}

func newFailAfterWriter(limit int) *failAfterWriter {
	return &failAfterWriter{header: make(http.Header), limit: limit}
}

func (w *failAfterWriter) Header() http.Header         { return w.header }
func (w *failAfterWriter) WriteHeader(statusCode int)  { w.code = statusCode }
func (w *failAfterWriter) Flush()                      {}
func (w *failAfterWriter) Write(p []byte) (int, error) {
	if w.buf.Len() >= w.limit {
		w.failed = true
		return 0, errors.New("simulated client write error")
	}
	rem := w.limit - w.buf.Len()
	if len(p) > rem {
		w.buf.Write(p[:rem])
		w.failed = true
		return rem, errors.New("simulated client write error")
	}
	return w.buf.Write(p)
}

func TestR69Boundary_DirectBoundedRangeAndStrictResume(t *testing.T) {
	payload, _ := makeR69Payload(256 * 1024)
	const reqStart = 32 * 1024
	const reqEnd = 128*1024 - 1
	const wantLen = reqEnd - reqStart + 1 // 98,304 B
	const dropAfter = 32 * 1024
	const etag = `"r69-bounded-256k"`

	t.Run("BoundedRange_32K_to_128K_ResumePreservesEnd", func(t *testing.T) {
		bilibili.OriginThrottles.ResetForTest()
		db, _ := lanTestDB(t)
		seedTaskAndClaim(t, db, 201, "R69B1A")

		var mu sync.Mutex
		var ranges []string
		var reqNum atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := reqNum.Add(1)
			rng := r.Header.Get("Range")
			mu.Lock()
			ranges = append(ranges, rng)
			mu.Unlock()
			if n == 1 {
				w.Header().Set("Accept-Ranges", "bytes")
				w.Header().Set("ETag", etag)
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", reqStart, reqEnd, len(payload)))
				w.Header().Set("Content-Length", strconv.Itoa(wantLen))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(payload[reqStart : reqStart+dropAfter])
				if fl, ok := w.(http.Flusher); ok {
					fl.Flush()
				}
				if hj, ok := w.(http.Hijacker); ok {
					if conn, _, err := hj.Hijack(); err == nil {
						_ = conn.Close()
					}
				}
				return
			}
			ps, pe, _, ok := parseContentRange("bytes " + strings.TrimPrefix(rng, "bytes=") + fmt.Sprintf("/%d", len(payload)))
			if !ok {
				ps, pe = reqStart+dropAfter, reqEnd
			}
			slice := payload[ps : pe+1]
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("ETag", etag)
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", ps, pe, len(payload)))
			w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(slice)
		}))
		defer srv.Close()

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/claim/download", nil)
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", reqStart, reqEnd))
		var counter atomic.Int64
		StreamDirect(rec, req, &bilibili.BiliClient{}, db, 201, "R69B1A", DirectSource{
			PrimaryURL:   srv.URL + "/bounded.bin",
			DownloadType: "audio",
			OutputExt:    ".m4a",
			Filename:     "bounded.m4a",
		}, &counter)

		mu.Lock()
		gotRanges := append([]string(nil), ranges...)
		mu.Unlock()
		if len(gotRanges) != 2 || gotRanges[1] != fmt.Sprintf("bytes=%d-%d", reqStart+dropAfter, reqEnd) {
			t.Fatalf("expected resume Range bytes=%d-%d, got request log %v", reqStart+dropAfter, reqEnd, gotRanges)
		}
		if rec.Body.Len() != wantLen || !bytes.Equal(rec.Body.Bytes(), payload[reqStart:reqEnd+1]) {
			t.Fatalf("expected exact %d bytes matching [%d..%d], got %d bytes", wantLen, reqStart, reqEnd, rec.Body.Len())
		}
		tStatus, _, cStatus, _ := mustReadTaskAndClaim(t, db, 201, "R69B1A")
		if cStatus != "confirmed" {
			t.Fatalf("bounded partial Range must leave claim confirmed (not fake completed), got %q", cStatus)
		}
		if tStatus == "done" {
			t.Fatalf("bounded partial Range must not mark task done, got %q", tStatus)
		}
	})

	cases := []struct {
		name         string
		taskID       int64
		code         string
		resumeStatus int
		resumeETag   string
		resumeCR     string
	}{
		{"ResumeMissingETag_Rejected", 202, "R69B1B", http.StatusPartialContent, "", fmt.Sprintf("bytes %d-%d/%d", reqStart+dropAfter, reqEnd, len(payload))},
		{"ResumeChangedETag_Rejected", 203, "R69B1C", http.StatusPartialContent, `"other-etag"`, fmt.Sprintf("bytes %d-%d/%d", reqStart+dropAfter, reqEnd, len(payload))},
		{"ResumeWrongEnd_Rejected", 204, "R69B1D", http.StatusPartialContent, etag, fmt.Sprintf("bytes %d-%d/%d", reqStart+dropAfter, len(payload)-1, len(payload))},
		{"Resume200IgnoresRange_Rejected", 205, "R69B1E", http.StatusOK, etag, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bilibili.OriginThrottles.ResetForTest()
			db, _ := lanTestDB(t)
			seedTaskAndClaim(t, db, tc.taskID, tc.code)

			var reqNum atomic.Int64
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := reqNum.Add(1)
				if n == 1 {
					w.Header().Set("Accept-Ranges", "bytes")
					w.Header().Set("ETag", etag)
					w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", reqStart, reqEnd, len(payload)))
					w.Header().Set("Content-Length", strconv.Itoa(wantLen))
					w.WriteHeader(http.StatusPartialContent)
					_, _ = w.Write(payload[reqStart : reqStart+dropAfter])
					if fl, ok := w.(http.Flusher); ok {
						fl.Flush()
					}
					if hj, ok := w.(http.Hijacker); ok {
						if conn, _, err := hj.Hijack(); err == nil {
							_ = conn.Close()
						}
					}
					return
				}
				if tc.resumeETag != "" {
					w.Header().Set("ETag", tc.resumeETag)
				}
				if tc.resumeCR != "" {
					w.Header().Set("Content-Range", tc.resumeCR)
				}
				w.WriteHeader(tc.resumeStatus)
				_, _ = w.Write(payload[reqStart+dropAfter : reqEnd+1])
			}))
			defer srv.Close()

			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/claim/download", nil)
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", reqStart, reqEnd))
			var counter atomic.Int64
			StreamDirect(rec, req, &bilibili.BiliClient{}, db, tc.taskID, tc.code, DirectSource{
				PrimaryURL:   srv.URL + "/bad.bin",
				DownloadType: "audio",
				OutputExt:    ".m4a",
				Filename:     "bad.m4a",
			}, &counter)

			if rec.Body.Len() != dropAfter {
				t.Fatalf("expected strictly %d bytes (rejected unvalidated resume), got %d bytes", dropAfter, rec.Body.Len())
			}
			tStatus, _, cStatus, _ := mustReadTaskAndClaim(t, db, tc.taskID, tc.code)
			if cStatus != "interrupted" || tStatus != "error" {
				t.Fatalf("expected interrupted/error, got claim=%q task=%q", cStatus, tStatus)
			}
		})
	}

	t.Run("ClientWriteError_NoUpstreamResume", func(t *testing.T) {
		bilibili.OriginThrottles.ResetForTest()
		db, _ := lanTestDB(t)
		seedTaskAndClaim(t, db, 206, "R69B1F")

		var reqCount atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reqCount.Add(1)
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("ETag", etag)
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
		}))
		defer srv.Close()

		fw := newFailAfterWriter(32 * 1024)
		req := httptest.NewRequest(http.MethodGet, "/claim/download", nil)
		var counter atomic.Int64
		StreamDirect(fw, req, &bilibili.BiliClient{}, db, 206, "R69B1F", DirectSource{
			PrimaryURL:   srv.URL + "/writeerr.bin",
			DownloadType: "audio",
			OutputExt:    ".m4a",
			Filename:     "writeerr.m4a",
		}, &counter)

		if reqCount.Load() != 1 {
			t.Fatalf("expected zero upstream resume after client write error, got reqCount=%d", reqCount.Load())
		}
		tStatus, _, cStatus, _ := mustReadTaskAndClaim(t, db, 206, "R69B1F")
		if cStatus != "interrupted" || tStatus != "error" {
			t.Fatalf("expected interrupted/error after client write error, got claim=%q task=%q", cStatus, tStatus)
		}
	})
}

func makeSyntheticAV(t *testing.T) (videoPath, audioPath string) {
	t.Helper()
	ffmpeg, err := util.GetFFmpegPath()
	if err != nil {
		t.Skipf("ffmpeg not available: %v", err)
	}
	dir := t.TempDir()
	videoPath = filepath.Join(dir, "v.mp4")
	audioPath = filepath.Join(dir, "a.m4a")

	cmdV := exec.Command(ffmpeg, "-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc2=size=640x360:rate=30",
		"-t", "4", "-c:v", "libx264", "-preset", "ultrafast",
		"-b:v", "10M", "-maxrate", "10M", "-bufsize", "10M",
		"-pix_fmt", "yuv420p", "-movflags", "+faststart", videoPath)
	if out, err := cmdV.CombinedOutput(); err != nil {
		t.Fatalf("synth video failed: %v: %s", err, out)
	}
	cmdA := exec.Command(ffmpeg, "-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=4",
		"-c:a", "aac", "-b:a", "128k", "-movflags", "+faststart", audioPath)
	if out, err := cmdA.CombinedOutput(); err != nil {
		t.Fatalf("synth audio failed: %v: %s", err, out)
	}
	return videoPath, audioPath
}

func TestR69Boundary_DirectMuxSameOriginRealFFmpegAndLimits(t *testing.T) {
	videoPath, audioPath := makeSyntheticAV(t)
	videoBytes, err := os.ReadFile(videoPath)
	if err != nil {
		t.Fatalf("read synth video: %v", err)
	}
	audioBytes, err := os.ReadFile(audioPath)
	if err != nil {
		t.Fatalf("read synth audio: %v", err)
	}
	t.Logf("Synthetic AV: video=%d B audio=%d B", len(videoBytes), len(audioBytes))

	origThreads := task.GetDownloadThreads()
	defer task.SetDownloadThreads(origThreads)

	serveMedia := func(w http.ResponseWriter, r *http.Request, data []byte, ctype, etag string, truncateAt int) {
		start, end := 0, len(data)-1
		isPartial := false
		if rng := r.Header.Get("Range"); rng != "" {
			has, s, e, rerr := parseSingleByteRange(rng)
			if rerr == nil && has {
				if e < 0 || e >= int64(len(data)) {
					e = int64(len(data)) - 1
				}
				start, end = int(s), int(e)
				isPartial = true
			}
		}
		slice := data[start : end+1]
		w.Header().Set("Content-Type", ctype)
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("ETag", etag)
		w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
		if isPartial {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(data)))
			w.WriteHeader(http.StatusPartialContent)
		} else {
			w.WriteHeader(http.StatusOK)
		}
		limit := len(slice)
		if truncateAt > 0 && truncateAt < limit {
			limit = truncateAt
		}
		const chunk = 128 * 1024
		for off := 0; off < limit; off += chunk {
			stop := off + chunk
			if stop > limit {
				stop = limit
			}
			_, werr := w.Write(slice[off:stop])
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			if werr != nil {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		if truncateAt > 0 && truncateAt < len(slice) {
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, herr := hj.Hijack(); herr == nil {
					_ = conn.Close()
				}
			}
		}
	}

	t.Run("SameOrigin_DualInput_RealFFmpeg_Tier4", func(t *testing.T) {
		bilibili.OriginThrottles.ResetForTest()
		task.SetDownloadThreads(4)
		db, _ := lanTestDB(t)
		seedTaskAndClaim(t, db, 301, "R69M1")

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v.mp4":
				serveMedia(w, r, videoBytes, "video/mp4", `"r69-mv"`, 0)
			case "/a.m4a":
				serveMedia(w, r, audioBytes, "audio/mp4", `"r69-ma"`, 0)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/claim/download", nil).WithContext(ctx)
		var counter atomic.Int64
		StreamDirect(rec, req, &bilibili.BiliClient{}, db, 301, "R69M1", DirectSource{
			VideoURL:     srv.URL + "/v.mp4",
			AudioURL:     srv.URL + "/a.m4a",
			DownloadType: "merge",
			OutputExt:    ".mp4",
			Filename:     "mux.mp4",
			Bvid:         "BV1xx411c7mD",
			Owner:        "owner",
		}, &counter)

		if rec.Code != http.StatusOK || rec.Body.Len() < 100*1024 {
			t.Fatalf("expected valid muxed fMP4, got code=%d len=%d body=%q", rec.Code, rec.Body.Len(), rec.Body.String())
		}
		tStatus, _, cStatus, cErr := mustReadTaskAndClaim(t, db, 301, "R69M1")
		if tStatus != "done" || cStatus != "completed" {
			t.Fatalf("expected done/completed, got task=%q claim=%q err=%q", tStatus, cStatus, cErr)
		}

		// Verify real streams with ffprobe if installed.
		if ffprobe, perr := exec.LookPath("ffprobe"); perr == nil {
			outFile := filepath.Join(t.TempDir(), "out.mp4")
			if err := os.WriteFile(outFile, rec.Body.Bytes(), 0644); err != nil {
				t.Fatalf("write out.mp4: %v", err)
			}
			raw, err := exec.Command(ffprobe, "-v", "error", "-show_streams", "-of", "json", outFile).Output()
			if err != nil {
				t.Fatalf("ffprobe failed: %v", err)
			}
			var parsed struct {
				Streams []struct {
					CodecType string `json:"codec_type"`
					CodecName string `json:"codec_name"`
				} `json:"streams"`
			}
			if err := json.Unmarshal(raw, &parsed); err != nil {
				t.Fatalf("ffprobe json parse failed: %v", err)
			}
			var hasV, hasA bool
			for _, s := range parsed.Streams {
				if s.CodecType == "video" && s.CodecName == "h264" {
					hasV = true
				}
				if s.CodecType == "audio" && s.CodecName == "aac" {
					hasA = true
				}
			}
			if !hasV || !hasA {
				t.Fatalf("expected h264+aac streams, got: %s", string(raw))
			}
		}
	})

	t.Run("SameOrigin_SingleConnLimit_ActionableFallbackNoHang", func(t *testing.T) {
		bilibili.OriginThrottles.ResetForTest()
		task.SetDownloadThreads(1)
		db, _ := lanTestDB(t)
		seedTaskAndClaim(t, db, 302, "R69M2")

		var inFlight, peak atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cur := inFlight.Add(1)
			defer inFlight.Add(-1)
			for {
				prev := peak.Load()
				if cur <= prev || peak.CompareAndSwap(prev, cur) {
					break
				}
			}
			switch r.URL.Path {
			case "/v.mp4":
				serveMedia(w, r, videoBytes, "video/mp4", `"r69-mv"`, 0)
			case "/a.m4a":
				serveMedia(w, r, audioBytes, "audio/mp4", `"r69-ma"`, 0)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/claim/download", nil).WithContext(ctx)
		var counter atomic.Int64
		StreamDirect(rec, req, &bilibili.BiliClient{}, db, 302, "R69M2", DirectSource{
			VideoURL:     srv.URL + "/v.mp4",
			AudioURL:     srv.URL + "/a.m4a",
			DownloadType: "merge",
			OutputExt:    ".mp4",
			Filename:     "mux1.mp4",
			Bvid:         "BV1xx411c7mD",
			Owner:        "owner",
		}, &counter)

		if peak.Load() > 1 {
			t.Fatalf("exceeded single-connection limit: peak=%d", peak.Load())
		}
		if rec.Code == http.StatusOK || !strings.Contains(rec.Body.String(), "主机暂存") {
			t.Fatalf("expected non-200 actionable Host-Staging fallback message, got code=%d body=%q", rec.Code, rec.Body.String())
		}
		tStatus, _, cStatus, _ := mustReadTaskAndClaim(t, db, 302, "R69M2")
		if tStatus != "error" || cStatus != "interrupted" {
			t.Fatalf("expected error/interrupted, got task=%q claim=%q", tStatus, cStatus)
		}
	})

	t.Run("BridgeUpstreamShortRead_NeverCompleted", func(t *testing.T) {
		bilibili.OriginThrottles.ResetForTest()
		task.SetDownloadThreads(4)
		db, _ := lanTestDB(t)
		seedTaskAndClaim(t, db, 303, "R69M3")

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v.mp4":
				serveMedia(w, r, videoBytes, "video/mp4", `"r69-mv"`, len(videoBytes)*2/5)
			case "/a.m4a":
				serveMedia(w, r, audioBytes, "audio/mp4", `"r69-ma"`, 0)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/claim/download", nil).WithContext(ctx)
		var counter atomic.Int64
		StreamDirect(rec, req, &bilibili.BiliClient{}, db, 303, "R69M3", DirectSource{
			VideoURL:     srv.URL + "/v.mp4",
			AudioURL:     srv.URL + "/a.m4a",
			DownloadType: "merge",
			OutputExt:    ".mp4",
			Filename:     "short.mp4",
			Bvid:         "BV1xx411c7mD",
			Owner:        "owner",
		}, &counter)

		tStatus, _, cStatus, _ := mustReadTaskAndClaim(t, db, 303, "R69M3")
		if cStatus == "completed" || tStatus == "done" {
			t.Fatalf("short-read truncated mux must NEVER be marked completed/done (got task=%q claim=%q bytes=%d)", tStatus, cStatus, rec.Body.Len())
		}
	})

	t.Run("PreHeader429_LongWait_ReturnsHTTP429AndRetryAfter", func(t *testing.T) {
		bilibili.OriginThrottles.ResetForTest()
		task.SetDownloadThreads(4)
		db, _ := lanTestDB(t)
		seedTaskAndClaim(t, db, 304, "R69M4")

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		defer srv.Close()

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/claim/download", nil)
		var counter atomic.Int64
		StreamDirect(rec, req, &bilibili.BiliClient{}, db, 304, "R69M4", DirectSource{
			VideoURL:     srv.URL + "/v.mp4",
			AudioURL:     srv.URL + "/a.m4a",
			DownloadType: "merge",
			OutputExt:    ".mp4",
			Filename:     "lim.mp4",
			Bvid:         "BV1xx411c7mD",
			Owner:        "owner",
		}, &counter)

		if rec.Code != http.StatusTooManyRequests {
			t.Fatalf("expected HTTP 429 before headers committed, got %d body=%q", rec.Code, rec.Body.String())
		}
		if rec.Header().Get("Retry-After") == "" {
			t.Fatal("expected Retry-After header on pre-header 429")
		}
		if strings.Contains(rec.Body.String(), srv.URL) {
			t.Fatalf("leaked sensitive URL in 429 response: %s", rec.Body.String())
		}
		tStatus, _, cStatus, _ := mustReadTaskAndClaim(t, db, 304, "R69M4")
		if tStatus != "error" || cStatus != "interrupted" {
			t.Fatalf("expected error/interrupted, got task=%q claim=%q", tStatus, cStatus)
		}
	})

	t.Run("SameOrigin_StartedFFmpeg_Audio429StepDownTo1_AbortsFastWithStagingHint", func(t *testing.T) {
		bilibili.OriginThrottles.ResetForTest()
		task.SetDownloadThreads(4)
		db, _ := lanTestDB(t)
		seedTaskAndClaim(t, db, 305, "R69M5")

		var videoReqs, audioReqs, inFlight, peak atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cur := inFlight.Add(1)
			defer inFlight.Add(-1)
			for {
				prev := peak.Load()
				if cur <= prev || peak.CompareAndSwap(prev, cur) {
					break
				}
			}
			switch r.URL.Path {
			case "/v.mp4":
				videoReqs.Add(1)
				w.Header().Set("Content-Type", "video/mp4")
				w.Header().Set("Accept-Ranges", "bytes")
				w.Header().Set("ETag", `"r69-m5-v"`)
				w.Header().Set("Content-Length", strconv.Itoa(len(videoBytes)))
				w.WriteHeader(http.StatusOK)
				// Slow stream so /v.mp4 stays open holding connection #1 while FFmpeg requests /a.m4a.
				const chunk = 64 * 1024
				for off := 0; off < len(videoBytes); off += chunk {
					stop := off + chunk
					if stop > len(videoBytes) {
						stop = len(videoBytes)
					}
					if _, werr := w.Write(videoBytes[off:stop]); werr != nil {
						return
					}
					if fl, ok := w.(http.Flusher); ok {
						fl.Flush()
					}
					select {
					case <-r.Context().Done():
						return
					case <-time.After(30 * time.Millisecond):
					}
				}
			case "/a.m4a":
				n := audioReqs.Add(1)
				if n == 1 {
					w.Header().Set("Retry-After", "1")
					w.WriteHeader(http.StatusTooManyRequests)
					return
				}
				serveMedia(w, r, audioBytes, "audio/mp4", `"r69-m5-a"`, 0)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/claim/download", nil).WithContext(ctx)
		var counter atomic.Int64
		t0 := time.Now()
		StreamDirect(rec, req, &bilibili.BiliClient{}, db, 305, "R69M5", DirectSource{
			VideoURL:     srv.URL + "/v.mp4",
			AudioURL:     srv.URL + "/a.m4a",
			DownloadType: "merge",
			OutputExt:    ".mp4",
			Filename:     "stepdown.mp4",
			Bvid:         "BV1xx411c7mD",
			Owner:        "owner",
		}, &counter)
		elapsed := time.Since(t0)

		if elapsed >= 2500*time.Millisecond {
			t.Fatalf("did not abort fast on mid-start 429 step-down to 1: elapsed=%v videoReqs=%d audioReqs=%d peak=%d",
				elapsed, videoReqs.Load(), audioReqs.Load(), peak.Load())
		}
		if audioReqs.Load() != 1 {
			t.Fatalf("expected audioReqs=1 (no retry during cooldown or waiting for video), got %d", audioReqs.Load())
		}
		if peak.Load() > 2 {
			t.Fatalf("expected peak<=2, got %d", peak.Load())
		}
		effCap, _, until := bilibili.OriginThrottles.Get(srv.URL + "/a.m4a").Status(2)
		if effCap != 1 || until.IsZero() {
			t.Fatalf("expected shared origin cooldown preserved (effCap=1, until!=zero), got effCap=%d until=%v", effCap, until)
		}
		if rec.Code != http.StatusTooManyRequests {
			t.Fatalf("expected HTTP 429 before downstream headers sent, got %d body=%q", rec.Code, rec.Body.String())
		}
		if rec.Header().Get("Retry-After") == "" {
			t.Fatal("expected Retry-After header on HTTP 429 response")
		}
		if !strings.Contains(rec.Body.String(), "主机暂存") {
			t.Fatalf("expected actionable Host-Staging hint in response, got %q", rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), srv.URL) {
			t.Fatalf("leaked sensitive URL in response: %q", rec.Body.String())
		}
		tStatus, _, cStatus, _ := mustReadTaskAndClaim(t, db, 305, "R69M5")
		if tStatus != "error" || cStatus != "interrupted" {
			t.Fatalf("expected error/interrupted, got task=%q claim=%q", tStatus, cStatus)
		}
		rows := []task.TaskInDB{{ID: 305, TaskInitOption: task.TaskInitOption{Status: task.TaskStatus(tStatus)}}}
		task.ApplyThrottleOutcomes(rows)
		if !rows[0].DirectDualTrackAbort || rows[0].ConfiguredConnections != 4 || rows[0].EffectiveConnections != 1 || rows[0].ActiveConnections != 0 {
			t.Fatalf("unexpected throttle outcome metadata: %+v", rows[0])
		}
		if rows[0].CooldownUntil == "" || strings.Contains(rows[0].ThrottleReason, srv.URL) || strings.Contains(rows[0].ThrottleReason, "http://") {
			t.Fatalf("bad throttle cooldown/reason: until=%q reason=%q", rows[0].CooldownUntil, rows[0].ThrottleReason)
		}
		if _, perr := time.Parse(time.RFC3339Nano, rows[0].CooldownUntil); perr != nil {
			t.Fatalf("cooldownUntil not RFC3339Nano: %q (%v)", rows[0].CooldownUntil, perr)
		}
		task.ClearTaskThrottleOutcome(305)
		t.Logf("PASS elapsed=%v videoReqs=%d audioReqs=%d peak=%d effCap=%d code=%d retryAfter=%s configured=%d effective=%d active=%d until=%s",
			elapsed, videoReqs.Load(), audioReqs.Load(), peak.Load(), effCap, rec.Code, rec.Header().Get("Retry-After"),
			rows[0].ConfiguredConnections, rows[0].EffectiveConnections, rows[0].ActiveConnections, rows[0].CooldownUntil)
	})
}
