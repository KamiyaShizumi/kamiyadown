package task

import (
	"kamiyadown/bilibili"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const progressInterval = 200 * time.Millisecond
var downloadIdleTimeout = 45 * time.Second
const probeChunkBytes int64 = 256 * 1024

// idleResetter throttles time.Timer.Reset calls across concurrent workers.
type idleResetter struct {
	timer       *time.Timer
	timeout     time.Duration
	minInterval int64
	lastNanos   atomic.Int64
}

func newIdleResetter(t *time.Timer, timeout time.Duration) *idleResetter {
	if timeout <= 0 {
		timeout = downloadIdleTimeout
	}
	minInterval := time.Second
	if quarter := timeout / 4; quarter < minInterval {
		minInterval = quarter
	}
	if minInterval < time.Millisecond {
		minInterval = time.Millisecond
	}
	r := &idleResetter{
		timer:       t,
		timeout:     timeout,
		minInterval: int64(minInterval),
	}
	r.lastNanos.Store(time.Now().UnixNano())
	return r
}

func (r *idleResetter) Touch() {
	if r == nil || r.timer == nil {
		return
	}
	now := time.Now().UnixNano()
	prev := r.lastNanos.Load()
	if now-prev >= r.minInterval && r.lastNanos.CompareAndSwap(prev, now) {
		r.timer.Reset(r.timeout)
	}
}

var copyBuffers = sync.Pool{New: func() any { buffer := make([]byte, 256*1024); return &buffer }}

var (
	testWriteHookMu sync.RWMutex
	testWriteAtHook func(path string, offset int64, n int) error
)

// SetWriteAtHookForTest injects a write-error hook for deterministic out-of-space tests.
func SetWriteAtHookForTest(fn func(path string, offset int64, n int) error) func() {
	testWriteHookMu.Lock()
	prev := testWriteAtHook
	testWriteAtHook = fn
	testWriteHookMu.Unlock()
	return func() {
		testWriteHookMu.Lock()
		testWriteAtHook = prev
		testWriteHookMu.Unlock()
	}
}

func runWriteAtHook(path string, offset int64, n int) error {
	testWriteHookMu.RLock()
	fn := testWriteAtHook
	testWriteHookMu.RUnlock()
	if fn == nil {
		return nil
	}
	return fn(path, offset, n)
}

type countingWriter struct {
	target  io.Writer
	current int64
	report  func(int64)
}

func (w *countingWriter) Write(data []byte) (int, error) {
	n, err := w.target.Write(data)
	w.current += int64(n)
	if n > 0 && w.report != nil {
		w.report(w.current)
	}
	return n, err
}

func copyStream(target io.Writer, source io.Reader, report func(int64)) (int64, error) {
	buffer := copyBuffers.Get().(*[]byte)
	defer copyBuffers.Put(buffer)
	writer := &countingWriter{target: target, report: report}
	// Hide WriterTo/ReaderFrom so the bounded shared buffer is also used by
	// in-memory readers and files instead of an unbounded one-shot write.
	return io.CopyBuffer(writer, struct{ io.Reader }{source}, *buffer)
}

func urlHost(raw string) string {
	if u, err := url.Parse(raw); err == nil {
		return u.Hostname()
	}
	return ""
}

// rankCandidateURLs deduplicates URLs and prioritizes high-speed upos/mirror CDNs over throttled PCDN nodes.
func rankCandidateURLs(primary string, backups []string) []string {
	seen := make(map[string]struct{}, 1+len(backups))
	var fast, normal, slow []string
	add := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		if _, exists := seen[raw]; exists {
			return
		}
		seen[raw] = struct{}{}
		host := strings.ToLower(urlHost(raw))
		switch {
		case strings.Contains(host, "mcdn.bilivideo") || strings.Contains(host, "szbdyd.com") || strings.Contains(host, ".pcdn."):
			slow = append(slow, raw)
		case strings.HasPrefix(host, "upos-") || strings.Contains(host, "akamaized"):
			fast = append(fast, raw)
		default:
			normal = append(normal, raw)
		}
	}
	add(primary)
	for _, b := range backups {
		add(b)
	}
	out := make([]string, 0, len(seen))
	out = append(out, fast...)
	out = append(out, normal...)
	out = append(out, slow...)
	return out
}

