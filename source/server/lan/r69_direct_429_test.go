package lan

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"kamiyadown/bilibili"
	"kamiyadown/task"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func makeR69Payload(size int) ([]byte, string) {
	buf := make([]byte, size)
	for i := 0; i < size; i++ {
		buf[i] = byte((i*31 + 17) & 0xFF)
	}
	sum := sha256.Sum256(buf)
	return buf, hex.EncodeToString(sum[:])
}

func shaHex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func TestR69_DirectAndMediaShareOriginCooldownAndLongWait(t *testing.T) {
	bilibili.OriginThrottles.ResetForTest()
	db, _ := lanTestDB(t)
	payload, wantSHA := makeR69Payload(128 * 1024)

	var directReqs, mediaReqs, mirrorReqs atomic.Int64
	var mu sync.Mutex
	var first429At, directOkAt time.Time

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/media.bin":
			n := mediaReqs.Add(1)
			if n == 1 {
				mu.Lock()
				first429At = time.Now()
				mu.Unlock()
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("ETag", `"r69-direct-128k"`)
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
		case "/mirror.bin":
			mirrorReqs.Add(1)
			http.Error(w, "mirror must not be used on 429", http.StatusInternalServerError)
		case "/direct.bin":
			directReqs.Add(1)
			mu.Lock()
			directOkAt = time.Now()
			mu.Unlock()
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("ETag", `"r69-direct-128k"`)
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	tk := &task.Task{TaskInDB: task.TaskInDB{ID: 1, TaskInitOption: task.TaskInitOption{Folder: dir}}}
	mediaDone := make(chan error, 1)
	go func() {
		mediaDone <- task.DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL + "/media.bin"}, tk, "video", task.DownloadOptions{Threads: 1})
	}()

	// Wait until media commits 429 cooldown.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_, _, until := bilibili.OriginThrottles.Get(srv.URL + "/media.bin").Status(1)
		if !until.IsZero() {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Direct stream on the SAME origin must wait out cooldown and never switch to /mirror.bin.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/claim/download", nil)
	var counter atomic.Int64
	StreamDirect(rec, req, &bilibili.BiliClient{}, db, 1, "R69CODE1", DirectSource{
		PrimaryURL:   srv.URL + "/direct.bin",
		BackupURLs:   []string{srv.URL + "/mirror.bin"},
		DownloadType: "audio",
		OutputExt:    ".m4a",
		Filename:     "r69.m4a",
	}, &counter)
	if err := <-mediaDone; err != nil {
		t.Fatalf("media failed: %v", err)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("expected direct 200 OK after cooldown, got %d: %s", rec.Code, rec.Body.String())
	}
	if shaHex(rec.Body.Bytes()) != wantSHA {
		t.Fatalf("direct payload SHA mismatch")
	}
	if mirrorReqs.Load() != 0 {
		t.Fatalf("expected zero mirror bypass requests on 429, got %d", mirrorReqs.Load())
	}
	mu.Lock()
	gap := directOkAt.Sub(first429At)
	mu.Unlock()
	if gap < 900*time.Millisecond {
		t.Fatalf("direct bypassed shared origin 429 cooldown: gap=%v", gap)
	}

	// Long Retry-After: 120 on Direct must return HTTP 429 + Retry-After header + suppress immediate retry.
	bilibili.OriginThrottles.ResetForTest()
	var longReqs atomic.Int64
	srvLong := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		longReqs.Add(1)
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srvLong.Close()

	rec1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodGet, "/claim/download", nil)
	StreamDirect(rec1, req1, &bilibili.BiliClient{}, db, 2, "R69CODE2", DirectSource{
		PrimaryURL:   srvLong.URL + "/long.bin",
		BackupURLs:   []string{srvLong.URL + "/long-backup.bin"},
		DownloadType: "audio",
		OutputExt:    ".m4a",
		Filename:     "long.m4a",
	}, &counter)
	if rec1.Code != http.StatusTooManyRequests {
		t.Fatalf("expected HTTP 429 for long Retry-After, got %d", rec1.Code)
	}
	if rec1.Header().Get("Retry-After") == "" {
		t.Fatal("expected Retry-After header on 429 response")
	}
	if strings.Contains(rec1.Body.String(), srvLong.URL) {
		t.Fatalf("response leaked sensitive URL: %s", rec1.Body.String())
	}

	// Immediate second direct attempt must be suppressed (zero new upstream requests).
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet, "/claim/download", nil)
	StreamDirect(rec2, req2, &bilibili.BiliClient{}, db, 3, "R69CODE3", DirectSource{
		PrimaryURL:   srvLong.URL + "/long2.bin",
		DownloadType: "audio",
		OutputExt:    ".m4a",
		Filename:     "long2.m4a",
	}, &counter)
	if rec2.Code != http.StatusTooManyRequests || longReqs.Load() != 1 {
		t.Fatalf("expected suppressed 429 with longReqs=1, got code=%d longReqs=%d", rec2.Code, longReqs.Load())
	}
}

