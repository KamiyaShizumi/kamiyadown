package lan

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"kamiyadown/bilibili"
	"kamiyadown/danmaku"
	"kamiyadown/task"
)

const (
	// DirectBufferBytes is the bounded per-stream copy buffer size (pooled via sync.Pool).
	DirectBufferBytes = 256 * 1024

	directFlushInterval    = 100 * time.Millisecond
	directDeadlineInterval = time.Second
)

var (
	directWriteTimeout = 30 * time.Second
	directRetryBackoff = 150 * time.Millisecond
)

var directBufferPool = sync.Pool{
	New: func() any {
		buf := make([]byte, DirectBufferBytes)
		return &buf
	},
}

type DirectSource struct {
	PrimaryURL      string
	BackupURLs      []string
	VideoURL        string
	VideoBackupURLs []string
	AudioURL        string
	AudioBackupURLs []string
	DownloadType    string
	OutputExt       string
	IncludeDanmaku  bool
	Bvid            string
	Cid             int
	Duration        int
	VideoWidth      int
	VideoHeight     int
	Owner           string
	Filename        string
	ContentType     string
	BufferTier      DirectBufferTier
	RegisteredAt    time.Time

	// Observed metadata for single-stream Range / If-Range safety validation.
	ETag           string
	LastModified   string
	TotalBytes     int64
	KnownResumable *bool

	// Optional hook for deterministic offline danmaku tests (nil in production -> danmaku.FetchAll).
	DanmakuFetcher func(ctx context.Context, client *bilibili.BiliClient) ([]danmaku.Elem, danmaku.FetchStats, error)
}

func (s DirectSource) primaryAndBackups() []string {
	urls := make([]string, 0, 1+len(s.BackupURLs))
	if u := strings.TrimSpace(s.PrimaryURL); u != "" {
		urls = append(urls, u)
	}
	for _, u := range s.BackupURLs {
		if t := strings.TrimSpace(u); t != "" {
			urls = append(urls, t)
		}
	}
	if len(urls) == 0 {
		if s.DownloadType == "video" && strings.TrimSpace(s.VideoURL) != "" {
			urls = append(urls, strings.TrimSpace(s.VideoURL))
			urls = append(urls, s.VideoBackupURLs...)
		} else if strings.TrimSpace(s.AudioURL) != "" {
			urls = append(urls, strings.TrimSpace(s.AudioURL))
			urls = append(urls, s.AudioBackupURLs...)
		}
	}
	return urls
}

func parseSingleByteRange(header string) (hasRange bool, start, end int64, err error) {
	header = strings.TrimSpace(header)
	if header == "" {
		return false, 0, -1, nil
	}
	if !strings.HasPrefix(strings.ToLower(header), "bytes=") {
		return true, 0, -1, errors.New("invalid range unit")
	}
	spec := strings.TrimSpace(header[6:])
	if spec == "" || strings.Contains(spec, ",") {
		return true, 0, -1, errors.New("unsupported multi-range")
	}
	dash := strings.IndexByte(spec, '-')
	if dash < 0 {
		return true, 0, -1, errors.New("missing dash")
	}
	sPart := strings.TrimSpace(spec[:dash])
	ePart := strings.TrimSpace(spec[dash+1:])
	if sPart == "" {
		return true, 0, -1, errors.New("suffix range unsupported")
	}
	start, err = strconv.ParseInt(sPart, 10, 64)
	if err != nil || start < 0 {
		return true, 0, -1, errors.New("invalid start")
	}
	end = -1
	if ePart != "" {
		end, err = strconv.ParseInt(ePart, 10, 64)
		if err != nil || end < start {
			return true, 0, -1, errors.New("invalid end")
		}
	}
	return true, start, end, nil
}