func parseContentRange(header string) (start, end, total int64, ok bool) {
	header = strings.TrimSpace(header)
	if !strings.HasPrefix(strings.ToLower(header), "bytes ") {
		return 0, 0, 0, false
	}
	rest := strings.TrimSpace(header[6:])
	slash := strings.IndexByte(rest, '/')
	if slash <= 0 {
		return 0, 0, 0, false
	}
	rangePart, totalPart := rest[:slash], rest[slash+1:]
	dash := strings.IndexByte(rangePart, '-')
	if dash <= 0 {
		return 0, 0, 0, false
	}
	s, err1 := strconv.ParseInt(rangePart[:dash], 10, 64)
	e, err2 := strconv.ParseInt(rangePart[dash+1:], 10, 64)
	t, err3 := strconv.ParseInt(totalPart, 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || s < 0 || e < s || t <= e {
		return 0, 0, 0, false
	}
	return s, e, t, true
}

func fetchWithMirrorRetry(ctx context.Context, urls []string, attemptOffset int, fn func(rawURL string) (*http.Response, error)) (*http.Response, string, error) {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		targetURL := urls[(attempt+attemptOffset)%len(urls)]
		response, err := fn(targetURL)
		if err == nil {
			return response, targetURL, nil
		}
		lastErr = err
		var status *bilibili.HTTPStatusError
		if errors.As(err, &status) && status.Code != http.StatusTooManyRequests && status.Code < 500 {
			return nil, targetURL, err
		}
		if attempt == 2 {
			return nil, targetURL, err
		}
		timer := time.NewTimer(time.Duration(1<<attempt) * 200 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, targetURL, ctx.Err()
		case <-timer.C:
		}
	}
	return nil, "", lastErr
}

func DownloadMedia(client *bilibili.BiliClient, rawURL string, t *Task, media string) error {
	return DownloadMediaWithMirrors(client, []string{rawURL}, t, media, GetDownloadThreads())
}

