package lan

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"kamiyadown/task"
	"kamiyadown/util"
)

type StagedServeOptions struct {
	OnBytes func(totalForRequest int64)
}

type StagedServeResult struct {
	StatusCode    int
	Start         int64
	Written       int64
	Total         int64
	CompletedFile bool
	Err           error
}

func StageDir(downloadFolder string) string {
	return filepath.Join(downloadFolder, ".kamiyadown-staging")
}

func StagingUsage(downloadFolder string) (usedBytes int64, fileCount int, err error) {
	dir := StageDir(downloadFolder)
	info, serr := os.Stat(dir)
	if os.IsNotExist(serr) {
		return 0, 0, nil
	}
	if serr != nil {
		return 0, 0, serr
	}
	if !info.IsDir() {
		return 0, 0, errors.New("暂存目录路径无效")
	}
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, werr error) error {
		if werr != nil || d.IsDir() {
			return werr
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		fi, fiErr := d.Info()
		if fiErr == nil && fi.Mode().IsRegular() {
			usedBytes += fi.Size()
			fileCount++
		}
		return nil
	})
	return usedBytes, fileCount, err
}

func CheckStagingQuota(downloadFolder string, maxMB int, reserveBytes int64) error {
	if maxMB <= 0 {
		maxMB = 2048
	}
	used, _, err := StagingUsage(downloadFolder)
	if err != nil {
		return err
	}
	capBytes := int64(maxMB) * 1024 * 1024
	if used >= capBytes || (reserveBytes > 0 && used+reserveBytes > capBytes) {
		return fmt.Errorf("主机暂存已达到磁盘上限（已用 %.1f MB / 上限 %d MB），请清理过期或已领取暂存后再试", float64(used)/(1024*1024), maxMB)
	}
	return nil
}

func CheckedStagedFilePath(record *task.TaskInDB) (string, error) {
	if record == nil || record.EffectiveDeliveryMode() != "staged" {
		return "", errors.New("该任务不是主机暂存模式")
	}
	if record.Status != "done" || record.StageStatus != "ready" {
		return "", errors.New("暂存文件尚未就绪或已清理")
	}
	folder, err := filepath.EvalSymlinks(record.Folder)
	if err != nil {
		return "", err
	}
	path, err := filepath.EvalSymlinks(record.FilePath())
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(folder, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", errors.New("暂存文件路径越界")
	}
	return path, nil
}

func copyWithBackpressure(ctx context.Context, w http.ResponseWriter, src io.Reader, onBytes func(int64)) (int64, error) {
	bufPtr := directBufferPool.Get().(*[]byte)
	defer directBufferPool.Put(bufPtr)
	buf := *bufPtr

	rc := http.NewResponseController(w)
	defer func() { _ = rc.SetWriteDeadline(time.Time{}) }()

	flusher, canFlush := w.(http.Flusher)
	var written int64
	var lastFlush time.Time
	var lastDeadline time.Time
	flushedFirst := false
	chunksSinceCheck := 0

	for {
		if ctx.Err() != nil {
			return written, ctx.Err()
		}
		n, rerr := src.Read(buf)
		if n > 0 {
			chunksSinceCheck++
			checkClock := !flushedFirst || chunksSinceCheck >= 4 || n < len(buf)
			var now time.Time
			if checkClock {
				now = time.Now()
				chunksSinceCheck = 0
				if lastDeadline.IsZero() || now.Sub(lastDeadline) >= directDeadlineInterval {
					if directWriteTimeout > 0 {
						_ = rc.SetWriteDeadline(now.Add(directWriteTimeout))
					}
					lastDeadline = now
				}
			}
			wn, werr := w.Write(buf[:n])
			if wn > 0 {
				written += int64(wn)
				if onBytes != nil {
					onBytes(written)
				}
			}
			if werr != nil {
				return written, werr
			}
			if wn != n {
				return written, io.ErrShortWrite
			}
			if canFlush && (!flushedFirst || (checkClock && now.Sub(lastFlush) >= directFlushInterval)) {
				flusher.Flush()
				flushedFirst = true
				lastFlush = now
			}
		}
		if rerr != nil {
			if rerr == io.EOF {
				return written, nil
			}
			return written, rerr
		}
	}
}