func parseContentRange(header string) (start, end, total int64, ok bool) {
	header = strings.TrimSpace(header)
	if !strings.HasPrefix(strings.ToLower(header), "bytes ") {
		return 0, 0, -1, false
	}
	rest := strings.TrimSpace(header[6:])
	slash := strings.IndexByte(rest, '/')
	if slash < 0 {
		return 0, 0, -1, false
	}
	rangePart := strings.TrimSpace(rest[:slash])
	totalPart := strings.TrimSpace(rest[slash+1:])
	if totalPart == "*" {
		total = -1
	} else {
		parsedTotal, err := strconv.ParseInt(totalPart, 10, 64)
		if err != nil || parsedTotal < 0 {
			return 0, 0, -1, false
		}
		total = parsedTotal
	}
	dash := strings.IndexByte(rangePart, '-')
	if dash < 0 {
		return 0, 0, -1, false
	}
	s, serr := strconv.ParseInt(strings.TrimSpace(rangePart[:dash]), 10, 64)
	e, eerr := strconv.ParseInt(strings.TrimSpace(rangePart[dash+1:]), 10, 64)
	if serr != nil || eerr != nil || s < 0 || e < s {
		return 0, 0, -1, false
	}
	return s, e, total, true
}

func isTerminalAuthStatus(code int) bool {
	return code == http.StatusUnauthorized || code == http.StatusForbidden || code == http.StatusNotFound || code == http.StatusGone
}

func isRetryableUpstreamError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	var stErr *bilibili.HTTPStatusError
	if errors.As(err, &stErr) {
		return stErr.Code >= 500 || stErr.Code == http.StatusTooManyRequests
	}
	return true
}

func openUpstreamWithRetry(
	ctx context.Context,
	client *bilibili.BiliClient,
	urls []string,
	rangeHeader, ifRangeHeader string,
	callerMax int,
	onWait func(until time.Time, effectiveCap int, reason string),
) (*http.Response, string, func(), error) {
	if callerMax < 1 {
		callerMax = 1
	}
	var lastErr error
	non429Attempts := 0
	rate429Attempts := 0
	const max429Attempts = bilibili.MaxConsecutive429Waves + 2
	urlIdx := 0

	for non429Attempts < 2 && rate429Attempts < max429Attempts && urlIdx < len(urls) {
		targetURL := urls[urlIdx]
		originLim, reqEpoch, release, perr := task.AcquireOriginPermits(ctx, targetURL, callerMax, nil, onWait)
		if perr != nil {
			return nil, targetURL, nil, perr
		}
		resp, err := client.StreamRequest(ctx, targetURL, rangeHeader, ifRangeHeader)
		if err == nil {
			originLim.RecordSuccess(reqEpoch)
			return resp, targetURL, release, nil
		}
		var stErr *bilibili.HTTPStatusError
		if errors.As(err, &stErr) && stErr.Code == http.StatusTooManyRequests {
			rate429Attempts++
			// Commit full cooldown and step-down BEFORE releasing permits so woken waiters cannot fire early.
			_, effCap, until, _, rerr := originLim.Record429(reqEpoch, callerMax, stErr.RetryAfter, stErr.RetryAfterValid)
			release()
			if onWait != nil {
				_, reason, _ := originLim.Status(callerMax)
				onWait(until, effCap, reason)
			}
			if rerr != nil {
				return nil, targetURL, nil, rerr
			}
			lastErr = err
			// Stay on the exact same URL on HTTP 429; never switch mirrors/identities.
			continue
		}
		release()
		lastErr = err
		if errors.As(err, &stErr) {
			if stErr.Code == http.StatusRequestedRangeNotSatisfiable {
				return nil, targetURL, nil, err
			}
			if isTerminalAuthStatus(stErr.Code) {
				// Try backup URLs for 401/403/404/410, but don't sleep-retry if all are terminal.
				urlIdx++
				continue
			}
		}
		if !isRetryableUpstreamError(err) {
			break
		}
		if urlIdx+1 < len(urls) {
			urlIdx++
			continue
		}
		non429Attempts++
		if non429Attempts >= 2 {
			break
		}
		urlIdx = 0
		timer := time.NewTimer(directRetryBackoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, targetURL, nil, ctx.Err()
		case <-timer.C:
		}
	}
	return nil, "", nil, lastErr
}