func DownloadMediaWithMirrors(client *bilibili.BiliClient, rawURLs []string, t *Task, media string, threads int) error {
	if media != "audio" && media != "video" {
		return errors.New("无效的媒体类型")
	}
	urls := rankCandidateURLs("", rawURLs)
	if len(urls) == 0 {
		return errors.New("缺少有效的媒体下载地址")
	}
	if threads < 1 {
		threads = 1
	}
	t.setPhase(media)
	ctx, cancel := context.WithCancel(t.context())
	defer cancel()
	timeout := downloadIdleTimeout
	idle := time.AfterFunc(timeout, cancel)
	defer idle.Stop()
	idleGuard := newIdleResetter(idle, timeout)

	useRange := threads > 1
	var usedURL string
	response, usedURL, err := fetchWithMirrorRetry(ctx, urls, 0, func(u string) (*http.Response, error) {
		if useRange {
			return client.StreamRangeGET(ctx, u, 0, probeChunkBytes-1)
		}
		return client.StreamGET(ctx, u)
	})
	if err != nil {
		return err
	}
	defer response.Body.Close()

	// Single-stream fallback when server returns 200 OK or single-thread mode is requested.
	if response.StatusCode == http.StatusOK {
		if response.ContentLength == 0 {
			return errors.New("下载服务器未返回完整的媒体内容")
		}
		return streamSingleResponse(ctx, client, response, usedURL, t, media, idleGuard)
	}

	if response.StatusCode != http.StatusPartialContent || !useRange {
		return errors.New("下载服务器未返回完整的媒体内容")
	}

	start, end, total, ok := parseContentRange(response.Header.Get("Content-Range"))
	if !ok || start != 0 {
		return errors.New("下载服务器返回了无效的分段响应")
	}

	fragment := filepath.Join(t.Folder, strconv.FormatInt(t.ID, 10)+"."+media)
	file, err := os.CreateTemp(t.Folder, strconv.FormatInt(t.ID, 10)+"."+media+".part-*")
	if err != nil {
		return err
	}
	temporary := file.Name()
	defer os.Remove(temporary)
	defer file.Close()

	if err := file.Truncate(total); err != nil {
		return err
	}

	var downloaded atomic.Int64
	var retries atomic.Int32
	host := urlHost(usedURL)
	t.setTrackMeta(media, host, 1, 0, 1, 0)
	t.reportDownload(media, 0, total, 0, time.Now())

	// Write the already-received probe chunk [0, end] directly at offset 0.
	firstChunkBytes, err := writeResponseAt(file, response.Body, 0, func(n int64) {
		downloaded.Add(n)
	}, idleGuard.Touch)
	response.Body.Close()
	if err != nil {
		return err
	}
	expectedFirst := end - start + 1
	if firstChunkBytes != expectedFirst {
		return fmt.Errorf("下载首段不完整：收到 %d 字节，预期 %d 字节", firstChunkBytes, expectedFirst)
	}

	// If the entire file fit into the probe response, finish immediately.
	if end+1 >= total {
		if err = file.Close(); err != nil {
			return err
		}
		if err = os.Rename(temporary, fragment); err != nil {
			return err
		}
		t.setTrackMeta(media, host, 0, 1, 1, 0)
		t.reportDownload(media, total, total, 0, time.Now())
		t.completeDownload(media)
		return nil
	}

	// Build dynamic chunks for the remaining [end+1, total-1].
	remaining := total - (end + 1)
	chunkSize := remaining / int64(threads*4)
	const minChunk = 2 * 1024 * 1024
	const maxChunk = 8 * 1024 * 1024
	if chunkSize < minChunk {
		chunkSize = minChunk
	} else if chunkSize > maxChunk {
		chunkSize = maxChunk
	}
	type byteRange struct {
		start int64
		end   int64
	}
	var chunks []byteRange
	for pos := end + 1; pos < total; pos += chunkSize {
		chunkEnd := pos + chunkSize - 1
		if chunkEnd >= total {
			chunkEnd = total - 1
		}
		chunks = append(chunks, byteRange{start: pos, end: chunkEnd})
	}
	totalChunks := 1 + len(chunks)
	var chunksDone atomic.Int32
	chunksDone.Store(1)

	workerCount := threads
	if workerCount > len(chunks) {
		workerCount = len(chunks)
	}
	t.setTrackMeta(media, host, workerCount, 1, totalChunks, 0)

	// Start periodic speed & telemetry sampler.
	samplerDone := make(chan struct{})
	go func() {
		defer close(samplerDone)
		ticker := time.NewTicker(progressInterval)
		defer ticker.Stop()
		lastTime := time.Now()
		lastBytes := downloaded.Load()
		speed := 0.0
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				cur := downloaded.Load()
				elapsed := now.Sub(lastTime).Seconds()
				if elapsed > 0 {
					instant := float64(cur-lastBytes) / elapsed
					if speed == 0 {
						speed = instant
					} else {
						speed = speed*0.65 + instant*0.35
					}
					t.setTrackMeta(media, host, workerCount, int(chunksDone.Load()), totalChunks, int(retries.Load()))
					t.reportDownload(media, cur, total, speed, now)
					lastTime, lastBytes = now, cur
				}
			}
		}
	}()

	var nextIdx atomic.Int32
	var errOnce sync.Once
	var firstErr error
	var wg sync.WaitGroup

	for w := 0; w < workerCount; w++ {
		wg.Add(1)
		workerID := w
		go func() {
			defer wg.Done()
			for {
				idx := int(nextIdx.Add(1) - 1)
				if idx >= len(chunks) {
					return
				}
				if ctx.Err() != nil {
					return
				}
				c := chunks[idx]
				chunkErr := downloadChunkWithRetry(ctx, client, urls, workerID, file, c.start, c.end, &downloaded, &retries, idleGuard)
				if chunkErr != nil {
					errOnce.Do(func() {
						firstErr = chunkErr
						cancel()
					})
					return
				}
				chunksDone.Add(1)
			}
		}()
	}
	wg.Wait()
	cancel()
	<-samplerDone

	if firstErr != nil {
		return firstErr
	}
	if downloaded.Load() != total {
		return fmt.Errorf("下载内容不完整：收到 %d 字节，预期 %d 字节", downloaded.Load(), total)
	}
	if err = file.Close(); err != nil {
		return err
	}
	if err = os.Rename(temporary, fragment); err != nil {
		return err
	}
	t.setTrackMeta(media, host, 0, totalChunks, totalChunks, int(retries.Load()))
	t.reportDownload(media, total, total, 0, time.Now())
	t.completeDownload(media)
	return nil
}

