package task

import (
	"kamiyadown/bilibili"
	"kamiyadown/util"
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
var maxWaitableRetryAfter = 60 * time.Second

const prodMaxDownloadThreads = 16

// maxDownloadThreads is overridden only inside package tests to benchmark >16
// concurrency without exposing any production switch or config option.
var maxDownloadThreads = prodMaxDownloadThreads

// DownloadOptions controls bounded single-file HTTP download behavior.
type DownloadOptions struct {
	Threads           int             // 1 = single stream; >1 = bounded concurrent range (clamped to [1, 16])
	MaxBytesPerSecond int64           // 0 = unlimited; >0 = shared aggregate rate cap across all workers
	MaxTotalRetries   int             // 0 = default bounded budget max(4, min(8, workerCount*2))
	MaxFileBytes      int64           // 0 = unlimited; >0 = strict file size budget enforced before Truncate and on write
	NoOverwrite       bool            // true = refuse to overwrite an existing destination fragment
	TaskConnSem       *util.Semaphore // optional shared per-task connection cap across audio+video tracks
	TargetPath        string          // optional explicit output path for multi-track downloads
}

func checkLongRetryAfter(err error) error {
	var status *bilibili.HTTPStatusError
	if errors.As(err, &status) && (status.Code == http.StatusTooManyRequests || status.Code == http.StatusServiceUnavailable) {
		if status.RetryAfterOverflow {
			msg := fmt.Sprintf("源站临时限流（HTTP %d），Retry-After 超出可表示范围，已停止自动重试，请稍后再试", status.Code)
			if status.Code == http.StatusTooManyRequests {
				msg = "源站限流（HTTP 429），Retry-After 超出可表示范围，已停止自动重试，请稍后再试"
			}
			return &bilibili.RateLimitError{
				RetryAfter: bilibili.MaxRepresentableRetryAfter,
				Overflow:   true,
				Reason:     msg,
				Message:    msg,
			}
		}
		if status.RetryAfterValid && status.RetryAfter > maxWaitableRetryAfter {
			secs := int64(status.RetryAfter / time.Second)
			if status.RetryAfter%time.Second != 0 {
				secs++
			}
			limitSecs := int64(maxWaitableRetryAfter / time.Second)
			return fmt.Errorf("源站要求等待 %d 秒（超出自动等待上限 %d 秒），已暂停重试，请稍后再试", secs, limitSecs)
		}
	}
	return nil
}

func acquireConnSlots(ctx context.Context, taskSem *util.Semaphore) (func(), error) {
	if taskSem != nil {
		if err := taskSem.AcquireContext(ctx); err != nil {
			return func() {}, err
		}
	}
	if err := GlobalMediaConnSem.AcquireContext(ctx); err != nil {
		if taskSem != nil {
			taskSem.Release()
		}
		return func() {}, err
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			GlobalMediaConnSem.Release()
			if taskSem != nil {
				taskSem.Release()
			}
		})
	}, nil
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
	// Read at most 1 byte beyond the limit so we detect overflow without pulling excess data.
	rem := r.limit - r.readBytes
	if rem < 0 {
		rem = 0
	}
	maxRead := rem + 1
	if int64(len(p)) > maxRead {
		p = p[:maxRead]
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

// hasExtraByte probes at most 1 extra byte beyond a bounded LimitReader to detect
// servers that send more bytes than their declared Content-Range length.
// It strictly distinguishes normal io.EOF from non-EOF errors (e.g. context.Canceled,
// context.DeadlineExceeded, io.ErrUnexpectedEOF, or network reset) so an interrupted
// or unterminated response is never mistaken for a clean end-of-body.
func hasExtraByte(r io.Reader) (bool, error) {
	if r == nil {
		return false, nil
	}
	var b [1]byte
	for {
		n, err := r.Read(b[:])
		if n > 0 {
			return true, nil
		}
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
	}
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
		return ErrTargetExists
	} else if !os.IsNotExist(err) {
		return err
	}
	return nil
}

func promoteDownloadedFile(temporary, fragment string, noOverwrite bool) error {
	if noOverwrite {
		return atomicMoveNoOverwrite(temporary, fragment)
	}
	return os.Rename(temporary, fragment)
}

