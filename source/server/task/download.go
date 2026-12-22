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
const minConcurrentRangeFileBytes int64 = 512 * 1024

// DownloadOptions controls bounded single-file HTTP download behavior.
type DownloadOptions struct {
	Threads           int   // 1 = single stream; >1 = bounded concurrent range (clamped to [1, 16])
	MaxBytesPerSecond int64 // 0 = unlimited; >0 = shared aggregate rate cap across all workers
	MaxTotalRetries   int   // 0 = default bounded budget max(4, min(8, workerCount*2))
	MaxFileBytes      int64 // 0 = unlimited; >0 = strict file size budget enforced before Truncate and on write
	NoOverwrite       bool  // true = refuse to overwrite an existing destination fragment
}

// strongETag returns a trimmed quoted strong ETag, or "" if missing, unquoted, or weak (W/...).
func strongETag(h http.Header) string {
	raw := strings.TrimSpace(h.Get("ETag"))
	if raw == "" || strings.HasPrefix(strings.ToLower(raw), "w/") {
		return ""
	}
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return ""
	}
	return raw
}

// backoffGate coordinates rate-limit backoff across all concurrent workers of a file.
type backoffGate struct {
	untilUnixNano atomic.Int64
}

func (g *backoffGate) DelayFor(d time.Duration) {
	if g == nil || d <= 0 {
		return
	}
	target := time.Now().Add(d).UnixNano()
	for {
		prev := g.untilUnixNano.Load()
		if prev >= target {
			return
		}
		if g.untilUnixNano.CompareAndSwap(prev, target) {
			return
		}
	}
}

