package task

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"kamiyadown/bilibili"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func deterministicPayload(size int) []byte {
	out := make([]byte, size)
	for i := range out {
		out[i] = byte((i*31 + 17) & 0xFF)
	}
	return out
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

type slowTrickleReader struct {
	ctx       context.Context
	data      []byte
	pos       int
	chunkSize int
	interval  time.Duration
}

func (r *slowTrickleReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	timer := time.NewTimer(r.interval)
	select {
	case <-r.ctx.Done():
		timer.Stop()
		return 0, r.ctx.Err()
	case <-timer.C:
	}
	limit := r.chunkSize
	if limit > len(p) {
		limit = len(p)
	}
	if rem := len(r.data) - r.pos; limit > rem {
		limit = rem
	}
	n := copy(p[:limit], r.data[r.pos:r.pos+limit])
	r.pos += n
	return n, nil
}

func parseRangeHeader(h string, total int) (int, int, bool) {
	h = strings.TrimSpace(h)
	if !strings.HasPrefix(h, "bytes=") {
		return 0, 0, false
	}
	spec := strings.TrimPrefix(h, "bytes=")
	dash := strings.IndexByte(spec, '-')
	if dash < 0 {
		return 0, 0, false
	}
	startStr := spec[:dash]
	endStr := spec[dash+1:]
	if startStr == "" {
		return 0, 0, false
	}
	start, err := strconv.Atoi(startStr)
	if err != nil || start < 0 || start >= total {
		return 0, 0, false
	}
	end := total - 1
	if endStr != "" {
		end, err = strconv.Atoi(endStr)
		if err != nil || end < start {
			return 0, 0, false
		}
		if end >= total {
			end = total - 1
		}
	}
	return start, end, true
}

func TestReproWriteResponseAtSlowTrickleIdleTimeout(t *testing.T) {
	payload := deterministicPayload(256*1024 + 37*1024)
	const (
		idleTimeout = 200 * time.Millisecond
		chunkSize   = 8 * 1024
		interval    = 20 * time.Millisecond // 32 * 20ms = 640ms to fill 256 KiB buffer (> 200ms idleTimeout)
	)
	tmpFile, err := os.CreateTemp(t.TempDir(), "trickle-*.bin")
	if err != nil {
		t.Fatal(err)
	}
	defer tmpFile.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	idle := time.AfterFunc(idleTimeout, cancel)
	defer idle.Stop()

	var flushed atomic.Int64
	var activityCalls atomic.Int64
	reader := &slowTrickleReader{
		ctx:       ctx,
		data:      payload,
		chunkSize: chunkSize,
		interval:  interval,
	}

	start := time.Now()
	n, err := writeResponseAt(tmpFile, reader, 0, func(delta int64) {
		flushed.Add(delta)
	}, func() {
		activityCalls.Add(1)
		idle.Reset(idleTimeout)
	})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("slow trickle falsely canceled after %v (returned n=%d, flushed=%d, activity=%d, expected=%d): %v",
			elapsed, n, flushed.Load(), activityCalls.Load(), len(payload), err)
	}
	if n != int64(len(payload)) {
		t.Fatalf("short returned byte count: got %d, want %d", n, len(payload))
	}
	if activityCalls.Load() < 32 {
		t.Fatalf("expected onActivity on every non-empty read (>=32), got %d", activityCalls.Load())
	}
	got := make([]byte, len(payload))
	if _, err := tmpFile.ReadAt(got, 0); err != nil {
		t.Fatal(err)
	}
	if sha256Hex(got) != sha256Hex(payload) {
		t.Fatalf("SHA-256 mismatch: got %s, want %s", sha256Hex(got), sha256Hex(payload))
	}
}

