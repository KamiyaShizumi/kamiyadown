package lan

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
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
	"kamiyadown/util"
)

type tailStderr struct {
	mu   sync.Mutex
	data []byte
}

func (b *tailStderr) Write(p []byte) (int, error) {
	const limit = 16 * 1024
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(p) >= limit {
		b.data = append(b.data[:0], p[len(p)-limit:]...)
		return len(p), nil
	}
	if len(b.data)+len(p) > limit {
		b.data = b.data[len(b.data)+len(p)-limit:]
	}
	b.data = append(b.data, p...)
	return len(p), nil
}

func (b *tailStderr) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(string(b.data))
}

func sameOriginURLs(a, b []string) bool {
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	ua, ea := url.Parse(strings.TrimSpace(a[0]))
	ub, eb := url.Parse(strings.TrimSpace(b[0]))
	if ea != nil || eb != nil || ua.Scheme == "" || ua.Host == "" || ub.Scheme == "" || ub.Host == "" {
		return false
	}
	return strings.EqualFold(ua.Scheme, ub.Scheme) && strings.EqualFold(ua.Host, ub.Host)
}

func streamDirectMux(
	w http.ResponseWriter,
	r *http.Request,
	client *bilibili.BiliClient,
	db *sql.DB,
	taskID int64,
	code string,
	src DirectSource,
	counter *atomic.Int64,
) {
	if r.Method == http.MethodHead {
		http.Error(w, "流式封装直传不支持 HEAD 请求", http.StatusMethodNotAllowed)
		return
	}

	dt := strings.ToLower(strings.TrimSpace(src.DownloadType))
	if dt == "" {
		dt = "merge"
	}
	ext := strings.ToLower(strings.TrimSpace(src.OutputExt))
	if ext == "" {
		if src.IncludeDanmaku {
			ext = ".mkv"
		} else {
			ext = ".mp4"
		}
	}
	if err := ValidateDirectMode(dt, ext, src.IncludeDanmaku); err != nil {
		UpdateClaimTransfer(db, code, "interrupted", 0, 0, false, err.Error())
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}

	ffmpegPath, ferr := util.GetFFmpegPath()
	if ferr != nil {
		msg := "未找到 FFmpeg，无法执行流式封装直传"
		UpdateClaimTransfer(db, code, "interrupted", 0, 0, false, msg)
		_ = task.UpdateTaskStatusAndStage(db, taskID, "error", "interrupted", 0, msg)
		http.Error(w, msg, http.StatusServiceUnavailable)
		return
	}

	upCtx, upCancel := context.WithCancel(r.Context())
	defer upCancel()

	// Prepare and strictly validate ASS danmaku in memory BEFORE sending HTTP 200 or spawning FFmpeg.
	var assBytes []byte
	if src.IncludeDanmaku {
		var elems []danmaku.Elem
		var fstats danmaku.FetchStats
		var derr error
		if src.DanmakuFetcher != nil {
			elems, fstats, derr = src.DanmakuFetcher(upCtx, client)
		} else {
			elems, fstats, derr = danmaku.FetchAllWithOptions(upCtx, client, src.Bvid, src.Cid, src.Duration, danmaku.FetchOptions{
				MaxWorkers: 4,
				AcquireSlot: func(ctx context.Context) (func(), error) {
					return task.AcquireGlobalConnSlot(ctx, nil)
				},
				OnThrottle: func(until time.Time, effCap int, reason string) {
					task.ReportTaskOriginThrottle(taskID, 4, effCap, reason, until)
				},
			}, nil)
		}
		if derr != nil {
			var rlErr *bilibili.RateLimitError
			if errors.As(derr, &rlErr) {
				UpdateClaimTransfer(db, code, "interrupted", 0, 0, false, rlErr.Message)
				_ = task.UpdateTaskStatusAndStage(db, taskID, "error", "interrupted", 0, rlErr.Message)
				http.Error(w, rlErr.Message, http.StatusTooManyRequests)
				return
			}
			msg := fmt.Sprintf("直传弹幕获取失败：%v（如需无字幕直传，请取消勾选「包含弹幕」）", derr)
			UpdateClaimTransfer(db, code, "interrupted", 0, 0, false, msg)
			_ = task.UpdateTaskStatusAndStage(db, taskID, "error", "interrupted", 0, msg)
			http.Error(w, msg, http.StatusBadGateway)
			return
		}
		if len(elems) == 0 {
			msg := fstats.Warning
			if msg == "" {
				msg = "该视频暂无弹幕"
			}
			msg = msg + "；已启用「包含弹幕」，请取消勾选后重试或改选「主机暂存」"
			UpdateClaimTransfer(db, code, "interrupted", 0, 0, false, msg)
			_ = task.UpdateTaskStatusAndStage(db, taskID, "error", "interrupted", 0, msg)
			http.Error(w, msg, http.StatusUnprocessableEntity)
			return
		}
		var assBuf bytes.Buffer
		assBuf.Grow(max(4096, len(elems)*96))
		cstats, werr := danmaku.WriteASS(&assBuf, elems, src.VideoWidth, src.VideoHeight, danmaku.GetStyleConfig())
		if werr != nil || cstats.RenderedCount == 0 {
			msg := "无法生成有效的 ASS 弹幕数据，已中止直传（禁止静默丢弃弹幕）"
			UpdateClaimTransfer(db, code, "interrupted", 0, 0, false, msg)
			_ = task.UpdateTaskStatusAndStage(db, taskID, "error", "interrupted", 0, msg)
			http.Error(w, msg, http.StatusUnprocessableEntity)
			return
		}
		if _, verr := danmaku.ValidateASSBytes(assBuf.Bytes()); verr != nil {
			msg := fmt.Sprintf("弹幕 ASS 校验失败：%v", verr)
			UpdateClaimTransfer(db, code, "interrupted", 0, 0, false, msg)
			_ = task.UpdateTaskStatusAndStage(db, taskID, "error", "interrupted", 0, msg)
			http.Error(w, msg, http.StatusUnprocessableEntity)
			return
		}
		assBytes = assBuf.Bytes()
	}

	// Start an ephemeral loopback-only authenticated HTTP bridge so FFmpeg reads upstream streams
	// with Range/backup-URL support and in-memory ASS bytes without creating any files on host disk.
	tok, terr := GenerateToken()
	if terr != nil {
		http.Error(w, "无法初始化流式封装通道", http.StatusInternalServerError)
		return
	}

	videoURLs := make([]string, 0, 1+len(src.VideoBackupURLs))
	if u := strings.TrimSpace(src.VideoURL); u != "" {
		videoURLs = append(videoURLs, u)
	}
	videoURLs = append(videoURLs, src.VideoBackupURLs...)
	audioURLs := make([]string, 0, 1+len(src.AudioBackupURLs))
	if u := strings.TrimSpace(src.AudioURL); u != "" {
		audioURLs = append(audioURLs, u)
	}
	audioURLs = append(audioURLs, src.AudioBackupURLs...)

	muxInputs := 0
	if dt != "audio" && len(videoURLs) > 0 {
		muxInputs++
	}
	if dt != "video" && len(audioURLs) > 0 {
		muxInputs++
	}
	configuredThreads := task.GetDownloadThreads()
	if configuredThreads < 1 {
		configuredThreads = 1
	} else if configuredThreads > 16 {
		configuredThreads = 16
	}
	muxCallerMax := 1
	if muxInputs == 2 && configuredThreads >= 2 {
		muxCallerMax = 2
	}
	dualSameOrigin := muxInputs == 2 && sameOriginURLs(videoURLs, audioURLs)
	// When both video and audio share the same origin and concurrency is limited to 1
	// (either Normal tier or adaptive 429 step-down to 1), FFmpeg cannot safely hold both
	// inputs open without risking deadlock. Fail fast with an actionable Host-Staging prompt.
	if dualSameOrigin {
		effCap, _, until := bilibili.OriginThrottles.Get(videoURLs[0]).Status(muxCallerMax)
		if configuredThreads <= 1 || effCap <= 1 {
			msg := "当前单连接上限（1 路）下无法同时流式直传同源音视频，为避免互等超时请改选「主机暂存」"
			if !until.IsZero() {
				secs := int(math.Ceil(time.Until(until).Seconds()))
				if secs < 1 {
					secs = 1
				}
				w.Header().Set("Retry-After", strconv.Itoa(secs))
				msg = fmt.Sprintf("源站限流已降为 1 路，请于 %s 后重试或改选「主机暂存」", until.Local().Format("15:04:05"))
				task.RecordTaskThrottleOutcome(taskID, configuredThreads, 1, "HTTP 429 源站限流降为 1 路", until, true)
				UpdateClaimTransfer(db, code, "interrupted", 0, 0, false, msg)
				_ = task.UpdateTaskStatusAndStage(db, taskID, "error", "interrupted", 0, msg)
				http.Error(w, msg, http.StatusTooManyRequests)
				return
			}
			if effCap <= 1 && configuredThreads > 1 {
				task.RecordTaskThrottleOutcome(taskID, configuredThreads, 1, "HTTP 429 源站限流降为 1 路", time.Time{}, true)
			}
			UpdateClaimTransfer(db, code, "interrupted", 0, 0, false, msg)
			_ = task.UpdateTaskStatusAndStage(db, taskID, "error", "interrupted", 0, msg)
			http.Error(w, msg, http.StatusConflict)
			return
		}
	}

	var fatalMu sync.Mutex
	var fatalStatus int
	var fatalErrMsg string
	var fatalRetryUntil time.Time
	recordFatal := func(status int, msg string, retryUntil time.Time) {
		fatalMu.Lock()
		defer fatalMu.Unlock()
		if fatalStatus == 0 {
			fatalStatus = status
			fatalErrMsg = msg
			fatalRetryUntil = retryUntil
		}
	}
	getFatal := func() (int, string, time.Time) {
		fatalMu.Lock()
		defer fatalMu.Unlock()
		return fatalStatus, fatalErrMsg, fatalRetryUntil
	}

	proxyStream := func(bw http.ResponseWriter, br *http.Request, label string, urls []string) {
		if !TokensEqual(br.URL.Query().Get("tok"), tok) {
			http.Error(bw, "forbidden", http.StatusForbidden)
			return
		}
		if len(urls) == 0 {
			recordFatal(http.StatusBadGateway, label+"来源地址为空", time.Time{})
			http.Error(bw, "missing upstream", http.StatusBadGateway)
			return
		}
		rangeHdr := strings.TrimSpace(br.Header.Get("Range"))
		resp, _, release, err := openUpstreamWithRetry(upCtx, client, urls, rangeHdr, "", muxCallerMax, func(until time.Time, effCap int, reason string) {
			task.ReportTaskOriginThrottle(taskID, configuredThreads, effCap, reason, until)
			if dualSameOrigin && effCap <= 1 {
				msg := "源站限流已降为 1 路，无法安全同时流式直传同源音视频，请改选「主机暂存」"
				if !until.IsZero() {
					msg = fmt.Sprintf("源站限流已降为 1 路，请于 %s 后重试或改选「主机暂存」", until.Local().Format("15:04:05"))
				}
				task.RecordTaskThrottleOutcome(taskID, configuredThreads, 1, "HTTP 429 源站限流降为 1 路", until, true)
				recordFatal(http.StatusTooManyRequests, msg, until)
				upCancel()
			}
		})
		if err != nil || resp == nil {
			var rlErr *bilibili.RateLimitError
			if errors.As(err, &rlErr) {
				recordFatal(http.StatusTooManyRequests, rlErr.Message, rlErr.Until)
				http.Error(bw, rlErr.Message, http.StatusTooManyRequests)
				upCancel()
				return
			}
			var stErr *bilibili.HTTPStatusError
			if errors.As(err, &stErr) {
				if stErr.Code == http.StatusRequestedRangeNotSatisfiable {
					if stErr.ContentRange != "" {
						bw.Header().Set("Content-Range", stErr.ContentRange)
					}
					http.Error(bw, "range not satisfiable", http.StatusRequestedRangeNotSatisfiable)
					return
				}
				if isTerminalAuthStatus(stErr.Code) {
					recordFatal(stErr.Code, fmt.Sprintf("%s上游授权链接已失效（HTTP %d），请重新解析并创建任务", label, stErr.Code), time.Time{})
					http.Error(bw, stErr.Error(), stErr.Code)
					upCancel()
					return
				}
			}
			recordFatal(http.StatusBadGateway, fmt.Sprintf("%s上游连接失败：%v", label, err), time.Time{})
			http.Error(bw, "upstream error", http.StatusBadGateway)
			upCancel()
			return
		}
		defer func() {
			_ = resp.Body.Close()
			if release != nil {
				release()
			}
		}()
		if ct := resp.Header.Get("Content-Type"); ct != "" {
			bw.Header().Set("Content-Type", ct)
		}
		if resp.ContentLength >= 0 {
			bw.Header().Set("Content-Length", fmt.Sprintf("%d", resp.ContentLength))
		}
		if ar := resp.Header.Get("Accept-Ranges"); ar != "" {
			bw.Header().Set("Accept-Ranges", ar)
		}
		if cr := resp.Header.Get("Content-Range"); cr != "" {
			bw.Header().Set("Content-Range", cr)
		}
		bw.WriteHeader(resp.StatusCode)

		bufPtr := directBufferPool.Get().(*[]byte)
		defer directBufferPool.Put(bufPtr)
		copied, copyErr := io.CopyBuffer(bw, resp.Body, *bufPtr)
		// Distinguish normal FFmpeg probe/seek cancellation from genuine upstream short-read truncation.
		if br.Context().Err() == nil && upCtx.Err() == nil {
			if copyErr != nil {
				recordFatal(http.StatusBadGateway, fmt.Sprintf("%s上游读取中断：%v", label, copyErr), time.Time{})
				upCancel()
				return
			}
			if resp.ContentLength >= 0 && copied < resp.ContentLength {
				recordFatal(http.StatusBadGateway, fmt.Sprintf("%s上游数据不完整（已读 %d / 预期 %d 字节）", label, copied, resp.ContentLength), time.Time{})
				upCancel()
				return
			}
		}
	}

	bridgeMux := http.NewServeMux()
	bridgeMux.HandleFunc("/v", func(bw http.ResponseWriter, br *http.Request) {
		proxyStream(bw, br, "视频", videoURLs)
	})
	bridgeMux.HandleFunc("/a", func(bw http.ResponseWriter, br *http.Request) {
		proxyStream(bw, br, "音频", audioURLs)
	})
	if len(assBytes) > 0 {
		bridgeMux.HandleFunc("/d.ass", func(bw http.ResponseWriter, br *http.Request) {
			if !TokensEqual(br.URL.Query().Get("tok"), tok) {
				http.Error(bw, "forbidden", http.StatusForbidden)
				return
			}
			bw.Header().Set("Content-Type", "text/plain; charset=utf-8")
			http.ServeContent(bw, br, "danmaku.ass", time.Unix(0, 0), bytes.NewReader(assBytes))
		})
	}

	bridgeLn, lerr := net.Listen("tcp", "127.0.0.1:0")
	if lerr != nil {
		http.Error(w, "无法启动本地流式桥接", http.StatusInternalServerError)
		return
	}
	bridgeSrv := &http.Server{Handler: bridgeMux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = bridgeSrv.Serve(bridgeLn) }()
	defer bridgeSrv.Close()

	bridgeBase := "http://" + bridgeLn.Addr().String()
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-nostats"}
	inputIdx := 0
	videoIdx := -1
	audioIdx := -1
	subIdx := -1

	if dt != "audio" {
		args = append(args, "-rw_timeout", "30000000", "-i", bridgeBase+"/v?tok="+url.QueryEscape(tok))
		videoIdx = inputIdx
		inputIdx++
	}
	if dt != "video" {
		args = append(args, "-rw_timeout", "30000000", "-i", bridgeBase+"/a?tok="+url.QueryEscape(tok))
		audioIdx = inputIdx
		inputIdx++
	}
	if len(assBytes) > 0 {
		args = append(args, "-i", bridgeBase+"/d.ass?tok="+url.QueryEscape(tok))
		subIdx = inputIdx
		inputIdx++
	}

	if videoIdx >= 0 {
		args = append(args, "-map", fmt.Sprintf("%d:v:0", videoIdx))
	}
	if audioIdx >= 0 {
		args = append(args, "-map", fmt.Sprintf("%d:a:0", audioIdx))
	}
	if subIdx >= 0 {
		args = append(args, "-map", fmt.Sprintf("%d:0", subIdx))
	}

	muxKind := "fmp4"
	contentType := "video/mp4"
	if ext == ".mkv" {
		muxKind = "matroska"
		contentType = "video/x-matroska"
		args = append(args, "-map_metadata", "-1", "-c", "copy")
		if subIdx >= 0 {
			args = append(args,
				"-c:s", "ass",
				"-metadata:s:s:0", "language=chi",
				"-metadata:s:s:0", "title=danmaku",
				"-disposition:s:0", "default",
			)
		}
		args = append(args,
			"-avoid_negative_ts", "make_zero",
			"-metadata", "description="+src.Bvid,
			"-metadata", "artist="+src.Owner,
			"-f", "matroska", "pipe:1",
		)
	} else {
		args = append(args,
			"-map_metadata", "-1", "-c", "copy",
			"-avoid_negative_ts", "make_zero",
			"-movflags", "frag_keyframe+empty_moov+default_base_moof",
			"-strict", "unofficial",
			"-metadata", "description="+src.Bvid,
			"-metadata", "artist="+src.Owner,
			"-f", "mp4", "pipe:1",
		)
	}

	cmd := util.CommandContext(upCtx, ffmpegPath, args...)
	var stderr tailStderr
	cmd.Stderr = &stderr
	stdout, serr := cmd.StdoutPipe()
	if serr != nil {
		msg := fmt.Sprintf("创建流式封装管道失败：%v", serr)
		UpdateClaimTransfer(db, code, "interrupted", 0, 0, false, msg)
		http.Error(w, msg, http.StatusInternalServerError)
		return
	}
	if err := cmd.Start(); err != nil {
		msg := fmt.Sprintf("启动 FFmpeg 流式封装失败：%v", err)
		UpdateClaimTransfer(db, code, "interrupted", 0, 0, false, msg)
		http.Error(w, msg, http.StatusInternalServerError)
		return
	}

	tier := NormalizeDirectBufferTier(string(src.BufferTier))
	// Stream FFmpeg stdout through the bounded host ring buffer.
	// firstChunkGate commits HTTP 200 headers only after FFmpeg produces its first valid bytes.
	headersCommitted := false
	bstats := StreamViaDirectBuffer(upCtx, w, stdout, stdout, tier, func(_ []byte) error {
		headersCommitted = true
		_ = task.UpdateTaskStatusAndStage(db, taskID, "running", "streaming", 0, "")
		UpdateClaimTransfer(db, code, "streaming", 0, 0, false, "")
		if counter != nil {
			counter.Store(0)
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename*=UTF-8''%s", url.PathEscape(src.Filename)))
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Accept-Ranges", "none")
		w.Header().Set("X-Kamiyadown-Stream-Mux", muxKind)
		w.Header().Set("X-Kamiyadown-Direct-Buffer", string(tier))
		w.WriteHeader(http.StatusOK)
		return nil
	}, func(n int64) {
		if counter != nil {
			counter.Store(n)
		}
	})

	if !headersCommitted {
		upCancel()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		waitErr := cmd.Wait()
		fCode, fMsg, fUntil := getFatal()
		if fCode == http.StatusTooManyRequests {
			if !fUntil.IsZero() {
				secs := int(math.Ceil(time.Until(fUntil).Seconds()))
				if secs < 1 {
					secs = 1
				}
				w.Header().Set("Retry-After", strconv.Itoa(secs))
			}
			task.RecordTaskThrottleOutcome(taskID, configuredThreads, 1, "HTTP 429 源站限流降为 1 路", fUntil, dualSameOrigin)
			UpdateClaimTransfer(db, code, "interrupted", 0, 0, false, fMsg)
			_ = task.UpdateTaskStatusAndStage(db, taskID, "error", "interrupted", 0, fMsg)
			http.Error(w, fMsg, http.StatusTooManyRequests)
			return
		}
		if isTerminalAuthStatus(fCode) {
			GlobalManager.RemoveDirectSource(taskID)
			UpdateClaimTransfer(db, code, "interrupted", 0, 0, false, fMsg)
			_ = task.UpdateTaskStatusAndStage(db, taskID, "error", "interrupted", 0, fMsg)
			if fCode == http.StatusNotFound || fCode == http.StatusGone {
				http.Error(w, fMsg, http.StatusGone)
			} else {
				http.Error(w, fMsg, http.StatusBadGateway)
			}
			return
		}
		reason := fMsg
		if reason == "" {
			reason = stderr.String()
		}
		if reason == "" && bstats.ReadErr != nil {
			reason = bstats.ReadErr.Error()
		}
		if reason == "" && waitErr != nil {
			reason = waitErr.Error()
		}
		if reason == "" {
			reason = "未产出任何媒体数据"
		}
		msg := fmt.Sprintf("流式封装直传启动失败：%s", reason)
		UpdateClaimTransfer(db, code, "interrupted", 0, 0, false, msg)
		_ = task.UpdateTaskStatusAndStage(db, taskID, "error", "interrupted", 0, msg)
		http.Error(w, msg, http.StatusBadGateway)
		return
	}

	written, copyErr := bstats.Written, bstats.CopyErr
	if copyErr != nil || upCtx.Err() != nil {
		upCancel()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	}
	waitErr := cmd.Wait()
	fCode, fMsg, fUntil := getFatal()

	if copyErr == nil && waitErr == nil && upCtx.Err() == nil && fCode == 0 {
		UpdateClaimTransfer(db, code, "completed", written, written, false, "")
		_ = task.UpdateTaskStatusAndStage(db, taskID, "done", "completed", 0, "")
		return
	}

	if fCode == http.StatusTooManyRequests {
		task.RecordTaskThrottleOutcome(taskID, configuredThreads, 1, "HTTP 429 源站限流降为 1 路", fUntil, dualSameOrigin)
	}

	if isClaimOrTaskRevoked(db, code, taskID) {
		msg := fmt.Sprintf("流式封装直传已取消/撤销（已传输 %d 字节，主机未保留副本，FFmpeg 与连接已释放）", written)
		UpdateClaimTransfer(db, code, "revoked", written, 0, false, msg)
		_ = task.UpdateTaskStatusAndStage(db, taskID, "canceled", "revoked", 0, msg)
		return
	}

	errReason := fMsg
	if errReason == "" {
		if copyErr != nil {
			errReason = copyErr.Error()
		} else if s := stderr.String(); s != "" {
			errReason = s
		} else if waitErr != nil {
			errReason = waitErr.Error()
		} else {
			errReason = "连接已断开"
		}
	}
	if isTerminalAuthStatus(fCode) {
		GlobalManager.RemoveDirectSource(taskID)
	}
	msg := fmt.Sprintf("流式封装直传中断（已传输 %d 字节，主机未保留副本；流式封装不支持字节断点续传，请从头重试或改选「主机暂存」）：%s", written, errReason)
	UpdateClaimTransfer(db, code, "interrupted", written, 0, false, msg)
	_ = task.UpdateTaskStatusAndStage(db, taskID, "error", "interrupted", 0, msg)
}