func downloadChunkWithRetry(
	ctx context.Context,
	client *bilibili.BiliClient,
	urls []string,
	mirrorOffset int,
	file *os.File,
	start, end int64,
	downloaded *atomic.Int64,
	retries *atomic.Int32,
	idleGuard *idleResetter,
) error {
	expected := end - start + 1
	var writtenForChunk int64
	for attempt := 0; attempt < 4; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		targetURL := urls[(mirrorOffset+attempt)%len(urls)]
		reqStart := start + writtenForChunk
		resp, err := client.StreamRangeGET(ctx, targetURL, reqStart, end)
		if err != nil {
			var status *bilibili.HTTPStatusError
			if errors.As(err, &status) && status.Code != http.StatusTooManyRequests && status.Code < 500 {
				return err
			}
			if attempt == 3 {
				return err
			}
			retries.Add(1)
			timer := time.NewTimer(time.Duration(1<<attempt) * 200 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
			continue
		}
		if resp.StatusCode != http.StatusPartialContent {
			resp.Body.Close()
			return errors.New("分段请求未返回 206 Partial Content")
		}
		if crStart, _, _, ok := parseContentRange(resp.Header.Get("Content-Range")); ok && crStart != reqStart {
			resp.Body.Close()
			return fmt.Errorf("分段起始偏移不匹配：返回 %d，预期 %d", crStart, reqStart)
		}
		remaining := end - reqStart + 1
		n, writeErr := writeResponseAt(file, io.LimitReader(resp.Body, remaining), reqStart, func(delta int64) {
			downloaded.Add(delta)
		}, idleGuard.Touch)
		resp.Body.Close()
		writtenForChunk += n
		if writeErr == nil && writtenForChunk == expected {
			return nil
		}
		if IsDiskFullError(writeErr) {
			return writeErr
		}
		if attempt == 3 {
			if writeErr != nil {
				return writeErr
			}
			return fmt.Errorf("分段写入不完整：收到 %d 字节，预期 %d 字节", writtenForChunk, expected)
		}
		retries.Add(1)
	}
	return errors.New("分段下载失败")
}

// writeResponseAt coalesces small TCP/HTTP2 reads into the pooled 256 KiB buffer before issuing WriteAt.
// onActivity is invoked on every non-empty read so idle-timeout liveness is decoupled from disk flushes.
func writeResponseAt(file *os.File, body io.Reader, offset int64, onProgress func(int64), onActivity func()) (int64, error) {
	bufPtr := copyBuffers.Get().(*[]byte)
	defer copyBuffers.Put(bufPtr)
	buf := *bufPtr
	var total int64
	buffered := 0

	flush := func() error {
		if buffered == 0 {
			return nil
		}
		if hookErr := runWriteAtHook(file.Name(), offset+total, buffered); hookErr != nil {
			return hookErr
		}
		wn, writeErr := file.WriteAt(buf[:buffered], offset+total)
		total += int64(wn)
		if wn > 0 && onProgress != nil {
			onProgress(int64(wn))
		}
		if writeErr != nil {
			return writeErr
		}
		if wn != buffered {
			return io.ErrShortWrite
		}
		buffered = 0
		return nil
	}

	for {
		n, readErr := body.Read(buf[buffered:])
		if n > 0 {
			if onActivity != nil {
				onActivity()
			}
			buffered += n
			if buffered >= len(buf) {
				if err := flush(); err != nil {
					return total, err
				}
			}
		}
		if readErr == io.EOF {
			err := flush()
			return total, err
		}
		if readErr != nil {
			if ferr := flush(); ferr != nil {
				return total, ferr
			}
			return total, readErr
		}
	}
}