// idleResetter throttles time.Timer.Reset calls across concurrent workers and respects
// legitimate rate-limit cooldown waits (clamped to maxWaitableRetryAfter).
type idleResetter struct {
	mu          sync.Mutex
	timer       *time.Timer
	timeout     time.Duration
	minInterval int64
	lastNanos   atomic.Int64
	holdUntil   time.Time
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

func (r *idleResetter) ExtendForCooldown(waitDur time.Duration) {
	if r == nil || r.timer == nil || waitDur <= 0 {
		return
	}
	if waitDur > maxWaitableRetryAfter {
		waitDur = maxWaitableRetryAfter
	}
	now := time.Now()
	target := now.Add(waitDur + r.timeout)
	r.mu.Lock()
	if target.After(r.holdUntil) {
		r.holdUntil = target
		r.timer.Reset(time.Until(target))
	}
	r.mu.Unlock()
}

func (r *idleResetter) Touch() {
	if r == nil || r.timer == nil {
		return
	}
	now := time.Now()
	nowNano := now.UnixNano()
	prev := r.lastNanos.Load()
	if nowNano-prev >= r.minInterval && r.lastNanos.CompareAndSwap(prev, nowNano) {
		target := now.Add(r.timeout)
		r.mu.Lock()
		if r.holdUntil.After(target) {
			target = r.holdUntil
		}
		if d := time.Until(target); d > 0 {
			r.timer.Reset(d)
		} else {
			r.timer.Reset(r.timeout)
		}
		r.mu.Unlock()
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

func fetchWithMirrorRetry(ctx context.Context, urls []string, attemptOffset int, threads int, t *Task, media string, taskSem *util.Semaphore, gate *backoffGate, idleGuard *idleResetter, fn func(rawURL string) (*http.Response, error)) (*http.Response, string, *originLimiter, uint64, func(), error) {
	var lastErr error
	targetURL := urls[attemptOffset%len(urls)]
	non429Attempts := 0
	rate429Attempts := 0
	const max429Attempts = maxConsecutive429Waves + 2
	for non429Attempts < 3 && rate429Attempts < max429Attempts {
		if err := gate.Wait(ctx); err != nil {
			return nil, "", nil, 0, nil, err
		}
		originLim, reqEpoch, release, perr := AcquireOriginPermits(ctx, targetURL, threads, taskSem, func(until time.Time, effCap int, reason string) {
			if idleGuard != nil {
				idleGuard.ExtendForCooldown(time.Until(until))
			}
			if t != nil {
				t.setTrackThrottle(media, threads, effCap, reason, until)
			}
		})
		if perr != nil {
			return nil, "", nil, 0, nil, perr
		}
		if t != nil {
			effCap, reason, until := originLim.Status(threads)
			t.setTrackThrottle(media, threads, effCap, reason, until)
		}
		response, err := fn(targetURL)
		if err == nil {
			originLim.RecordSuccess(reqEpoch)
			return response, targetURL, originLim, reqEpoch, release, nil
		}
		lastErr = err
		var status *bilibili.HTTPStatusError
		if errors.As(err, &status) && status.Code == http.StatusTooManyRequests {
			rate429Attempts++
			// Commit cooldown and step-down BEFORE releasing permits so woken waiters cannot fire early.
			_, effCap, until, _, rerr := originLim.Record429WithOverflow(reqEpoch, threads, status.RetryAfter, status.RetryAfterValid, status.RetryAfterOverflow)
			release()
			if rerr == nil && !until.IsZero() && idleGuard != nil {
				idleGuard.ExtendForCooldown(until.Sub(bilibili.ThrottleNow()))
			}
			if t != nil {
				_, reason, _ := originLim.Status(threads)
				if reason == "" {
					reason = fmt.Sprintf("源站限流（HTTP 429），已降并发至 %d 路", effCap)
				}
				t.setTrackThrottle(media, threads, effCap, reason, until)
			}
			if rerr != nil {
				return nil, targetURL, nil, 0, nil, rerr
			}
			// Keep the same targetURL on 429; never rotate mirrors to bypass rate limiting.
			continue
		}
		if errors.As(err, &status) && status.Code == http.StatusServiceUnavailable && (status.RetryAfter > 0 || status.RetryAfterOverflow) {
			_, until, cerr := originLim.RecordCooldownWithOverflow(status.RetryAfter, status.RetryAfterValid, status.RetryAfterOverflow, status.Code)
			release()
			if cerr == nil && !until.IsZero() && idleGuard != nil {
				idleGuard.ExtendForCooldown(until.Sub(bilibili.ThrottleNow()))
			}
			if cerr != nil {
				return nil, targetURL, nil, 0, nil, cerr
			}
			non429Attempts++
			if non429Attempts >= 3 {
				return nil, targetURL, nil, 0, nil, err
			}
			continue
		}
		release()
		if longErr := checkLongRetryAfter(err); longErr != nil {
			return nil, targetURL, nil, 0, nil, longErr
		}
		if errors.As(err, &status) && status.Code != http.StatusTooManyRequests && status.Code < 500 {
			return nil, targetURL, nil, 0, nil, err
		}
		non429Attempts++
		if non429Attempts >= 3 {
			return nil, targetURL, nil, 0, nil, err
		}
		targetURL = urls[(non429Attempts+attemptOffset)%len(urls)]
		delay := time.Duration(1<<(non429Attempts-1)) * 200 * time.Millisecond
		if errors.As(err, &status) && status.RetryAfterValid && !status.RetryAfterOverflow && status.RetryAfter <= maxWaitableRetryAfter && status.RetryAfter > delay {
			delay = status.RetryAfter
		}
		if idleGuard != nil {
			idleGuard.ExtendForCooldown(delay)
		}
		if gate != nil {
			gate.DelayFor(delay)
			continue
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, targetURL, nil, 0, nil, ctx.Err()
		case <-timer.C:
		}
	}
	return nil, "", nil, 0, nil, lastErr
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
	} else {
		limit := maxDownloadThreads
		if limit < 1 {
			limit = prodMaxDownloadThreads
		}
		if threads > limit {
			threads = limit
		}
	}
	t.setTrackThrottle(media, threads, threads, "", time.Time{})
	fragment := filepath.Join(t.Folder, strconv.FormatInt(t.ID, 10)+"."+media)
	if opts.TargetPath != "" {
		fragment = opts.TargetPath
	}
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
	response, usedURL, _, _, probeRelease, err := fetchWithMirrorRetry(ctx, urls, 0, threads, t, media, opts.TaskConnSem, gate, idleGuard, func(u string) (*http.Response, error) {
		if useRange {
			return client.StreamRangeGET(ctx, u, 0, probeChunkBytes-1)
		}
		return client.StreamGET(ctx, u)
	})
	if err != nil {
		return err
	}
	var closeOnce sync.Once
	releaseInitial := func() {
		closeOnce.Do(func() {
			_ = response.Body.Close()
			probeRelease()
		})
	}
	defer releaseInitial()

	// Single-stream fallback when server returns 200 OK or single-thread mode is requested.
	if response.StatusCode == http.StatusOK {
		if response.ContentLength == 0 {
			return errors.New("下载服务器未返回完整的媒体内容")
		}
		return streamSingleResponse(ctx, client, response, usedURL, t, media, threads, idleGuard, limiter, opts, releaseInitial)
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

	probeETag := strongETag(response.Header)
	// Never splice an unvalidated 206 probe prefix with a second unconditional Range response:
	// if the entire small file fits in this single 206 response, consume it directly;
	// otherwise, when lacking a strong ETag or below the concurrent threshold, discard only
	// this bounded probe and perform one atomic full GET.
	if end+1 < total && (probeETag == "" || total < minConcurrentRangeFileBytes) {
		releaseInitial()
		fullResp, fullURL, _, _, fullRelease, ferr := fetchWithMirrorRetry(ctx, urls, 0, threads, t, media, opts.TaskConnSem, gate, idleGuard, func(u string) (*http.Response, error) {
			return client.StreamGET(ctx, u)
		})
		if ferr != nil {
			return ferr
		}
		var fullOnce sync.Once
		releaseFull := func() {
			fullOnce.Do(func() {
				_ = fullResp.Body.Close()
				fullRelease()
			})
		}
		defer releaseFull()
		if fullResp.StatusCode != http.StatusOK || fullResp.ContentLength == 0 {
			return errors.New("下载服务器未返回完整的媒体内容")
		}
		return streamSingleResponse(ctx, client, fullResp, fullURL, t, media, threads, idleGuard, limiter, opts, releaseFull)
	}

	file, err := os.CreateTemp(filepath.Dir(fragment), strconv.FormatInt(t.ID, 10)+"."+media+".part-*")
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
	// Strictly cap reads to expectedFirst so malformed oversized 206 bodies never write past the declared range.
	expectedFirst := end - start + 1
	firstReader := wrapStreamReader(ctx, io.LimitReader(response.Body, expectedFirst), limiter, 0)
	firstChunkBytes, err := writeResponseAt(file, firstReader, 0, func(n int64) {
		downloaded.Add(n)
	}, idleGuard.Touch)
	extraProbeByte := false
	var extraProbeErr error
	if err == nil && firstChunkBytes == expectedFirst {
		extraProbeByte, extraProbeErr = hasExtraByte(response.Body)
	}
	releaseInitial()
	if err != nil {
		return err
	}
	if extraProbeErr != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return fmt.Errorf("下载首段响应未正常结束: %w", extraProbeErr)
	}
	if extraProbeByte {
		return fmt.Errorf("下载首段超出声明范围（预期 %d 字节），已中止并发分段下载", expectedFirst)
	}
	if firstChunkBytes != expectedFirst {
		return fmt.Errorf("下载首段不完整：收到 %d 字节，预期 %d 字节", firstChunkBytes, expectedFirst)
	}

	// If the entire file fit into the probe response, finish immediately.
	if end+1 >= total {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := t.context().Err(); err != nil {
			return err
		}
		if err = file.Close(); err != nil {
			return err
		}
		if err := checkNoOverwrite(fragment, opts.NoOverwrite); err != nil {
			return err
		}
		if err := t.context().Err(); err != nil {
			return err
		}
		if err = promoteDownloadedFile(temporary, fragment, opts.NoOverwrite); err != nil {
			return err
		}
		t.setTrackMeta(media, host, 0, 1, 1, 0)
		t.reportDownload(media, total, total, 0, time.Now())
		t.completeDownload(media)
		return nil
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
	var activeInFlight atomic.Int32
	t.setTrackMeta(media, host, 0, 1, totalChunks, 0)

	// Start periodic speed & telemetry sampler.
	samplerDone := make(chan struct{})
	go func() {
		defer close(samplerDone)
		ticker := time.NewTicker(progressInterval)
		defer ticker.Stop()
		lastTime := time.Now()
		lastBytes := downloaded.Load()
		speed := 0.0
		originLim := originThrottles.Get(usedURL)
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
					effCap, reason, until := originLim.Status(threads)
					t.setTrackThrottle(media, threads, effCap, reason, until)
					t.setTrackMeta(media, host, int(activeInFlight.Load()), int(chunksDone.Load()), totalChunks, int(retries.Load()))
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
				chunkErr := downloadChunkWithRetry(ctx, client, []string{usedURL}, 0, threads, t, media, file, c.start, c.end, total, probeETag, &downloaded, &retries, &activeInFlight, idleGuard, gate, budget, limiter, opts.TaskConnSem)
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
	preCancelCtxErr := ctx.Err()
	cancel()
	<-samplerDone

	if firstErr != nil {
		return firstErr
	}
	if preCancelCtxErr != nil {
		return preCancelCtxErr
	}
	if err := t.context().Err(); err != nil {
		return err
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
	if err := t.context().Err(); err != nil {
		return err
	}
	if err = promoteDownloadedFile(temporary, fragment, opts.NoOverwrite); err != nil {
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
	threads int,
	t *Task,
	media string,
	file *os.File,
	start, end, expectedTotal int64,
	expectedETag string,
	downloaded *atomic.Int64,
	retries *atomic.Int32,
	activeInFlight *atomic.Int32,
	idleGuard *idleResetter,
	gate *backoffGate,
	budget *retryBudget,
	limiter *sharedRateLimiter,
	taskSem *util.Semaphore,
) error {
	expected := end - start + 1
	var writtenForChunk int64
	targetURL := urls[mirrorOffset%len(urls)]
	non429Attempts := 0
	rate429Attempts := 0
	subRangeHops := 0
	const max429Attempts = maxConsecutive429Waves + 2
	const maxSubRangeHops = 32
	for non429Attempts < 4 && rate429Attempts < max429Attempts {
		if err := gate.Wait(ctx); err != nil {
			return err
		}
		originLim, reqEpoch, release, perr := AcquireOriginPermits(ctx, targetURL, threads, taskSem, func(until time.Time, effCap int, reason string) {
			if t != nil {
				t.setTrackThrottle(media, threads, effCap, reason, until)
			}
		})
		if perr != nil {
			return perr
		}
		reqStart := start + writtenForChunk
		curActive := activeInFlight.Add(1)
		if t != nil {
			t.setTrackMeta(media, urlHost(targetURL), int(curActive), -1, -1, int(retries.Load()))
		}
		resp, err := client.StreamRequest(ctx, targetURL, fmt.Sprintf("bytes=%d-%d", reqStart, end), expectedETag)
		if err != nil {
			activeAfter := activeInFlight.Add(-1)
			var status *bilibili.HTTPStatusError
			if errors.As(err, &status) && status.Code == http.StatusTooManyRequests {
				rate429Attempts++
				// Commit cooldown and step-down BEFORE releasing permits so woken waiters cannot fire early.
				_, effCap, until, _, rerr := originLim.Record429WithOverflow(reqEpoch, threads, status.RetryAfter, status.RetryAfterValid, status.RetryAfterOverflow)
				release()
				if rerr == nil && !until.IsZero() && idleGuard != nil {
					idleGuard.ExtendForCooldown(until.Sub(bilibili.ThrottleNow()))
				}
				retries.Add(1)
				if t != nil {
					_, reason, _ := originLim.Status(threads)
					if reason == "" {
						reason = fmt.Sprintf("源站限流（HTTP 429），已降并发至 %d 路", effCap)
					}
					t.setTrackThrottle(media, threads, effCap, reason, until)
					t.setTrackMeta(media, urlHost(targetURL), int(activeAfter), -1, -1, int(retries.Load()))
				}
				if rerr != nil {
					return rerr
				}
				// Stay on the same targetURL on 429; never switch mirrors to bypass rate limiting.
				continue
			}
			if errors.As(err, &status) && status.Code == http.StatusServiceUnavailable && (status.RetryAfter > 0 || status.RetryAfterOverflow) {
				_, until, cerr := originLim.RecordCooldownWithOverflow(status.RetryAfter, status.RetryAfterValid, status.RetryAfterOverflow, status.Code)
				release()
				if cerr == nil && !until.IsZero() && idleGuard != nil {
					idleGuard.ExtendForCooldown(until.Sub(bilibili.ThrottleNow()))
				}
				if t != nil {
					t.setTrackMeta(media, urlHost(targetURL), int(activeAfter), -1, -1, int(retries.Load()))
				}
				if cerr != nil {
					return cerr
				}
				non429Attempts++
				if non429Attempts >= 4 || !budget.Consume() {
					return err
				}
				retries.Add(1)
				continue
			}
			release()
			if t != nil {
				t.setTrackMeta(media, urlHost(targetURL), int(activeAfter), -1, -1, int(retries.Load()))
			}
			if longErr := checkLongRetryAfter(err); longErr != nil {
				return longErr
			}
			if errors.As(err, &status) && status.Code != http.StatusTooManyRequests && status.Code < 500 {
				return err
			}
			non429Attempts++
			if non429Attempts >= 4 || !budget.Consume() {
				return err
			}
			retries.Add(1)
			targetURL = urls[(mirrorOffset+non429Attempts)%len(urls)]
			delay := time.Duration(1<<(non429Attempts-1)) * 200 * time.Millisecond
			if errors.As(err, &status) && status.RetryAfterValid && !status.RetryAfterOverflow && status.RetryAfter <= maxWaitableRetryAfter && status.RetryAfter > delay {
				delay = status.RetryAfter
			}
			if idleGuard != nil {
				idleGuard.ExtendForCooldown(delay)
			}
			if errors.As(err, &status) && status.Code == http.StatusServiceUnavailable {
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
			activeInFlight.Add(-1)
			release()
			return errors.New("分段下载中止：上游对象已变更或忽略 Range")
		}
		if resp.StatusCode != http.StatusPartialContent {
			resp.Body.Close()
			activeInFlight.Add(-1)
			release()
			return errors.New("分段请求未返回 206 Partial Content")
		}
		crStart, crEnd, crTotal, ok := parseContentRange(resp.Header.Get("Content-Range"))
		if !ok || crStart != reqStart || crTotal != expectedTotal || crEnd < reqStart || crEnd > end {
			resp.Body.Close()
			activeInFlight.Add(-1)
			release()
			return fmt.Errorf("分段 Content-Range 不匹配：返回 %s，预期 bytes %d-%d/%d", resp.Header.Get("Content-Range"), reqStart, end, expectedTotal)
		}
		rawETag := strings.TrimSpace(resp.Header.Get("ETag"))
		respETag := strongETag(resp.Header)
		if rawETag != "" && respETag == "" {
			resp.Body.Close()
			activeInFlight.Add(-1)
			release()
			return errors.New("上游对象标识降级为弱 ETag，已中止并发分段下载")
		}
		if respETag != "" && respETag != expectedETag {
			resp.Body.Close()
			activeInFlight.Add(-1)
			release()
			return errors.New("上游对象标识已变更，已中止并发分段下载")
		}
		originLim.RecordSuccess(reqEpoch)
		remaining := crEnd - reqStart + 1
		reader := wrapStreamReader(ctx, io.LimitReader(resp.Body, remaining), limiter, 0)
		n, writeErr := writeResponseAt(file, reader, reqStart, func(delta int64) {
			downloaded.Add(delta)
		}, idleGuard.Touch)
		extraChunkByte := false
		var extraChunkErr error
		if writeErr == nil && n == remaining {
			extraChunkByte, extraChunkErr = hasExtraByte(resp.Body)
		}
		resp.Body.Close()
		activeAfter := activeInFlight.Add(-1)
		release()
		if t != nil {
			t.setTrackMeta(media, urlHost(targetURL), int(activeAfter), -1, -1, int(retries.Load()))
		}
		if extraChunkByte {
			return fmt.Errorf("分段响应超出声明范围（预期 %d 字节），已中止并发分段下载", remaining)
		}
		if extraChunkErr != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			return fmt.Errorf("分段响应未正常结束: %w", extraChunkErr)
		}
		writtenForChunk += n
		if writeErr == nil && writtenForChunk == expected {
			return nil
		}
		if writeErr == nil && n == remaining && writtenForChunk < expected {
			// Server served a valid sub-range ending before our requested end; fetch remaining tail.
			subRangeHops++
			if subRangeHops > maxSubRangeHops {
				return fmt.Errorf("分段连续返回过多子范围（超过 %d 次），已中止防止死循环", maxSubRangeHops)
			}
			continue
		}
		if IsDiskFullError(writeErr) {
			return writeErr
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		non429Attempts++
		if non429Attempts >= 4 || !budget.Consume() {
			if writeErr != nil {
				return writeErr
			}
			return fmt.Errorf("分段写入不完整：收到 %d 字节，预期 %d 字节", writtenForChunk, expected)
		}
		retries.Add(1)
		targetURL = urls[(mirrorOffset+non429Attempts)%len(urls)]
		delay := time.Duration(1<<(non429Attempts-1)) * 100 * time.Millisecond
		if idleGuard != nil {
			idleGuard.ExtendForCooldown(delay)
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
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

func streamSingleResponse(ctx context.Context, client *bilibili.BiliClient, response *http.Response, usedURL string, t *Task, media string, threads int, idleGuard *idleResetter, limiter *sharedRateLimiter, opts DownloadOptions, releaseInitial func()) error {
	if releaseInitial != nil {
		defer releaseInitial()
	}
	fragment := filepath.Join(t.Folder, strconv.FormatInt(t.ID, 10)+"."+media)
	if opts.TargetPath != "" {
		fragment = opts.TargetPath
	}
	totalExpected := response.ContentLength
	if opts.MaxFileBytes > 0 && totalExpected > opts.MaxFileBytes {
		return fmt.Errorf("文件体积超过预算上限（%d > %d 字节）", totalExpected, opts.MaxFileBytes)
	}
	file, err := os.CreateTemp(filepath.Dir(fragment), strconv.FormatInt(t.ID, 10)+"."+media+".part-*")
	if err != nil {
		return err
	}
	temporary := file.Name()
	defer os.Remove(temporary)
	defer file.Close()

	acceptRanges := strings.Contains(strings.ToLower(response.Header.Get("Accept-Ranges")), "bytes")
	strongValidator := strongETag(response.Header)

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
	// Always close the initial response and release ALL initial permits (origin + task + global)
	// before attempting a Range resume acquire (avoids self-deadlock at threads=1 or TaskConnSem=1).
	if releaseInitial != nil {
		releaseInitial()
	}
	// Transparently resume dropped single-stream downloads ONLY with a strong ETag validator (If-Range).
	// Safely continue valid short 206 Content-Range sub-ranges up to maxSubRangeHops without burning retry budget.
	non429Retries := 0
	rate429Retries := 0
	subRangeHops := 0
	continueSubRange := false
	const max429Retries = maxConsecutive429Waves + 2
	const maxSubRangeHops = 32
	for (err != nil || continueSubRange) && !IsDiskFullError(err) && ctx.Err() == nil && acceptRanges && strongValidator != "" && totalExpected > 0 && written >= 0 && written < totalExpected && non429Retries < 3 && rate429Retries < max429Retries {
		continueSubRange = false
		t.setTrackMeta(media, host, 0, 0, 1, retries)
		originLim, reqEpoch, release, perr := AcquireOriginPermits(ctx, usedURL, threads, opts.TaskConnSem, func(until time.Time, effCap int, reason string) {
			if idleGuard != nil {
				idleGuard.ExtendForCooldown(time.Until(until))
			}
			t.setTrackThrottle(media, threads, effCap, reason, until)
		})
		if perr != nil {
			err = perr
			break
		}
		t.setTrackMeta(media, host, 1, 0, 1, retries)
		rangeHdr := fmt.Sprintf("bytes=%d-", written)
		ifRange := strongValidator
		if written == 0 {
			rangeHdr = ""
			ifRange = ""
		}
		resumeResp, rerr := client.StreamRequest(ctx, usedURL, rangeHdr, ifRange)
		if rerr != nil {
			var status *bilibili.HTTPStatusError
			if errors.As(rerr, &status) && status.Code == http.StatusTooManyRequests {
				rate429Retries++
				retries++
				// Commit cooldown and step-down BEFORE releasing permits so woken waiters cannot fire early.
				_, effCap, until, _, terr := originLim.Record429WithOverflow(reqEpoch, threads, status.RetryAfter, status.RetryAfterValid, status.RetryAfterOverflow)
				release()
				if terr == nil && !until.IsZero() && idleGuard != nil {
					idleGuard.ExtendForCooldown(until.Sub(bilibili.ThrottleNow()))
				}
				t.setTrackMeta(media, host, 0, 0, 1, retries)
				_, reason, _ := originLim.Status(threads)
				t.setTrackThrottle(media, threads, effCap, reason, until)
				if terr != nil {
					err = terr
					break
				}
				continue
			}
			if errors.As(rerr, &status) && status.Code == http.StatusServiceUnavailable && (status.RetryAfter > 0 || status.RetryAfterOverflow) {
				_, until, cerr := originLim.RecordCooldownWithOverflow(status.RetryAfter, status.RetryAfterValid, status.RetryAfterOverflow, status.Code)
				release()
				if cerr == nil && !until.IsZero() && idleGuard != nil {
					idleGuard.ExtendForCooldown(until.Sub(bilibili.ThrottleNow()))
				}
				t.setTrackMeta(media, host, 0, 0, 1, retries)
				if cerr != nil {
					err = cerr
					break
				}
				non429Retries++
				retries++
				err = rerr
				if non429Retries >= 3 {
					break
				}
				continue
			}
			release()
			t.setTrackMeta(media, host, 0, 0, 1, retries)
			if longErr := checkLongRetryAfter(rerr); longErr != nil {
				err = longErr
				break
			}
			if errors.As(rerr, &status) && status.Code != http.StatusTooManyRequests && status.Code < 500 {
				err = rerr
				break
			}
			non429Retries++
			retries++
			err = rerr
			if non429Retries >= 3 {
				break
			}
			delay := time.Duration(1<<(non429Retries-1)) * 200 * time.Millisecond
			if errors.As(rerr, &status) && status.RetryAfterValid && !status.RetryAfterOverflow && status.RetryAfter <= maxWaitableRetryAfter && status.RetryAfter > delay {
				delay = status.RetryAfter
			}
			if idleGuard != nil {
				idleGuard.ExtendForCooldown(delay)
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
		var expectedSub int64
		if written == 0 {
			if resumeResp.StatusCode != http.StatusOK {
				resumeResp.Body.Close()
				release()
				err = errors.New("单流重连未返回 200 OK")
				break
			}
		} else {
			if resumeResp.StatusCode != http.StatusPartialContent {
				resumeResp.Body.Close()
				release()
				err = errors.New("单流续传未返回 206 Partial Content")
				break
			}
			crStart, crEnd, crTotal, ok := parseContentRange(resumeResp.Header.Get("Content-Range"))
			if !ok || crStart != written || crEnd < crStart || crTotal != totalExpected {
				resumeResp.Body.Close()
				release()
				err = errors.New("单流续传 Content-Range 不匹配")
				break
			}
			expectedSub = crEnd - crStart + 1
		}
		resumeETag := strongETag(resumeResp.Header)
		if resumeResp.Header.Get("ETag") != "" && resumeETag != strongValidator {
			resumeResp.Body.Close()
			release()
			err = errors.New("上游媒体已变更或校验器降级，无法安全单流续传")
			break
		}
		originLim.RecordSuccess(reqEpoch)
		baseWritten := written
		remLimit := int64(0)
		if opts.MaxFileBytes > 0 {
			remLimit = opts.MaxFileBytes - baseWritten
			if remLimit <= 0 {
				resumeResp.Body.Close()
				release()
				err = fmt.Errorf("文件体积超过预算上限（%d 字节）", opts.MaxFileBytes)
				break
			}
		}
		srcBody := io.Reader(resumeResp.Body)
		if expectedSub > 0 {
			srcBody = io.LimitReader(resumeResp.Body, expectedSub)
		}
		resumeReader := wrapStreamReader(ctx, srcBody, limiter, remLimit)
		more, cerr := copyStream(file, resumeReader, func(cur int64) {
			report(baseWritten + cur)
		})
		extraSubByte := false
		var extraSubErr error
		if expectedSub > 0 && cerr == nil && more == expectedSub {
			extraSubByte, extraSubErr = hasExtraByte(resumeResp.Body)
		}
		resumeResp.Body.Close()
		release()
		if extraSubByte {
			err = fmt.Errorf("单流续传响应超出声明范围（预期 %d 字节）", expectedSub)
			break
		}
		if extraSubErr != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				err = ctxErr
			} else {
				err = fmt.Errorf("单流续传响应未正常结束: %w", extraSubErr)
			}
			break
		}
		written += more
		err = cerr
		if cerr == nil && expectedSub > 0 && more == expectedSub && written < totalExpected {
			subRangeHops++
			if subRangeHops > maxSubRangeHops {
				err = fmt.Errorf("单流续传连续返回过多子范围（超过 %d 次），已中止防止死循环", maxSubRangeHops)
				break
			}
			continueSubRange = true
			continue
		}
		if err != nil {
			non429Retries++
			retries++
			if non429Retries < 3 && ctx.Err() == nil && !IsDiskFullError(err) {
				delay := time.Duration(1<<(non429Retries-1)) * 200 * time.Millisecond
				if idleGuard != nil {
					idleGuard.ExtendForCooldown(delay)
				}
				timer := time.NewTimer(delay)
				select {
				case <-ctx.Done():
					timer.Stop()
					return ctx.Err()
				case <-timer.C:
				}
			}
		}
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
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := t.context().Err(); err != nil {
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	if err := checkNoOverwrite(fragment, opts.NoOverwrite); err != nil {
		return err
	}
	if err := t.context().Err(); err != nil {
		return err
	}
	if err = promoteDownloadedFile(temporary, fragment, opts.NoOverwrite); err != nil {
		return err
	}
	t.setTrackMeta(media, host, 0, 1, 1, retries)
	t.reportDownload(media, written, totalExpected, 0, time.Now())
	t.completeDownload(media)
	return nil
}