func ifRangeMatches(ifRange, etag string, modTime time.Time) bool {
	ifRange = strings.TrimSpace(ifRange)
	if ifRange == "" {
		return true
	}
	if strings.HasPrefix(ifRange, `"`) || strings.HasPrefix(ifRange, `W/"`) {
		return ifRange == etag
	}
	t, err := http.ParseTime(ifRange)
	if err != nil {
		return false
	}
	return !modTime.Truncate(time.Second).After(t)
}

func stagedContentType(ext string) string {
	switch strings.ToLower(ext) {
	case ".mp4":
		return "video/mp4"
	case ".mkv":
		return "video/x-matroska"
	case ".m4a":
		return "audio/mp4"
	case ".flac":
		return "audio/flac"
	default:
		return "application/octet-stream"
	}
}

// ServeStagedFile serves a completed staged file with strong ETag, If-Range validation,
// Range 206 resume, pooled bounded buffers, write deadline backpressure, and cancellation support.
func ServeStagedFile(w http.ResponseWriter, r *http.Request, record *task.TaskInDB, opts StagedServeOptions) StagedServeResult {
	path, perr := CheckedStagedFilePath(record)
	if perr != nil {
		http.Error(w, perr.Error(), http.StatusNotFound)
		return StagedServeResult{StatusCode: http.StatusNotFound, Err: perr}
	}
	f, oerr := os.Open(path)
	if oerr != nil {
		http.Error(w, "无法读取暂存文件", http.StatusNotFound)
		return StagedServeResult{StatusCode: http.StatusNotFound, Err: oerr}
	}
	defer f.Close()
	info, serr := f.Stat()
	if serr != nil {
		http.Error(w, "无法读取文件信息", http.StatusInternalServerError)
		return StagedServeResult{StatusCode: http.StatusInternalServerError, Err: serr}
	}
	if !info.Mode().IsRegular() {
		http.Error(w, "暂存文件无效", http.StatusNotFound)
		return StagedServeResult{StatusCode: http.StatusNotFound}
	}

	size := info.Size()
	modTime := info.ModTime().UTC()
	ext := record.EffectiveOutputExt()
	etag := fmt.Sprintf(`"%d-%d-%d"`, record.ID, size, modTime.UnixNano())
	safeName := util.FilterFileName(record.Title) + ext

	w.Header().Set("ETag", etag)
	w.Header().Set("Last-Modified", modTime.Format(http.TimeFormat))
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename*=UTF-8''%s", url.PathEscape(safeName)))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")

	// Delegate HEAD, conditional requests, and multi-range requests to stdlib ServeContent.
	if r.Method == http.MethodHead ||
		r.Header.Get("If-None-Match") != "" ||
		r.Header.Get("If-Modified-Since") != "" ||
		strings.Contains(r.Header.Get("Range"), ",") {
		http.ServeContent(w, r, filepath.Base(path), modTime, f)
		return StagedServeResult{StatusCode: http.StatusOK, Total: size}
	}

	rangeHdr := strings.TrimSpace(r.Header.Get("Range"))
	var start int64
	end := size - 1
	statusCode := http.StatusOK
	if rangeHdr != "" && ifRangeMatches(r.Header.Get("If-Range"), etag, modTime) {
		var rStart, rEnd int64
		var rErr error
		if strings.HasPrefix(strings.ToLower(rangeHdr), "bytes=-") {
			suffix, serr := strconv.ParseInt(strings.TrimSpace(rangeHdr[len("bytes=-"):]), 10, 64)
			if serr != nil || suffix <= 0 || size == 0 {
				rErr = errors.New("invalid suffix range")
			} else {
				if suffix > size {
					suffix = size
				}
				rStart = size - suffix
				rEnd = size - 1
			}
		} else {
			_, rStart, rEnd, rErr = parseSingleByteRange(rangeHdr)
		}
		if rErr != nil || rStart >= size {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", size))
			http.Error(w, "请求字节范围超出文件大小", http.StatusRequestedRangeNotSatisfiable)
			return StagedServeResult{StatusCode: http.StatusRequestedRangeNotSatisfiable, Total: size, Err: rErr}
		}
		start = rStart
		if rEnd >= 0 && rEnd < size {
			end = rEnd
		}
		statusCode = http.StatusPartialContent
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, size))
	}

	length := end - start + 1
	if size == 0 {
		length = 0
		end = -1
	}
	w.Header().Set("Content-Type", stagedContentType(ext))
	w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
	w.WriteHeader(statusCode)
	if length == 0 {
		return StagedServeResult{StatusCode: statusCode, Start: start, Total: size, CompletedFile: true}
	}

	reader := io.NewSectionReader(f, start, length)
	written, copyErr := copyWithBackpressure(r.Context(), w, reader, func(n int64) {
		if opts.OnBytes != nil {
			opts.OnBytes(start + n)
		}
	})
	completed := copyErr == nil && written == length && (start+written >= size)
	return StagedServeResult{
		StatusCode:    statusCode,
		Start:         start,
		Written:       written,
		Total:         size,
		CompletedFile: completed,
		Err:           copyErr,
	}
}