func streamSingleResponse(ctx context.Context, client *bilibili.BiliClient, response *http.Response, usedURL string, t *Task, media string, idleGuard *idleResetter) error {
	fragment := filepath.Join(t.Folder, strconv.FormatInt(t.ID, 10)+"."+media)
	file, err := os.CreateTemp(t.Folder, strconv.FormatInt(t.ID, 10)+"."+media+".part-*")
	if err != nil {
		return err
	}
	temporary := file.Name()
	defer os.Remove(temporary)
	defer file.Close()

	totalExpected := response.ContentLength
	acceptRanges := strings.Contains(strings.ToLower(response.Header.Get("Accept-Ranges")), "bytes")
	etag := strings.TrimSpace(response.Header.Get("ETag"))
	ifRange := etag
	if ifRange == "" || strings.HasPrefix(ifRange, "W/") {
		ifRange = strings.TrimSpace(response.Header.Get("Last-Modified"))
	}

	lastTime, lastBytes := time.Now(), int64(0)
	speed := float64(0)
	host := urlHost(usedURL)
	retries := 0
	t.setTrackMeta(media, host, 1, 0, 1, retries)
	t.reportDownload(media, 0, totalExpected, 0, lastTime)

	report := func(current int64) {
		now := time.Now()
		elapsed := now.Sub(lastTime)
		idleGuard.Touch()
		if elapsed < progressInterval {
			return
		}
		instant := float64(current-lastBytes) / elapsed.Seconds()
		if speed == 0 {
			speed = instant
		} else {
			speed = speed*0.65 + instant*0.35
		}
		t.reportDownload(media, current, totalExpected, speed, now)
		lastTime, lastBytes = now, current
	}

	written, err := copyStream(file, response.Body, report)
	// Transparently resume dropped single-stream downloads using Range + If-Range when supported (0 duplicate bytes).
	for err != nil && !IsDiskFullError(err) && ctx.Err() == nil && acceptRanges && ifRange != "" && totalExpected > 0 && written > 0 && written < totalExpected && retries < 3 {
		retries++
		t.setTrackMeta(media, host, 1, 0, 1, retries)
		resumeResp, rerr := client.StreamRequest(ctx, usedURL, fmt.Sprintf("bytes=%d-", written), ifRange)
		if rerr != nil {
			err = rerr
			continue
		}
		if resumeResp.StatusCode != http.StatusPartialContent {
			resumeResp.Body.Close()
			err = errors.New("单流续传未返回 206 Partial Content")
			break
		}
		crStart, _, crTotal, ok := parseContentRange(resumeResp.Header.Get("Content-Range"))
		if !ok || crStart != written || (crTotal > 0 && crTotal != totalExpected) {
			resumeResp.Body.Close()
			err = errors.New("单流续传 Content-Range 不匹配")
			break
		}
		resumeETag := strings.TrimSpace(resumeResp.Header.Get("ETag"))
		if etag != "" && !strings.HasPrefix(etag, "W/") && resumeETag != "" && !strings.HasPrefix(resumeETag, "W/") && resumeETag != etag {
			resumeResp.Body.Close()
			err = errors.New("上游媒体已变更，无法安全单流续传")
			break
		}
		baseWritten := written
		more, cerr := copyStream(file, resumeResp.Body, func(cur int64) {
			report(baseWritten + cur)
		})
		resumeResp.Body.Close()
		written += more
		err = cerr
	}
	if err != nil {
		return err
	}
	if totalExpected >= 0 && written != totalExpected {
		return fmt.Errorf("下载内容不完整：收到 %d 字节，预期 %d 字节", written, totalExpected)
	}
	if written == 0 {
		return errors.New("下载内容为空")
	}
	if err = file.Close(); err != nil {
		return err
	}
	if err = os.Rename(temporary, fragment); err != nil {
		return err
	}
	t.setTrackMeta(media, host, 0, 1, 1, retries)
	t.reportDownload(media, written, totalExpected, 0, time.Now())
	t.completeDownload(media)
	return nil
}
