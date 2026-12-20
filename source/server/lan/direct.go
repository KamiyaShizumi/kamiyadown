package lan

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"kamiyadown/bilibili"
	"kamiyadown/task"
)

const DirectBufferBytes = 64 * 1024

var directBufferPool = sync.Pool{
	New: func() any {
		buf := make([]byte, DirectBufferBytes)
		return &buf
	},
}

type DirectSource struct {
	PrimaryURL   string
	BackupURLs   []string
	Filename     string
	ContentType  string
	RegisteredAt time.Time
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

// StreamDirect proxies bytes directly from the authorized upstream source to the claiming peer
// using a bounded 64 KiB buffer without creating any full file copy on the host disk.
func StreamDirect(
	w http.ResponseWriter,
	r *http.Request,
	client *bilibili.BiliClient,
	db *sql.DB,
	taskID int64,
	code string,
	src DirectSource,
) {
	hasRange, reqStart, reqEnd, rErr := parseSingleByteRange(r.Header.Get("Range"))
	if rErr != nil {
		http.Error(w, "无效的 Range 请求", http.StatusRequestedRangeNotSatisfiable)
		return
	}

	upCtx, upCancel := context.WithCancel(r.Context())
	defer upCancel()
	GlobalManager.RegisterActiveStream(code, taskID, upCancel)
	defer GlobalManager.UnregisterActiveStream(code, taskID)

	urls := make([]string, 0, 1+len(src.BackupURLs))
	if strings.TrimSpace(src.PrimaryURL) != "" {
		urls = append(urls, src.PrimaryURL)
	}
	urls = append(urls, src.BackupURLs...)
	if len(urls) == 0 {
		UpdateClaimTransfer(db, code, "interrupted", 0, 0, false, "直传来源地址为空")
		_ = task.UpdateTaskStatusAndStage(db, taskID, "error", "interrupted", 0, "直传来源地址为空")
		http.Error(w, "直传来源地址不可用", http.StatusBadGateway)
		return
	}

	var resp *http.Response
	var lastErr error
	for _, u := range urls {
		if hasRange {
			resp, lastErr = client.StreamRangeGET(upCtx, u, reqStart, reqEnd)
		} else {
			resp, lastErr = client.StreamGET(upCtx, u)
		}
		if lastErr == nil {
			break
		}
	}
	if lastErr != nil || resp == nil {
		msg := "无法连接上游媒体源"
		if lastErr != nil {
			msg = fmt.Sprintf("直传连接上游失败：%v", lastErr)
		}
		UpdateClaimTransfer(db, code, "interrupted", 0, 0, false, msg)
		_ = task.UpdateTaskStatusAndStage(db, taskID, "error", "interrupted", 0, msg)
		http.Error(w, msg, http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	acceptRanges := strings.ToLower(resp.Header.Get("Accept-Ranges"))
	upstreamResumable := strings.Contains(acceptRanges, "bytes") || resp.StatusCode == http.StatusPartialContent

	var expectedBytes int64 = -1
	if resp.ContentLength >= 0 {
		expectedBytes = resp.ContentLength
	}
	totalBytes := expectedBytes
	if cr := resp.Header.Get("Content-Range"); cr != "" {
		if slash := strings.LastIndexByte(cr, '/'); slash >= 0 {
			if parsedTotal, perr := strconv.ParseInt(strings.TrimSpace(cr[slash+1:]), 10, 64); perr == nil && parsedTotal > 0 {
				totalBytes = parsedTotal
			}
		}
	}

	_ = task.UpdateTaskStatusAndStage(db, taskID, "running", "streaming", 0, "")
	UpdateClaimTransfer(db, code, "streaming", 0, totalBytes, upstreamResumable, "")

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
	if expectedBytes >= 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(expectedBytes, 10))
	}
	if upstreamResumable {
		w.Header().Set("Accept-Ranges", "bytes")
	} else {
		w.Header().Set("Accept-Ranges", "none")
	}
	if resp.StatusCode == http.StatusPartialContent {
		if cr := resp.Header.Get("Content-Range"); cr != "" {
			w.Header().Set("Content-Range", cr)
		}
		w.WriteHeader(http.StatusPartialContent)
	} else {
		w.WriteHeader(http.StatusOK)
	}

	bufPtr := directBufferPool.Get().(*[]byte)
	defer directBufferPool.Put(bufPtr)
	buf := *bufPtr

	flusher, canFlush := w.(http.Flusher)
	var written int64
	var copyErr error
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			wn, werr := w.Write(buf[:n])
			written += int64(wn)
			if canFlush {
				flusher.Flush()
			}
			if werr != nil {
				copyErr = werr
				break
			}
			if wn != n {
				copyErr = io.ErrShortWrite
				break
			}
		}
		if rerr != nil {
			if rerr != io.EOF {
				copyErr = rerr
			}
			break
		}
	}

	if copyErr == nil && (expectedBytes < 0 || written == expectedBytes) && upCtx.Err() == nil {
		UpdateClaimTransfer(db, code, "completed", written, totalBytes, upstreamResumable, "")
		_ = task.UpdateTaskStatusAndStage(db, taskID, "done", "completed", 0, "")
		return
	}

	// Interrupted / canceled / short write: release upstream immediately (via deferred upCancel & Body.Close).
	claimRow, _ := GetClaimByCode(db, code, "")
	wasRevoked := (claimRow != nil && claimRow.Status == "revoked") || GlobalManager.WasTaskCanceled(taskID)
	if wasRevoked {
		msg := fmt.Sprintf("直传已取消/撤销（已传输 %d 字节，主机未保留副本，连接与缓冲已释放）", written)
		UpdateClaimTransfer(db, code, "revoked", written, totalBytes, false, msg)
		_ = task.UpdateTaskStatusAndStage(db, taskID, "canceled", "revoked", 0, msg)
		return
	}

	resumeHint := "来源不支持断点续传，继续下载需从头开始"
	if upstreamResumable {
		resumeHint = "来源支持 Range 断点续传，可在有效期内重新确认续传"
	}
	errReason := "连接已断开"
	if copyErr != nil {
		errReason = copyErr.Error()
	} else if expectedBytes >= 0 && written < expectedBytes {
		errReason = "传输未完成即中断"
	}
	msg := fmt.Sprintf("直传中断（已传输 %d 字节，主机未保留副本，已释放资源；%s）：%s", written, resumeHint, errReason)
	UpdateClaimTransfer(db, code, "interrupted", written, totalBytes, upstreamResumable, msg)
	_ = task.UpdateTaskStatusAndStage(db, taskID, "error", "interrupted", 0, msg)
}
