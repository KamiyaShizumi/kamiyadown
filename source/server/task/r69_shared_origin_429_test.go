package task

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"kamiyadown/bilibili"
	"kamiyadown/danmaku"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func encodeVarint(v uint64) []byte {
	var buf [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(buf[:], v)
	return buf[:n]
}

func pbTag(field uint64, wire uint64) []byte {
	return encodeVarint((field << 3) | wire)
}

func pbBytes(field uint64, data []byte) []byte {
	var out []byte
	out = append(out, pbTag(field, 2)...)
	out = append(out, encodeVarint(uint64(len(data)))...)
	out = append(out, data...)
	return out
}

func pbInt(field uint64, v uint64) []byte {
	var out []byte
	out = append(out, pbTag(field, 0)...)
	out = append(out, encodeVarint(v)...)
	return out
}

func buildMinimalSegReply(id uint64, progressMs uint64, text string) []byte {
	var elem []byte
	elem = append(elem, pbInt(1, id)...)
	elem = append(elem, pbInt(2, progressMs)...)
	elem = append(elem, pbInt(3, 1)...)
	elem = append(elem, pbInt(4, 25)...)
	elem = append(elem, pbInt(5, 0xFFFFFF)...)
	elem = append(elem, pbBytes(7, []byte(text))...)
	return pbBytes(1, elem)
}

func TestR69_SubtitleAndMediaShareOriginCooldownAndLongWait(t *testing.T) {
	resetOriginThrottlesForTest()
	payload, _ := buildDeterministicPayload(256*1024, uint64(r67Seed+691))
	srtBody := "1\n00:00:00,000 --> 00:00:02,000\nR69 共享限流测试字幕\n\n"

	var mediaReqs, subReqs atomic.Int64
	var mu sync.Mutex
	var first429At, subSuccessAt time.Time

	srvA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
			w.Header().Set("ETag", `"r69-m1"`)
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
		case "/sub.srt":
			subReqs.Add(1)
			mu.Lock()
			subSuccessAt = time.Now()
			mu.Unlock()
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write([]byte(srtBody))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srvA.Close()

	dir := t.TempDir()
	tk := &Task{TaskInDB: TaskInDB{ID: 1, TaskInitOption: TaskInitOption{Folder: dir}}}

	// Start media download; it hits 429 Retry-After: 1 on req #1, then waits and succeeds.
	mediaDone := make(chan error, 1)
	go func() {
		mediaDone <- DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srvA.URL + "/media.bin"}, tk, "video", DownloadOptions{Threads: 1})
	}()

	// Wait until media has recorded the 429 cooldown.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_, _, until := originThrottles.Get(srvA.URL + "/media.bin").Status(1)
		if !until.IsZero() {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Subtitle on the SAME origin must wait out the SAME cooldown and fetch only ONCE.
	subPath, codec, subErr := downloadSubtitleTrack(context.Background(), &bilibili.BiliClient{}, TrackSpec{
		Kind:      "subtitle",
		URL:       srvA.URL + "/sub.srt",
		SubFormat: "srt",
	}, filepath.Join(dir, "1.mt.s0"), tk, 1, nil)
	if subErr != nil {
		t.Fatalf("subtitle failed: %v", subErr)
	}
	if err := <-mediaDone; err != nil {
		t.Fatalf("media failed: %v", err)
	}
	if codec != "srt" || subReqs.Load() != 1 {
		t.Fatalf("expected codec=srt and subReqs=1, got codec=%s subReqs=%d", codec, subReqs.Load())
	}
	gotSub, err := os.ReadFile(subPath)
	if err != nil || string(gotSub) != srtBody {
		t.Fatalf("subtitle content mismatch: err=%v body=%q", err, string(gotSub))
	}
	mu.Lock()
	gap := subSuccessAt.Sub(first429At)
	mu.Unlock()
	if gap < 900*time.Millisecond {
		t.Fatalf("subtitle bypassed shared 429 cooldown: gap=%v", gap)
	}

	// Long Retry-After: 120 via subtitle suppresses media on same origin without affecting Origin B.
	resetOriginThrottlesForTest()
	var longHits atomic.Int64
	srvLong := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		longHits.Add(1)
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srvLong.Close()

	var okHits atomic.Int64
	srvB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		okHits.Add(1)
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte(srtBody))
	}))
	defer srvB.Close()

	t0 := time.Now()
	_, _, sErr := downloadSubtitleTrack(context.Background(), &bilibili.BiliClient{}, TrackSpec{
		Kind:      "subtitle",
		URL:       srvLong.URL + "/sub.srt",
		SubFormat: "srt",
	}, filepath.Join(dir, "long.s0"), tk, 1, nil)
	var rlErr *bilibili.RateLimitError
	if !errors.As(sErr, &rlErr) || !strings.Contains(sErr.Error(), "120") || strings.Contains(sErr.Error(), srvLong.URL) {
		t.Fatalf("expected sanitized RateLimitError mentioning 120s without URL, got: %v", sErr)
	}
	if time.Since(t0) > time.Second {
		t.Fatalf("long Retry-After waited unexpectedly: %v", time.Since(t0))
	}

	// Media on same origin must fail fast with zero additional hits.
	mErr := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srvLong.URL + "/media.bin"}, tk, "video", DownloadOptions{Threads: 1})
	if mErr == nil || longHits.Load() != 1 {
		t.Fatalf("expected suppressed media failure with longHits=1, got err=%v longHits=%d", mErr, longHits.Load())
	}

	// Unrelated Origin B subtitle must succeed immediately.
	if _, _, bErr := downloadSubtitleTrack(context.Background(), &bilibili.BiliClient{}, TrackSpec{
		Kind:      "subtitle",
		URL:       srvB.URL + "/b.srt",
		SubFormat: "srt",
	}, filepath.Join(dir, "b.s0"), tk, 1, nil); bErr != nil {
		t.Fatalf("Origin B subtitle failed: %v", bErr)
	}
	if okHits.Load() != 1 {
		t.Fatalf("expected Origin B okHits=1, got %d", okHits.Load())
	}
}