func removeTaskFiles(tk *task.TaskInDB) {
	if tk == nil {
		return
	}
	_ = os.Remove(tk.FilePath())
	_ = os.Remove(tk.SidecarDanmakuPath())
}

// CleanupExpired purges expired staged files and marks expired direct/staged claims.
func CleanupExpired(db *sql.DB, now time.Time) (int, error) {
	if db == nil {
		return 0, nil
	}
	nowStr := now.UTC().Format(time.RFC3339)
	cleaned := 0

	rows, err := db.Query(`SELECT id FROM task WHERE delivery_mode = 'staged' AND stage_status = 'ready' AND stage_expires_at != '' AND stage_expires_at <= ?`, nowStr)
	if err == nil {
		var ids []int64
		for rows.Next() {
			var id int64
			if rows.Scan(&id) == nil {
				ids = append(ids, id)
			}
		}
		rows.Close()
		for _, id := range ids {
			if tk, gerr := task.GetTask(db, int(id)); gerr == nil {
				GlobalManager.CancelStreamsByTask(id)
				removeTaskFiles(tk)
				_ = task.UpdateStageState(db, id, "expired", 0, "", "暂存文件已超过保留期限并自动清理")
				_, _ = db.Exec(`UPDATE lan_claim SET status = 'expired' WHERE task_id = ? AND status IN ('active', 'confirmed')`, id)
				cleaned++
			}
		}
	}

	dRows, derr := db.Query(`SELECT id FROM task WHERE delivery_mode = 'direct' AND stage_status = 'awaiting_claim' AND stage_expires_at != '' AND stage_expires_at <= ?`, nowStr)
	if derr == nil {
		var dids []int64
		for dRows.Next() {
			var id int64
			if dRows.Scan(&id) == nil {
				dids = append(dids, id)
			}
		}
		dRows.Close()
		for _, id := range dids {
			_ = task.UpdateTaskStatusAndStage(db, id, "canceled", "expired", 0, "直传领取码已过期")
			_, _ = db.Exec(`UPDATE lan_claim SET status = 'expired' WHERE task_id = ? AND status IN ('active', 'confirmed')`, id)
			GlobalManager.RemoveDirectSource(id)
			cleaned++
		}
	}

	_, _ = db.Exec(`UPDATE lan_claim SET status = 'expired' WHERE status IN ('active', 'confirmed') AND expires_at != '' AND expires_at <= ?`, nowStr)
	if cleaned > 0 {
		GlobalManager.InvalidateStagingCache()
	}
	return cleaned, nil
}

func CleanStagedTask(db *sql.DB, taskID int64) error {
	tk, err := task.GetTask(db, int(taskID))
	if err != nil {
		return errors.New("未找到该下载任务")
	}
	if tk.EffectiveDeliveryMode() != "staged" {
		return errors.New("仅主机暂存任务支持清理暂存文件")
	}
	if tk.Status == "running" || tk.Status == "waiting" {
		return errors.New("任务仍在下载或封装中，请先取消后再清理")
	}
	GlobalManager.CancelStreamsByTask(taskID)
	removeTaskFiles(tk)
	if err := task.UpdateStageState(db, taskID, "cleaned", 0, "", ""); err != nil {
		return err
	}
	_, _ = db.Exec(`UPDATE lan_claim SET status = 'revoked', download_token = '' WHERE task_id = ? AND status IN ('active', 'confirmed')`, taskID)
	GlobalStagingReservations.Release(taskID)
	GlobalManager.InvalidateStagingCache()
	return nil
}