func (g *backoffGate) Wait(ctx context.Context) error {
	if g == nil {
		return ctx.Err()
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		until := g.untilUnixNano.Load()
		remaining := time.Until(time.Unix(0, until))
		if remaining <= 0 {
			return nil
		}
		timer := time.NewTimer(remaining)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

type retryBudget struct {
	limit int32
	used  atomic.Int32
}

func newRetryBudget(limit int) *retryBudget {
	if limit < 0 {
		limit = 0
	}
	return &retryBudget{limit: int32(limit)}
}

func (b *retryBudget) Consume() bool {
	if b == nil {
		return true
	}
	for {
		cur := b.used.Load()
		if cur >= b.limit {
			return false
		}
		if b.used.CompareAndSwap(cur, cur+1) {
			return true
		}
	}
}

// sharedRateLimiter enforces an aggregate bytes-per-second cap across concurrent workers.
type sharedRateLimiter struct {
	mu     sync.Mutex
	bps    float64
	burst  float64
	tokens float64
	last   time.Time
}

func newSharedRateLimiter(bps int64) *sharedRateLimiter {
	if bps <= 0 {
		return nil
	}
	burst := float64(bps) / 4
	if burst < 16*1024 {
		burst = 16 * 1024
	}
	if burst > 256*1024 {
		burst = 256 * 1024
	}
	return &sharedRateLimiter{
		bps:    float64(bps),
		burst:  burst,
		tokens: burst,
		last:   time.Now(),
	}
}

func (l *sharedRateLimiter) maxChunk() int {
	if l == nil {
		return 0
	}
	return int(l.burst)
}

func (l *sharedRateLimiter) wait(ctx context.Context, n int) error {
	if l == nil || n <= 0 {
		return ctx.Err()
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		l.mu.Lock()
		now := time.Now()
		if elapsed := now.Sub(l.last).Seconds(); elapsed > 0 {
			l.tokens += elapsed * l.bps
			if l.tokens > l.burst {
				l.tokens = l.burst
			}
			l.last = now
		}
		need := float64(n)
		if l.tokens >= need {
			l.tokens -= need
			l.mu.Unlock()
			return nil
		}
		deficit := need - l.tokens
		waitDur := time.Duration(deficit / l.bps * float64(time.Second))
		if waitDur < time.Millisecond {
			waitDur = time.Millisecond
		}
		l.mu.Unlock()
		timer := time.NewTimer(waitDur)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

type rateLimitedReader struct {
	ctx     context.Context
	src     io.Reader
	limiter *sharedRateLimiter
}

func (r *rateLimitedReader) Read(p []byte) (int, error) {
	if r.limiter == nil {
		return r.src.Read(p)
	}
	maxN := r.limiter.maxChunk()
	if maxN > 0 && len(p) > maxN {
		p = p[:maxN]
	}
	n, err := r.src.Read(p)
	if n > 0 {
		if werr := r.limiter.wait(r.ctx, n); werr != nil {
			return 0, werr
		}
	}
	return n, err
}

type sizeLimitedReader struct {
	src       io.Reader
	limit     int64
	readBytes int64
}

func (r *sizeLimitedReader) Read(p []byte) (int, error) {
	if r.limit <= 0 {
		return r.src.Read(p)
	}
	n, err := r.src.Read(p)
	if n > 0 {
		r.readBytes += int64(n)
		if r.readBytes > r.limit {
			return 0, fmt.Errorf("文件体积超过预算上限（%d 字节）", r.limit)
		}
	}
	return n, err
}

func wrapStreamReader(ctx context.Context, body io.Reader, limiter *sharedRateLimiter, maxBytes int64) io.Reader {
	r := body
	if maxBytes > 0 {
		r = &sizeLimitedReader{src: r, limit: maxBytes}
	}
	if limiter != nil {
		r = &rateLimitedReader{ctx: ctx, src: r, limiter: limiter}
	}
	return r
}

func checkNoOverwrite(path string, enabled bool) error {
	if !enabled {
		return nil
	}
	if _, err := os.Stat(path); err == nil {
		return errors.New("目标文件已存在，未覆盖已有文件")
	} else if !os.IsNotExist(err) {
		return err
	}
	return nil
}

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

func fetchWithMirrorRetry(ctx context.Context, urls []string, attemptOffset int, gate *backoffGate, fn func(rawURL string) (*http.Response, error)) (*http.Response, string, error) {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if err := gate.Wait(ctx); err != nil {
			return nil, "", err
		}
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
		delay := time.Duration(1<<attempt) * 200 * time.Millisecond
		if errors.As(err, &status) && status.RetryAfter > delay {
			delay = status.RetryAfter
		}
		if gate != nil {
			gate.DelayFor(delay)
			continue
		}
		timer := time.NewTimer(delay)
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
	return DownloadMediaWithOptions(client, rawURLs, t, media, DownloadOptions{Threads: threads})
}

func DownloadMediaWithOptions(client *bilibili.BiliClient, rawURLs []string, t *Task, media string, opts DownloadOptions) error {
	if media != "audio" && media != "video" {
		return errors.New("无效的媒体类型")
	}
	urls := rankCandidateURLs("", rawURLs)
	if len(urls) == 0 {
		return errors.New("缺少有效的媒体下载地址")
	}
	threads := opts.Threads
	if threads < 1 {
		threads = 1
	} else if threads > 16 {
		threads = 16
	}
	fragment := filepath.Join(t.Folder, strconv.FormatInt(t.ID, 10)+"."+media)
	if err := checkNoOverwrite(fragment, opts.NoOverwrite); err != nil {
		return err
	}
	t.setPhase(media)
	ctx, cancel := context.WithCancel(t.context())
	defer cancel()
	timeout := downloadIdleTimeout
	idle := time.AfterFunc(timeout, cancel)
	defer idle.Stop()
	idleGuard := newIdleResetter(idle, timeout)
	gate := &backoffGate{}
	limiter := newSharedRateLimiter(opts.MaxBytesPerSecond)

	useRange := threads > 1
	var usedURL string
	response, usedURL, err := fetchWithMirrorRetry(ctx, urls, 0, gate, func(u string) (*http.Response, error) {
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
		return streamSingleResponse(ctx, client, response, usedURL, t, media, idleGuard, limiter, opts)
	}

	if response.StatusCode != http.StatusPartialContent || !useRange {
		return errors.New("下载服务器未返回完整的媒体内容")
	}

	start, end, total, ok := parseContentRange(response.Header.Get("Content-Range"))
	if !ok || start != 0 {
		return errors.New("下载服务器返回了无效的分段响应")
	}
	if opts.MaxFileBytes > 0 && total > opts.MaxFileBytes {
		return fmt.Errorf("文件体积超过预算上限（%d > %d 字节）", total, opts.MaxFileBytes)
	}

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

	probeETag := strongETag(response.Header)
	// Write the already-received probe chunk [0, end] directly at offset 0.
	firstReader := wrapStreamReader(ctx, response.Body, limiter, 0)
	firstChunkBytes, err := writeResponseAt(file, firstReader, 0, func(n int64) {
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
		if err := checkNoOverwrite(fragment, opts.NoOverwrite); err != nil {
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

	// Safe fallback: if server did not supply a strong ETag or the file is too small,
	// continue sequentially on a single stream reusing the already-written probe chunk.
	if probeETag == "" || total < minConcurrentRangeFileBytes {
		return downloadRemainingSingleStream(ctx, client, usedURL, file, temporary, fragment, t, media, host, end+1, total, response.Header.Get("ETag"), &downloaded, &retries, idleGuard, limiter, opts)
	}

	// Build dynamic non-overlapping chunks for the remaining [end+1, total-1].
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
	budgetLimit := opts.MaxTotalRetries
	if budgetLimit <= 0 {
		budgetLimit = workerCount * 2
		if budgetLimit < 4 {
			budgetLimit = 4
		} else if budgetLimit > 8 {
			budgetLimit = 8
		}
	}
	budget := newRetryBudget(budgetLimit)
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
				chunkErr := downloadChunkWithRetry(ctx, client, urls, workerID, file, c.start, c.end, total, probeETag, &downloaded, &retries, idleGuard, gate, budget, limiter)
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
	if err := checkNoOverwrite(fragment, opts.NoOverwrite); err != nil {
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

func downloadRemainingSingleStream(
	ctx context.Context,
	client *bilibili.BiliClient,
	usedURL string,
	file *os.File,
	temporary, fragment string,
	t *Task,
	media, host string,
	nextStart, total int64,
	probeRawETag string,
	downloaded *atomic.Int64,
	retries *atomic.Int32,
	idleGuard *idleResetter,
	limiter *sharedRateLimiter,
	opts DownloadOptions,
) error {
	reqStart := nextStart
	probeRawETag = strings.TrimSpace(probeRawETag)
	t.setTrackMeta(media, host, 1, 1, 2, 0)
	for attempt := 0; reqStart < total; {
		resp, err := client.StreamRequest(ctx, usedURL, fmt.Sprintf("bytes=%d-%d", reqStart, total-1), "")
		if err != nil {
			var status *bilibili.HTTPStatusError
			if errors.As(err, &status) && status.Code != http.StatusTooManyRequests && status.Code < 500 {
				return err
			}
			if attempt >= 3 {
				return err
			}
			attempt++
			retries.Add(1)
			delay := time.Duration(1<<(attempt-1)) * 200 * time.Millisecond
			if errors.As(err, &status) && status.RetryAfter > delay {
				delay = status.RetryAfter
			}
			timer := time.NewTimer(delay)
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
			return errors.New("单流续传未返回 206 Partial Content")
		}
		crStart, crEnd, crTotal, ok := parseContentRange(resp.Header.Get("Content-Range"))
		if !ok || crStart != reqStart || crTotal != total || crEnd < reqStart || crEnd >= total {
			resp.Body.Close()
			return fmt.Errorf("单流续传 Content-Range 不匹配：返回 %s，预期起始 %d 总长 %d", resp.Header.Get("Content-Range"), reqStart, total)
		}
		respETag := strings.TrimSpace(resp.Header.Get("ETag"))
		if probeRawETag != "" && respETag != "" && respETag != probeRawETag {
			resp.Body.Close()
			return errors.New("上游媒体标识已变更，已中止单流续传")
		}
		expected := crEnd - reqStart + 1
		reader := wrapStreamReader(ctx, io.LimitReader(resp.Body, expected), limiter, 0)
		n, writeErr := writeResponseAt(file, reader, reqStart, func(delta int64) {
			downloaded.Add(delta)
			t.reportDownload(media, downloaded.Load(), total, 0, time.Now())
		}, idleGuard.Touch)
		resp.Body.Close()
		reqStart += n
		if writeErr != nil {
			if IsDiskFullError(writeErr) || attempt >= 3 {
				return writeErr
			}
			attempt++
			retries.Add(1)
			continue
		}
		if n != expected {
			if attempt >= 3 {
				return fmt.Errorf("单流续传写入不完整：收到 %d 字节，预期 %d 字节", downloaded.Load(), total)
			}
			attempt++
			retries.Add(1)
		}
	}
	if downloaded.Load() != total {
		return fmt.Errorf("下载内容不完整：收到 %d 字节，预期 %d 字节", downloaded.Load(), total)
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := checkNoOverwrite(fragment, opts.NoOverwrite); err != nil {
		return err
	}
	if err := os.Rename(temporary, fragment); err != nil {
		return err
	}
	t.setTrackMeta(media, host, 0, 2, 2, int(retries.Load()))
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
	start, end, expectedTotal int64,
	expectedETag string,
	downloaded *atomic.Int64,
	retries *atomic.Int32,
	idleGuard *idleResetter,
	gate *backoffGate,
	budget *retryBudget,
	limiter *sharedRateLimiter,
) error {
	expected := end - start + 1
	var writtenForChunk int64
	for attempt := 0; attempt < 4; attempt++ {
		if err := gate.Wait(ctx); err != nil {
			return err
		}
		targetURL := urls[(mirrorOffset+attempt)%len(urls)]
		reqStart := start + writtenForChunk
		resp, err := client.StreamRequest(ctx, targetURL, fmt.Sprintf("bytes=%d-%d", reqStart, end), expectedETag)
		if err != nil {
			var status *bilibili.HTTPStatusError
			if errors.As(err, &status) && status.Code != http.StatusTooManyRequests && status.Code < 500 {
				return err
			}
			if attempt == 3 || !budget.Consume() {
				return err
			}
			retries.Add(1)
			delay := time.Duration(1<<attempt) * 200 * time.Millisecond
			if errors.As(err, &status) && status.RetryAfter > delay {
				delay = status.RetryAfter
			}
			if errors.As(err, &status) && (status.Code == http.StatusTooManyRequests || status.Code == http.StatusServiceUnavailable) {
				gate.DelayFor(delay)
			} else {
				timer := time.NewTimer(delay)
				select {
				case <-ctx.Done():
					timer.Stop()
					return ctx.Err()
				case <-timer.C:
				}
			}
			continue
		}
		if resp.StatusCode == http.StatusOK {
			resp.Body.Close()
			return errors.New("分段下载中止：上游对象已变更或忽略 Range")
		}
		if resp.StatusCode != http.StatusPartialContent {
			resp.Body.Close()
			return errors.New("分段请求未返回 206 Partial Content")
		}
		crStart, crEnd, crTotal, ok := parseContentRange(resp.Header.Get("Content-Range"))
		if !ok || crStart != reqStart || crTotal != expectedTotal || crEnd < reqStart || crEnd > end {
			resp.Body.Close()
			return fmt.Errorf("分段 Content-Range 不匹配：返回 %s，预期 bytes %d-%d/%d", resp.Header.Get("Content-Range"), reqStart, end, expectedTotal)
		}
		rawETag := strings.TrimSpace(resp.Header.Get("ETag"))
		respETag := strongETag(resp.Header)
		if rawETag != "" && respETag == "" {
			resp.Body.Close()
			return errors.New("上游对象标识降级为弱 ETag，已中止并发分段下载")
		}
		if respETag != "" && respETag != expectedETag {
			resp.Body.Close()
			return errors.New("上游对象标识已变更，已中止并发分段下载")
		}
		remaining := crEnd - reqStart + 1
		reader := wrapStreamReader(ctx, io.LimitReader(resp.Body, remaining), limiter, 0)
		n, writeErr := writeResponseAt(file, reader, reqStart, func(delta int64) {
			downloaded.Add(delta)
		}, idleGuard.Touch)
		resp.Body.Close()
		writtenForChunk += n
		if writeErr == nil && writtenForChunk == expected {
			return nil
		}
		if writeErr == nil && n == remaining && writtenForChunk < expected {
			// Server served a valid sub-range ending before our requested end; fetch remaining tail.
			continue
		}
		if IsDiskFullError(writeErr) {
			return writeErr
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if attempt == 3 || !budget.Consume() {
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

func streamSingleResponse(ctx context.Context, client *bilibili.BiliClient, response *http.Response, usedURL string, t *Task, media string, idleGuard *idleResetter, limiter *sharedRateLimiter, opts DownloadOptions) error {
	fragment := filepath.Join(t.Folder, strconv.FormatInt(t.ID, 10)+"."+media)
	totalExpected := response.ContentLength
	if opts.MaxFileBytes > 0 && totalExpected > opts.MaxFileBytes {
		return fmt.Errorf("文件体积超过预算上限（%d > %d 字节）", totalExpected, opts.MaxFileBytes)
	}
	file, err := os.CreateTemp(t.Folder, strconv.FormatInt(t.ID, 10)+"."+media+".part-*")
	if err != nil {
		return err
	}
	temporary := file.Name()
	defer os.Remove(temporary)
	defer file.Close()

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

	bodyReader := wrapStreamReader(ctx, response.Body, limiter, opts.MaxFileBytes)
	written, err := copyStream(file, bodyReader, report)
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
		remLimit := int64(0)
		if opts.MaxFileBytes > 0 {
			remLimit = opts.MaxFileBytes - baseWritten
			if remLimit <= 0 {
				resumeResp.Body.Close()
				err = fmt.Errorf("文件体积超过预算上限（%d 字节）", opts.MaxFileBytes)
				break
			}
		}
		resumeReader := wrapStreamReader(ctx, resumeResp.Body, limiter, remLimit)
		more, cerr := copyStream(file, resumeReader, func(cur int64) {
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
	if err := checkNoOverwrite(fragment, opts.NoOverwrite); err != nil {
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