func isStrongETag(etag string) bool {
	etag = strings.TrimSpace(etag)
	return etag != "" && !strings.HasPrefix(etag, "W/")
}

func isClaimOrTaskRevoked(db *sql.DB, code string, taskID int64) bool {
	if GlobalManager.WasTaskCanceled(taskID) {
		return true
	}
	var status string
	if err := db.QueryRow(`SELECT status FROM lan_claim WHERE code = ?`, code).Scan(&status); err == nil && status == "revoked" {
		return true
	}
	return false
}

// StreamDirect proxies bytes directly from the authorized upstream source to the claiming peer
// using a bounded buffer without creating any full file copy on the host disk.
// When the task requires merging video+audio and/or embedded ASS danmaku, it delegates to streamDirectMux.
func StreamDirect(
	w http.ResponseWriter,
	r *http.Request,
	client *bilibili.BiliClient,
	db *sql.DB,
	taskID int64,
	code string,
	src DirectSource,
	counter *atomic.Int64,
) {
	if DirectNeedsMux(src.DownloadType, src.OutputExt, src.IncludeDanmaku) {
		streamDirectMux(w, r, client, db, taskID, code, src, counter)
		return
	}

	if r.Method == http.MethodHead {
		http.Error(w, "直传模式不支持 HEAD 探测拉流，请使用 GET 下载", http.StatusMethodNotAllowed)
		return
	}

	hasRange, reqStart, reqEnd, rErr := parseSingleByteRange(r.Header.Get("Range"))
	if rErr != nil {
		http.Error(w, "无效的 Range 请求", http.StatusRequestedRangeNotSatisfiable)
		return
	}
	rangeHeader := ""
	ifRangeHeader := ""
	if hasRange {
		rangeHeader = strings.TrimSpace(r.Header.Get("Range"))
		if reqIfRange := strings.TrimSpace(r.Header.Get("If-Range")); reqIfRange != "" {
			ifRangeHeader = reqIfRange
		} else if reqStart > 0 {
			if isStrongETag(src.ETag) {
				ifRangeHeader = src.ETag
			} else if src.LastModified != "" {
				ifRangeHeader = src.LastModified
			}
		}
	}

	urls := src.primaryAndBackups()
	if len(urls) == 0 {
		UpdateClaimTransfer(db, code, "interrupted", 0, 0, false, "直传来源地址为空")
		_ = task.UpdateTaskStatusAndStage(db, taskID, "error", "interrupted", 0, "直传来源地址为空")
		http.Error(w, "直传来源地址不可用", http.StatusBadGateway)
		return
	}

	upCtx := r.Context()
	onWait := func(until time.Time, effCap int, reason string) {
		task.ReportTaskOriginThrottle(taskID, 1, effCap, reason, until)
		msg := "源站限流冷却等待"
		if !until.IsZero() {
			msg = fmt.Sprintf("源站限流，请于 %s 后重试", until.Local().Format("15:04:05"))
		}
		UpdateClaimTransfer(db, code, "streaming", 0, src.TotalBytes, src.KnownResumable != nil && *src.KnownResumable, msg)
	}
	resp, usedURL, initialPermitRelease, lastErr := openUpstreamWithRetry(upCtx, client, urls, rangeHeader, ifRangeHeader, 1, onWait)
	if lastErr != nil || resp == nil {
		var rlErr *bilibili.RateLimitError
		if errors.As(lastErr, &rlErr) {
			if !rlErr.Until.IsZero() {
				secs := int(math.Ceil(time.Until(rlErr.Until).Seconds()))
				if secs < 1 {
					secs = 1
				}
				w.Header().Set("Retry-After", strconv.Itoa(secs))
			}
			UpdateClaimTransfer(db, code, "interrupted", 0, src.TotalBytes, src.KnownResumable != nil && *src.KnownResumable, rlErr.Message)
			_ = task.UpdateTaskStatusAndStage(db, taskID, "error", "interrupted", 0, rlErr.Message)
			http.Error(w, rlErr.Message, http.StatusTooManyRequests)
			return
		}
		var stErr *bilibili.HTTPStatusError
		if errors.As(lastErr, &stErr) {
			if stErr.Code == http.StatusRequestedRangeNotSatisfiable {
				if stErr.ContentRange != "" {
					w.Header().Set("Content-Range", stErr.ContentRange)
				}
				http.Error(w, "请求字节范围超出文件大小", http.StatusRequestedRangeNotSatisfiable)
				return
			}
			if isTerminalAuthStatus(stErr.Code) {
				GlobalManager.RemoveDirectSource(taskID)
				msg := fmt.Sprintf("上游授权链接已失效（HTTP %d），无法续传，请重新解析并创建任务", stErr.Code)
				UpdateClaimTransfer(db, code, "interrupted", 0, src.TotalBytes, false, msg)
				_ = task.UpdateTaskStatusAndStage(db, taskID, "error", "interrupted", 0, msg)
				if stErr.Code == http.StatusNotFound || stErr.Code == http.StatusGone {
					http.Error(w, msg, http.StatusGone)
				} else {
					http.Error(w, msg, http.StatusBadGateway)
				}
				return
			}
		}
		msg := "无法连接上游媒体源"
		if lastErr != nil {
			msg = fmt.Sprintf("直传连接上游失败：%v", lastErr)
		}
		UpdateClaimTransfer(db, code, "interrupted", 0, src.TotalBytes, src.KnownResumable != nil && *src.KnownResumable, msg)
		_ = task.UpdateTaskStatusAndStage(db, taskID, "error", "interrupted", 0, msg)
		http.Error(w, msg, http.StatusBadGateway)
		return
	}
	var closeInitialOnce sync.Once
	releaseInitial := func() {
		closeInitialOnce.Do(func() {
			_ = resp.Body.Close()
			if initialPermitRelease != nil {
				initialPermitRelease()
			}
		})
	}
	defer releaseInitial()

	respETag := strings.TrimSpace(resp.Header.Get("ETag"))
	respLastMod := strings.TrimSpace(resp.Header.Get("Last-Modified"))
	acceptRanges := strings.ToLower(resp.Header.Get("Accept-Ranges"))
	upstreamResumable := strings.Contains(acceptRanges, "bytes") || resp.StatusCode == http.StatusPartialContent

	var expectedBytes int64 = -1
	if resp.ContentLength >= 0 {
		expectedBytes = resp.ContentLength
	}
	totalBytes := expectedBytes
	actualStart := int64(0)
	actualEnd := int64(-1)
	if expectedBytes > 0 {
		actualEnd = expectedBytes - 1
	}

	if hasRange && resp.StatusCode == http.StatusPartialContent {
		s, e, tot, ok := parseContentRange(resp.Header.Get("Content-Range"))
		rangeLen := e - s + 1
		if !ok || s != reqStart || (reqEnd >= 0 && e > reqEnd) || (tot > 0 && e >= tot) || (resp.ContentLength >= 0 && resp.ContentLength != rangeLen) {
			msg := "上游返回了不匹配的 Range 响应，无法安全断点续传，请从头重新下载"
			UpdateClaimTransfer(db, code, "interrupted", 0, src.TotalBytes, false, msg)
			_ = task.UpdateTaskStatusAndStage(db, taskID, "error", "interrupted", 0, msg)
			http.Error(w, msg, http.StatusPreconditionFailed)
			return
		}
		actualStart = s
		actualEnd = e
		expectedBytes = rangeLen
		if tot > 0 {
			totalBytes = tot
		}
		// Detect upstream content mutation before splicing resumed bytes.
		if reqStart > 0 {
			etagChanged := isStrongETag(src.ETag) && isStrongETag(respETag) && src.ETag != respETag
			totalChanged := src.TotalBytes > 0 && totalBytes > 0 && src.TotalBytes != totalBytes
			if etagChanged || totalChanged {
				msg := "上游媒体内容已变更，无法安全断点续传，请从头重新下载"
				GlobalManager.UpdateDirectSourceMeta(taskID, respETag, respLastMod, totalBytes, upstreamResumable)
				UpdateClaimTransfer(db, code, "interrupted", 0, totalBytes, false, msg)
				_ = task.UpdateTaskStatusAndStage(db, taskID, "error", "interrupted", 0, msg)
				http.Error(w, msg, http.StatusPreconditionFailed)
				return
			}
		}
	} else if hasRange && reqStart > 0 && resp.StatusCode == http.StatusOK {
		// Upstream ignored Range and returned the full representation from byte 0.
		upstreamResumable = false
		actualStart = 0
		if expectedBytes > 0 {
			actualEnd = expectedBytes - 1
		} else {
			actualEnd = -1
		}
	}

	GlobalManager.UpdateDirectSourceMeta(taskID, respETag, respLastMod, totalBytes, upstreamResumable)

	_ = task.UpdateTaskStatusAndStage(db, taskID, "running", "streaming", 0, "")
	UpdateClaimTransfer(db, code, "streaming", actualStart, totalBytes, upstreamResumable, "")
	if counter != nil {
		counter.Store(actualStart)
	}

	contentType := src.ContentType
	if contentType == "" {
		contentType = resp.Header.Get("Content-Type")
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename*=UTF-8''%s", url.PathEscape(src.Filename)))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	if respETag != "" {
		w.Header().Set("ETag", respETag)
	}
	if respLastMod != "" {
		w.Header().Set("Last-Modified", respLastMod)
	}
	if expectedBytes >= 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(expectedBytes, 10))
	}
	if upstreamResumable {
		w.Header().Set("Accept-Ranges", "bytes")
	} else {
		w.Header().Set("Accept-Ranges", "none")
	}
	tier := NormalizeDirectBufferTier(string(src.BufferTier))
	w.Header().Set("X-Kamiyadown-Direct-Buffer", string(tier))
	if resp.StatusCode == http.StatusPartialContent {
		if cr := resp.Header.Get("Content-Range"); cr != "" {
			w.Header().Set("Content-Range", cr)
		}
		w.WriteHeader(http.StatusPartialContent)
	} else {
		w.WriteHeader(http.StatusOK)
	}

	var initReader io.Reader = resp.Body
	if expectedBytes > 0 {
		initReader = io.LimitReader(resp.Body, expectedBytes)
	}
	bstats := StreamViaDirectBuffer(upCtx, w, initReader, resp.Body, tier, nil, func(n int64) {
		if counter != nil {
			counter.Store(actualStart + n)
		}
	})
	written, copyErr := bstats.Written, bstats.CopyErr
	downstreamWriteErr := copyErr != nil && bstats.ReadErr == nil
	releaseInitial()

	// Mid-stream truncation safety: ONLY resume in-place when client write succeeded, we have a
	// strong ETag validator, known total length, upstream Range support, and the resume response
	// strictly matches the exact byte offset, bounded end, total length, and strong ETag.
	// Never append byte-0 or unvalidated data to a partial stream, and never resume after client cancel/write error.
	for resumeAttempt := 0; resumeAttempt < 2 && !downstreamWriteErr && expectedBytes > 0 && written > 0 && written < expectedBytes && upCtx.Err() == nil && !isClaimOrTaskRevoked(db, code, taskID); resumeAttempt++ {
		if !upstreamResumable || !isStrongETag(respETag) || totalBytes <= 0 {
			break
		}
		resumeOffset := actualStart + written
		remaining := expectedBytes - written
		resumeRange := fmt.Sprintf("bytes=%d-", resumeOffset)
		if actualEnd >= resumeOffset {
			resumeRange = fmt.Sprintf("bytes=%d-%d", resumeOffset, actualEnd)
		}
		rResp, _, rRelease, rErr := openUpstreamWithRetry(upCtx, client, []string{usedURL}, resumeRange, respETag, 1, onWait)
		if rErr != nil || rResp == nil {
			copyErr = rErr
			break
		}
		closeResume := func() {
			_ = rResp.Body.Close()
			if rRelease != nil {
				rRelease()
			}
		}
		if rResp.StatusCode != http.StatusPartialContent {
			closeResume()
			copyErr = errors.New("上游未返回匹配的 206 续传响应，已中止以防重复写入")
			upstreamResumable = false
			break
		}
		rs, re, rtot, rok := parseContentRange(rResp.Header.Get("Content-Range"))
		resumeLen := re - rs + 1
		if !rok || rs != resumeOffset || rtot != totalBytes || re < rs || (actualEnd >= 0 && re > actualEnd) || resumeLen > remaining || (rResp.ContentLength >= 0 && rResp.ContentLength != resumeLen) {
			closeResume()
			copyErr = errors.New("上游续传范围与总长不匹配，已中止以防内容错位")
			upstreamResumable = false
			break
		}
		rETag := strings.TrimSpace(rResp.Header.Get("ETag"))
		if !isStrongETag(rETag) || rETag != respETag {
			closeResume()
			copyErr = errors.New("上游续传缺少匹配的强 ETag 验证符，已中止以防混拼")
			upstreamResumable = false
			break
		}
		baseWritten := written
		rReader := io.LimitReader(rResp.Body, resumeLen)
		rstats := StreamViaDirectBuffer(upCtx, w, rReader, rResp.Body, tier, nil, func(n int64) {
			if counter != nil {
				counter.Store(actualStart + baseWritten + n)
			}
		})
		closeResume()
		written += rstats.Written
		copyErr = rstats.CopyErr
		downstreamWriteErr = copyErr != nil && rstats.ReadErr == nil
		if copyErr != nil || downstreamWriteErr {
			break
		}
	}
	totalTransferred := actualStart + written

	if copyErr == nil && !downstreamWriteErr && (expectedBytes < 0 || written == expectedBytes) && upCtx.Err() == nil {
		if hasRange && totalBytes > 0 && totalTransferred < totalBytes {
			// Clean intermediate Range chunk: remain confirmed/resumable for subsequent chunks.
			UpdateClaimTransfer(db, code, "confirmed", totalTransferred, totalBytes, true, "")
			return
		}
		if hasRange && actualStart > 0 && (totalBytes <= 0 || totalTransferred != totalBytes) {
			UpdateClaimTransfer(db, code, "confirmed", totalTransferred, totalBytes, upstreamResumable, "")
			return
		}
		UpdateClaimTransfer(db, code, "completed", totalTransferred, totalBytes, upstreamResumable, "")
		_ = task.UpdateTaskStatusAndStage(db, taskID, "done", "completed", 0, "")
		return
	}

	if isClaimOrTaskRevoked(db, code, taskID) {
		msg := fmt.Sprintf("直传已取消/撤销（已传输 %d 字节，主机未保留副本，连接与缓冲已释放）", totalTransferred)
		UpdateClaimTransfer(db, code, "revoked", totalTransferred, totalBytes, false, msg)
		_ = task.UpdateTaskStatusAndStage(db, taskID, "canceled", "revoked", 0, msg)
		return
	}

	resumeHint := "来源不支持断点续传，继续下载需从头开始"
	if upstreamResumable {
		resumeHint = "来源支持 Range 断点续传，可在有效期内重试续传"
	}
	errReason := "连接已断开"
	if copyErr != nil {
		errReason = copyErr.Error()
	} else if expectedBytes >= 0 && written < expectedBytes {
		errReason = "传输未完成即中断"
	}
	msg := fmt.Sprintf("直传中断（已传输 %d 字节，主机未保留副本，已释放资源；%s）：%s", totalTransferred, resumeHint, errReason)
	UpdateClaimTransfer(db, code, "interrupted", totalTransferred, totalBytes, upstreamResumable, msg)
	_ = task.UpdateTaskStatusAndStage(db, taskID, "error", "interrupted", 0, msg)
}