func TestWriteResponseAtTailEOFAndWriteError(t *testing.T) {
	t.Run("below_256KiB_nonzero_offset", func(t *testing.T) {
		const (
			fileSize = 32 * 1024
			offset   = 4096
			dataLen  = 13579
		)
		sentinel := bytes.Repeat([]byte{0xAA}, fileSize)
		payload := deterministicPayload(dataLen)

		path := filepath.Join(t.TempDir(), "tail-small.bin")
		if err := os.WriteFile(path, sentinel, 0600); err != nil {
			t.Fatal(err)
		}
		f, err := os.OpenFile(path, os.O_RDWR, 0600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()

		var progressSum int64
		n, err := writeResponseAt(f, &chunkedReader{data: payload, chunk: 3 * 1024}, offset, func(delta int64) {
			progressSum += delta
		}, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if n != int64(dataLen) {
			t.Fatalf("returned n=%d, want %d", n, dataLen)
		}
		if progressSum != int64(dataLen) {
			t.Fatalf("onProgress sum=%d, want %d", progressSum, dataLen)
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got[:offset], sentinel[:offset]) {
			t.Fatal("prefix sentinel bytes were corrupted")
		}
		if !bytes.Equal(got[offset+dataLen:], sentinel[offset+dataLen:]) {
			t.Fatal("suffix sentinel bytes were corrupted")
		}
		if sha256Hex(got[offset:offset+dataLen]) != sha256Hex(payload) {
			t.Fatalf("written SHA-256 mismatch at offset %d", offset)
		}
	})

	t.Run("above_256KiB_unaligned_tail", func(t *testing.T) {
		const (
			offset  = 1024
			dataLen = 256*1024 + 37123
		)
		payload := deterministicPayload(dataLen)

		path := filepath.Join(t.TempDir(), "tail-large.bin")
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := f.Truncate(offset + dataLen); err != nil {
			t.Fatal(err)
		}

		var progressSum int64
		n, err := writeResponseAt(f, &chunkedReader{data: payload, chunk: 7 * 1024}, offset, func(delta int64) {
			progressSum += delta
		}, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if n != int64(dataLen) {
			t.Fatalf("returned n=%d, want %d", n, dataLen)
		}
		if progressSum != int64(dataLen) {
			t.Fatalf("onProgress sum=%d, want %d", progressSum, dataLen)
		}
		got := make([]byte, dataLen)
		if _, err := f.ReadAt(got, offset); err != nil {
			t.Fatal(err)
		}
		if sha256Hex(got) != sha256Hex(payload) {
			t.Fatalf("written SHA-256 mismatch at offset %d", offset)
		}
	})

	t.Run("eof_flush_write_error_propagated", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "readonly.bin")
		if err := os.WriteFile(path, bytes.Repeat([]byte{0x00}, 16*1024), 0600); err != nil {
			t.Fatal(err)
		}
		f, err := os.OpenFile(path, os.O_RDONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()

		payload := deterministicPayload(8192)
		n, err := writeResponseAt(f, bytes.NewReader(payload), 0, nil, nil)
		if err == nil {
			t.Fatalf("expected write error on read-only file EOF flush, got nil (n=%d)", n)
		}
		if n != 0 {
			t.Fatalf("expected n=0 on failed EOF flush, got %d", n)
		}
	})
}

type chunkedReader struct {
	data  []byte
	pos   int
	chunk int
}

func (r *chunkedReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	limit := r.chunk
	if limit > len(p) {
		limit = len(p)
	}
	if rem := len(r.data) - r.pos; limit > rem {
		limit = rem
	}
	n := copy(p[:limit], r.data[r.pos:r.pos+limit])
	r.pos += n
	return n, nil
}

func TestUnalignedMultiChunkDownloadNoDuplicateUpstream(t *testing.T) {
	cases := []struct {
		name         string
		size         int
		wantRequests int64
	}{
		{name: "probe_plus_unaligned_tail", size: 600123, wantRequests: 2},
		{name: "probe_plus_2MiB_plus_small_tail", size: 2*1024*1024 + 300123, wantRequests: 3},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			payload := deterministicPayload(tc.size)
			wantHash := sha256Hex(payload)
			var reqCount atomic.Int64
			var bytesServed atomic.Int64

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reqCount.Add(1)
				rng := r.Header.Get("Range")
				start, end, ok := parseRangeHeader(rng, len(payload))
				if !ok {
					http.Error(w, "bad range: "+rng, http.StatusRequestedRangeNotSatisfiable)
					return
				}
				slice := payload[start : end+1]
				bytesServed.Add(int64(len(slice)))
				w.Header().Set("Accept-Ranges", "bytes")
				w.Header().Set("ETag", `"fixture-unaligned-v1"`)
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
				w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(slice)
			}))
			defer srv.Close()

			task := newTestTask(t)
			err := DownloadMediaWithMirrors(&bilibili.BiliClient{}, []string{srv.URL}, task, "video", 4)
			if err != nil {
				t.Fatalf("DownloadMediaWithMirrors failed: %v (requests=%d, served=%d)", err, reqCount.Load(), bytesServed.Load())
			}
			got, err := os.ReadFile(filepath.Join(task.Folder, "1.video"))
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != tc.size {
				t.Fatalf("file size=%d, want %d", len(got), tc.size)
			}
			if sha256Hex(got) != wantHash {
				t.Fatalf("SHA-256 mismatch: got %s, want %s", sha256Hex(got), wantHash)
			}
			if reqCount.Load() != tc.wantRequests {
				t.Fatalf("upstream requests=%d, want %d (served=%d, expected=%d)",
					reqCount.Load(), tc.wantRequests, bytesServed.Load(), tc.size)
			}
			if bytesServed.Load() != int64(tc.size) {
				t.Fatalf("upstream duplicate/missing bytes: served=%d, want %d", bytesServed.Load(), tc.size)
			}
			if snap := task.Snapshot(); snap.DownloadedBytes != int64(tc.size) {
				t.Fatalf("snapshot DownloadedBytes=%d, want %d", snap.DownloadedBytes, tc.size)
			}
		})
	}
}