func TestR69_DirectMidStreamTruncationResumeVsNoDuplicateAppend(t *testing.T) {
	bilibili.OriginThrottles.ResetForTest()
	db, _ := lanTestDB(t)
	payload, wantSHA := makeR69Payload(256 * 1024)
	const dropAt = 64 * 1024

	t.Run("StrongETag_206ExactOffset_ResumesCleanly", func(t *testing.T) {
		etag := `"r69-trunc-ok"`
		var reqNum atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := reqNum.Add(1)
			if n == 1 {
				w.Header().Set("Accept-Ranges", "bytes")
				w.Header().Set("ETag", etag)
				w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(payload[:dropAt])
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
			rng := r.Header.Get("Range")
			if rng != fmt.Sprintf("bytes=%d-%d", dropAt, len(payload)-1) {
				t.Errorf("unexpected resume Range: %q", rng)
			}
			slice := payload[dropAt:]
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("ETag", etag)
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", dropAt, len(payload)-1, len(payload)))
			w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(slice)
		}))
		defer srv.Close()

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/claim/download", nil)
		var counter atomic.Int64
		StreamDirect(rec, req, &bilibili.BiliClient{}, db, 11, "R69OK", DirectSource{
			PrimaryURL:   srv.URL + "/ok.bin",
			DownloadType: "audio",
			OutputExt:    ".m4a",
			Filename:     "ok.m4a",
		}, &counter)
		if rec.Body.Len() != len(payload) || shaHex(rec.Body.Bytes()) != wantSHA {
			t.Fatalf("expected clean resumed payload (%d B), got %d B sha=%s", len(payload), rec.Body.Len(), shaHex(rec.Body.Bytes()))
		}
		var claimStatus string
		_ = db.QueryRow(`SELECT status FROM lan_claim WHERE code = ?`, "R69OK").Scan(&claimStatus)
		if claimStatus != "" && claimStatus != "completed" {
			t.Fatalf("expected claim status completed, got %q", claimStatus)
		}
	})

	t.Run("UpstreamReturns200OnResume_NeverAppendsByte0", func(t *testing.T) {
		etag := `"r69-trunc-bad200"`
		var reqNum atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := reqNum.Add(1)
			if n == 1 {
				w.Header().Set("Accept-Ranges", "bytes")
				w.Header().Set("ETag", etag)
				w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(payload[:dropAt])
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
			// Ignore Range and return 200 OK from byte 0 -> must NEVER be appended!
			w.Header().Set("ETag", etag)
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
		}))
		defer srv.Close()

		_, _ = db.Exec(`INSERT OR REPLACE INTO lan_claim (code, task_id, status, expires_at, created_at) VALUES (?, ?, 'confirmed', '2099-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`, "R69BAD200", 12)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/claim/download", nil)
		var counter atomic.Int64
		StreamDirect(rec, req, &bilibili.BiliClient{}, db, 12, "R69BAD200", DirectSource{
			PrimaryURL:   srv.URL + "/bad200.bin",
			DownloadType: "audio",
			OutputExt:    ".m4a",
			Filename:     "bad200.m4a",
		}, &counter)
		if rec.Body.Len() != dropAt || !bytes.Equal(rec.Body.Bytes(), payload[:dropAt]) {
			t.Fatalf("expected strictly %d bytes (no byte-0 append), got %d bytes", dropAt, rec.Body.Len())
		}
		var status string
		if err := db.QueryRow(`SELECT status FROM lan_claim WHERE code = ?`, "R69BAD200").Scan(&status); err == nil && status != "interrupted" {
			t.Fatalf("expected interrupted status (not fake success), got %q", status)
		}
	})

	t.Run("CancelDuringDirectCooldown_Immediate", func(t *testing.T) {
		bilibili.OriginThrottles.ResetForTest()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "30")
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		defer srv.Close()

		ctx, cancel := context.WithCancel(context.Background())
		req := httptest.NewRequest(http.MethodGet, "/claim/download", nil).WithContext(ctx)
		rec := httptest.NewRecorder()
		var counter atomic.Int64
		done := make(chan struct{})
		go func() {
			defer close(done)
			StreamDirect(rec, req, &bilibili.BiliClient{}, db, 13, "R69CANCEL", DirectSource{
				PrimaryURL:   srv.URL + "/cancel.bin",
				DownloadType: "audio",
				OutputExt:    ".m4a",
				Filename:     "cancel.m4a",
			}, &counter)
		}()
		time.Sleep(120 * time.Millisecond)
		tCancel := time.Now()
		cancel()
		select {
		case <-done:
			if d := time.Since(tCancel); d > 400*time.Millisecond {
				t.Fatalf("direct cancel during cooldown took too long: %v", d)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for direct cancel during cooldown")
		}
	})
}