func TestR69_DanmakuAndMediaShareOriginCooldownAndCancel(t *testing.T) {
	resetOriginThrottlesForTest()
	segData := buildMinimalSegReply(10001, 1500, "R69共享限流弹幕")
	var viewReqs, segReqs, mediaReqs atomic.Int64
	var mu sync.Mutex
	var dm429At, mediaOkAt time.Time

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/view":
			n := viewReqs.Add(1)
			if n == 1 {
				mu.Lock()
				dm429At = time.Now()
				mu.Unlock()
				w.Header().Set("Retry-After", time.Now().UTC().Add(2*time.Second).Format(http.TimeFormat))
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			w.WriteHeader(http.StatusOK)
		case "/seg":
			segReqs.Add(1)
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(segData)
		case "/video.bin":
			mediaReqs.Add(1)
			mu.Lock()
			mediaOkAt = time.Now()
			mu.Unlock()
			payload, _ := buildDeterministicPayload(64*1024, uint64(r67Seed+692))
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	restore := danmaku.SetEndpointsForTest(srv.URL+"/view", srv.URL+"/seg")
	defer restore()

	dir := t.TempDir()
	tk := &Task{TaskInDB: TaskInDB{ID: 10, TaskInitOption: TaskInitOption{Folder: dir, Bvid: "BV1xx411c7mD", Cid: 123, Duration: 60}}}

	dmDone := make(chan error, 1)
	go func() {
		_, _, derr := danmaku.FetchAllWithOptions(context.Background(), &bilibili.BiliClient{}, "BV1xx411c7mD", 123, 60, danmaku.FetchOptions{
			MaxWorkers: 1,
		}, nil)
		dmDone <- derr
	}()

	// Wait until danmaku HTTP-date 429 cooldown is committed.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_, _, until := originThrottles.Get(srv.URL + "/view").Status(1)
		if !until.IsZero() {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Media GET against the same origin must honor the HTTP-date cooldown set by danmaku.
	if err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL + "/video.bin"}, tk, "video", DownloadOptions{Threads: 1}); err != nil {
		t.Fatalf("media failed after danmaku cooldown: %v", err)
	}
	if err := <-dmDone; err != nil {
		t.Fatalf("danmaku fetch failed: %v", err)
	}
	if segReqs.Load() != 1 || mediaReqs.Load() != 1 {
		t.Fatalf("expected segReqs=1 mediaReqs=1, got segReqs=%d mediaReqs=%d", segReqs.Load(), mediaReqs.Load())
	}
	mu.Lock()
	gap := mediaOkAt.Sub(dm429At)
	mu.Unlock()
	if gap < 900*time.Millisecond {
		t.Fatalf("media bypassed HTTP-date cooldown recorded by danmaku: gap=%v", gap)
	}

	// Cancel during danmaku cooldown must exit immediately (< 400ms).
	resetOriginThrottlesForTest()
	srvCancel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srvCancel.Close()
	restore2 := danmaku.SetEndpointsForTest(srvCancel.URL+"/view", srvCancel.URL+"/seg")
	defer restore2()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, _, derr := danmaku.FetchAllWithOptions(ctx, &bilibili.BiliClient{}, "BV1xx411c7mD", 123, 60, danmaku.FetchOptions{MaxWorkers: 1}, nil)
		done <- derr
	}()
	time.Sleep(120 * time.Millisecond)
	tCancel := time.Now()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got: %v", err)
		}
		if d := time.Since(tCancel); d > 400*time.Millisecond {
			t.Fatalf("danmaku cancel during cooldown took too long: %v", d)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for danmaku cancel during cooldown")
	}
	_ = fmt.Sprintf("ok")
}