type zeroReadThenEOFReader struct {
	zerosLeft int
	data      []byte
	sent      bool
}

func (r *zeroReadThenEOFReader) Read(p []byte) (int, error) {
	if r.zerosLeft > 0 {
		r.zerosLeft--
		return 0, nil
	}
	if !r.sent {
		r.sent = true
		n := copy(p, r.data)
		return n, nil
	}
	return 0, io.EOF
}

func TestDownloadSlowTrickleSucceedsAndRealStallCancels(t *testing.T) {
	origTimeout := downloadIdleTimeout
	downloadIdleTimeout = 240 * time.Millisecond
	defer func() { downloadIdleTimeout = origTimeout }()

	t.Run("ranged_slow_trickle_succeeds", func(t *testing.T) {
		payload := deterministicPayload(600123) // probe 256 KiB + unaligned tail (>= 512 KiB concurrent threshold)
		wantHash := sha256Hex(payload)
		var reqCount atomic.Int64
		var bytesServed atomic.Int64

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reqCount.Add(1)
			rng := r.Header.Get("Range")
			var slice []byte
			if rng == "" {
				slice = payload
				w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
				w.WriteHeader(http.StatusOK)
			} else {
				start, end, ok := parseRangeHeader(rng, len(payload))
				if !ok {
					http.Error(w, "bad range", http.StatusRequestedRangeNotSatisfiable)
					return
				}
				slice = payload[start : end+1]
				w.Header().Set("Accept-Ranges", "bytes")
				w.Header().Set("ETag", `"trickle-v1"`)
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
				w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
				w.WriteHeader(http.StatusPartialContent)
			}
			bytesServed.Add(int64(len(slice)))
			flusher, _ := w.(http.Flusher)
			for off := 0; off < len(slice); off += 8 * 1024 {
				chunkEnd := off + 8*1024
				if chunkEnd > len(slice) {
					chunkEnd = len(slice)
				}
				if _, err := w.Write(slice[off:chunkEnd]); err != nil {
					return
				}
				if flusher != nil {
					flusher.Flush()
				}
				time.Sleep(20 * time.Millisecond) // 32 * 20ms = 640ms > 240ms idle timeout to fill 256 KiB
			}
		}))
		defer srv.Close()

		task := newTestTask(t)
		if err := DownloadMediaWithMirrors(&bilibili.BiliClient{}, []string{srv.URL}, task, "video", 4); err != nil {
			t.Fatalf("ranged slow trickle failed: %v (requests=%d, served=%d)", err, reqCount.Load(), bytesServed.Load())
		}
		got, err := os.ReadFile(filepath.Join(task.Folder, "1.video"))
		if err != nil {
			t.Fatal(err)
		}
		if sha256Hex(got) != wantHash {
			t.Fatalf("SHA-256 mismatch")
		}
		if reqCount.Load() != 2 {
			t.Fatalf("upstream requests=%d, want 2", reqCount.Load())
		}
		if bytesServed.Load() != int64(len(payload)) {
			t.Fatalf("upstream served=%d, want %d", bytesServed.Load(), len(payload))
		}
	})

	t.Run("single_stream_slow_trickle_succeeds", func(t *testing.T) {
		payload := deterministicPayload(128 * 1024)
		wantHash := sha256Hex(payload)
		var reqCount atomic.Int64

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reqCount.Add(1)
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			w.WriteHeader(http.StatusOK)
			flusher, _ := w.(http.Flusher)
			for off := 0; off < len(payload); off += 8 * 1024 {
				chunkEnd := off + 8*1024
				if chunkEnd > len(payload) {
					chunkEnd = len(payload)
				}
				if _, err := w.Write(payload[off:chunkEnd]); err != nil {
					return
				}
				if flusher != nil {
					flusher.Flush()
				}
				time.Sleep(20 * time.Millisecond) // 16 * 20ms = 320ms > 240ms idle timeout
			}
		}))
		defer srv.Close()

		task := newTestTask(t)
		if err := DownloadMediaWithMirrors(&bilibili.BiliClient{}, []string{srv.URL}, task, "video", 1); err != nil {
			t.Fatalf("single-stream slow trickle failed: %v", err)
		}
		got, err := os.ReadFile(filepath.Join(task.Folder, "1.video"))
		if err != nil {
			t.Fatal(err)
		}
		if sha256Hex(got) != wantHash {
			t.Fatalf("SHA-256 mismatch")
		}
		if reqCount.Load() != 1 {
			t.Fatalf("upstream requests=%d, want 1", reqCount.Load())
		}
	})

	t.Run("real_stall_cancels_on_idle_timeout", func(t *testing.T) {
		payload := deterministicPayload(512 * 1024)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start, end, ok := parseRangeHeader(r.Header.Get("Range"), len(payload))
			if !ok {
				http.Error(w, "bad range", http.StatusRequestedRangeNotSatisfiable)
				return
			}
			slice := payload[start : end+1]
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
			w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
			w.WriteHeader(http.StatusPartialContent)
			if len(slice) > 16*1024 {
				_, _ = w.Write(slice[:16*1024])
			} else {
				_, _ = w.Write(slice)
			}
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			<-r.Context().Done()
		}))
		defer srv.Close()

		task := newTestTask(t)
		start := time.Now()
		err := DownloadMediaWithMirrors(&bilibili.BiliClient{}, []string{srv.URL}, task, "video", 4)
		elapsed := time.Since(start)
		if err == nil {
			t.Fatal("expected idle timeout cancellation on stalled stream, got nil")
		}
		if elapsed > 1500*time.Millisecond {
			t.Fatalf("stalled stream took too long to cancel: %v", elapsed)
		}
		if _, statErr := os.Stat(filepath.Join(task.Folder, "1.video")); !os.IsNotExist(statErr) {
			t.Fatalf("final fragment should not exist after stalled download cancel, statErr=%v", statErr)
		}
	})

	t.Run("zero_byte_reads_do_not_prevent_idle_timeout", func(t *testing.T) {
		tmpFile, err := os.CreateTemp(t.TempDir(), "zero-read-*.bin")
		if err != nil {
			t.Fatal(err)
		}
		defer tmpFile.Close()

		var activity atomic.Int64
		reader := &zeroReadThenEOFReader{zerosLeft: 5, data: []byte("abc")}
		n, err := writeResponseAt(tmpFile, reader, 0, nil, func() {
			activity.Add(1)
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if n != 3 {
			t.Fatalf("n=%d, want 3", n)
		}
		if activity.Load() != 1 {
			t.Fatalf("expected onActivity=1 (ignoring 5 zero-byte reads), got %d", activity.Load())
		}
	})
}
