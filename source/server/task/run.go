package task

import (
	"kamiyadown/bilibili"
	"kamiyadown/danmaku"
	"kamiyadown/util"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

func (t *Task) Start() {
	GlobalTaskMux.Lock()
	if stopping {
		GlobalTaskMux.Unlock()
		return
	}
	if t.DownloadType == "" {
		t.DownloadType = "merge"
	}
	t.mu.Lock()
	t.ctx, t.cancel = context.WithCancel(context.Background())
	t.phase = "waiting"
	t.initTracksLocked()
	t.mu.Unlock()
	GlobalTaskList = append(GlobalTaskList, t)
	taskWorkers.Add(1)
	GlobalTaskMux.Unlock()
	defer taskWorkers.Done()
	defer t.cancel()
	defer pruneHistory()
	defer notifyTerminalHooks(t.ID)
	db := util.MustGetDB()
	sessdata, err := bilibili.GetSessdata(db)
	if errors.Is(err, sql.ErrNoRows) {
		sessdata = ""
		err = nil
	}
	if err == nil {
		err = t.execute(db, &bilibili.BiliClient{SESSDATA: sessdata})
	}
	if err != nil {
		if t.wasCanceledByUser() {
			if t.EffectiveDeliveryMode() == "staged" {
				t.mu.Lock()
				t.StageStatus = "canceled"
				t.StageBytes = 0
				t.mu.Unlock()
				_ = UpdateStageState(db, t.ID, "canceled", 0, "", "任务已取消")
			}
			if updateErr := t.UpdateStatus(db, "canceled", errors.New("任务已取消")); updateErr != nil {
				log.Printf("cannot persist canceled task %d: %v", t.ID, updateErr)
			}
			return
		}
		if IsDiskFullError(err) {
			err = SanitizeDiskFullError(t.EffectiveDeliveryMode())
			if t.EffectiveDeliveryMode() == "staged" {
				t.mu.Lock()
				t.StageSpaceStatus = "insufficient"
				basis := t.StageSizeBasis
				t.mu.Unlock()
				_ = UpdateStageSpaceStatus(db, t.ID, "insufficient", basis)
			}
		}
		if t.EffectiveDeliveryMode() == "staged" {
			t.mu.Lock()
			t.StageStatus = "error"
			t.StageBytes = 0
			t.mu.Unlock()
			_ = UpdateStageState(db, t.ID, "error", 0, "", err.Error())
		}
		if updateErr := t.UpdateStatus(db, "error", err); updateErr != nil {
			log.Printf("cannot persist failed task %d: %v", t.ID, updateErr)
		}
	}
}

func (t *Task) execute(db *sql.DB, client *bilibili.BiliClient) error {
	if t.MultiTrack != nil && len(t.MultiTrack.Tracks) > 0 {
		return t.executeMultiTrack(db, client)
	}
	type mediaItem struct {
		kind string
		urls []string
	}
	media := []mediaItem{}
	if t.DownloadType != "video" {
		urls := append([]string{t.Audio}, t.AudioBackupURLs...)
		media = append(media, mediaItem{kind: "audio", urls: urls})
	}
	if t.DownloadType != "audio" {
		urls := append([]string{t.Video}, t.VideoBackupURLs...)
		media = append(media, mediaItem{kind: "video", urls: urls})
	}

	fragments := make([]string, len(media))
	var tempDanmakuASS string
	cleanup := func() {
		for _, path := range fragments {
			if path == "" {
				continue
			}
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				log.Printf("temporary media cleanup: %v", err)
			}
		}
		fragments = nil
		if tempDanmakuASS != "" {
			if err := os.Remove(tempDanmakuASS); err != nil && !os.IsNotExist(err) {
				log.Printf("temporary danmaku cleanup: %v", err)
			}
			tempDanmakuASS = ""
		}
	}
	defer cleanup()

	// Always release the download slot before waiting for the merge slot.
	var danmakuASSPath string
	err := func() error {
		t.mu.RLock()
		initPrio := t.QueuePriority
		t.mu.RUnlock()
		if err := GlobalDownloadSem.AcquireContextWithID(t.context(), t.ID, initPrio); err != nil {
			return err
		}
		defer GlobalDownloadSem.Release()
		if err := t.UpdateStatus(db, "running"); err != nil {
			return err
		}

		// Snapshot concurrency tier once at task start so later changes only affect unstarted tasks.
		threads := GetDownloadThreads()
		if threads < 1 {
			threads = 1
		} else if threads > 16 {
			threads = 16
		}
		taskConnSem := util.NewSemaphore(threads)
		t.setConfiguredConnections(threads)
		dlOpts := DownloadOptions{
			Threads:     threads,
			TaskConnSem: taskConnSem,
		}

		// Normal tier (threads == 1): download media tracks strictly sequentially (peak source concurrency = 1).
		// Higher tiers: download tracks concurrently sharing ONE per-task connection semaphore.
		var wg sync.WaitGroup
		var errOnce sync.Once
		var firstErr error
		setErr := func(e error) {
			errOnce.Do(func() {
				firstErr = e
				if t.cancel != nil {
					t.cancel()
				}
			})
		}

		if threads == 1 {
			for i, item := range media {
				fragPath := filepath.Join(t.Folder, strconv.FormatInt(t.ID, 10)+"."+item.kind)
				fragments[i] = fragPath
				if dlErr := DownloadMediaWithOptions(client, item.urls, t, item.kind, dlOpts); dlErr != nil {
					setErr(fmt.Errorf("下载%s失败：%w", item.kind, dlErr))
					return firstErr
				}
			}
			if t.IncludeDanmaku && t.DownloadType != "audio" {
				assPath, dmErr := t.prepareDanmakuWithOptions(client, threads, taskConnSem)
				if dmErr != nil {
					setErr(dmErr)
					return firstErr
				}
				danmakuASSPath = assPath
				tempDanmakuASS = assPath
			}
			return firstErr
		}

		for i, item := range media {
			idx := i
			it := item
			fragPath := filepath.Join(t.Folder, strconv.FormatInt(t.ID, 10)+"."+it.kind)
			fragments[idx] = fragPath
			wg.Add(1)
			go func() {
				defer wg.Done()
				if dlErr := DownloadMediaWithOptions(client, it.urls, t, it.kind, dlOpts); dlErr != nil {
					setErr(fmt.Errorf("下载%s失败：%w", it.kind, dlErr))
				}
			}()
		}
		if t.IncludeDanmaku && t.DownloadType != "audio" {
			wg.Add(1)
			go func() {
				defer wg.Done()
				assPath, dmErr := t.prepareDanmakuWithOptions(client, threads, taskConnSem)
				if dmErr != nil {
					setErr(dmErr)
					return
				}
				danmakuASSPath = assPath
				tempDanmakuASS = assPath
			}()
		}
		wg.Wait()
		return firstErr
	}()
	if err != nil {
		return err
	}

	t.setPhase("waiting_merge")
	if err := GlobalMergeSem.AcquireContext(t.context()); err != nil {
		return err
	}
	defer GlobalMergeSem.Release()
	t.setPhase("merging")
	// Order inputs with video first, audio second when merging.
	ordered := make([]string, 0, len(media))
	for _, m := range media {
		if m.kind == "video" {
			ordered = append(ordered, filepath.Join(t.Folder, strconv.FormatInt(t.ID, 10)+".video"))
		}
	}
	for _, m := range media {
		if m.kind == "audio" {
			ordered = append(ordered, filepath.Join(t.Folder, strconv.FormatInt(t.ID, 10)+".audio"))
		}
	}
	if err := t.MergeMediaWithDanmaku(t.FilePath(), danmakuASSPath, ordered...); err != nil {
		return err
	}
	// Publish completion after releasing the temporary input files.
	cleanup()
	if t.wasCanceledByUser() {
		return context.Canceled
	}
	if t.EffectiveDeliveryMode() == "staged" {
		var stagedSize int64
		if info, serr := os.Stat(t.FilePath()); serr == nil {
			stagedSize = info.Size()
		}
		t.mu.Lock()
		t.StageStatus = "ready"
		t.StageBytes = stagedSize
		t.StageSpaceStatus = "sufficient"
		t.StageSizeBasis = "known"
		t.mu.Unlock()
		_ = UpdateStageSpaceStatus(db, t.ID, "sufficient", "known")
		if uerr := UpdateStageState(db, t.ID, "ready", stagedSize, "", ""); uerr != nil {
			log.Printf("cannot persist staged ready state for task %d: %v", t.ID, uerr)
		}
	}
	return t.UpdateStatus(db, "done")
}

func (t *Task) prepareDanmaku(client *bilibili.BiliClient) (string, error) {
	return t.prepareDanmakuWithOptions(client, GetDownloadThreads(), nil)
}

func (t *Task) prepareDanmakuWithOptions(client *bilibili.BiliClient, threads int, taskConnSem *util.Semaphore) (string, error) {
	mode := "sidecar"
	if t.EffectiveOutputExt() == ".mkv" {
		mode = "embedded"
	}
	if threads < 1 {
		threads = 1
	}
	dmWorkers := 4
	if threads < dmWorkers {
		dmWorkers = threads
	}
	t.reportDanmaku("fetching", 0.05, 0, 0, 0, 0, mode, "正在拉取弹幕分段…")
	elems, fstats, err := danmaku.FetchAllWithOptions(t.context(), client, t.Bvid, t.Cid, t.Duration, danmaku.FetchOptions{
		MaxWorkers: dmWorkers,
		AcquireSlot: func(ctx context.Context) (func(), error) {
			return acquireConnSlots(ctx, taskConnSem)
		},
		OnThrottle: func(until time.Time, effectiveCap int, reason string) {
			t.SetOriginThrottle(threads, effectiveCap, reason, until)
			t.reportDanmaku("fetching", 0.05, 0, 0, 0, 0, mode, reason)
		},
	}, func(doneSegs, totalSegs, count int) {
		pct := 0.1
		if totalSegs > 0 {
			pct = 0.1 + 0.7*float64(doneSegs)/float64(totalSegs)
		}
		t.reportDanmaku("fetching", pct, doneSegs, totalSegs, count, 0, mode, "")
	})
	if err != nil {
		t.mu.Lock()
		t.DanmakuStatus = "error:" + err.Error()
		t.DanmakuCount = 0
		t.mu.Unlock()
		t.reportDanmaku("error", 1, fstats.DoneSegs, fstats.TotalSegs, 0, 0, mode, err.Error())
		return "", fmt.Errorf("弹幕获取失败：%w（如需无字幕导出，请取消勾选「包含弹幕」）", err)
	}
	if len(elems) == 0 {
		msg := fstats.Warning
		if msg == "" {
			msg = "该视频暂无弹幕"
		}
		t.mu.Lock()
		t.DanmakuStatus = "empty"
		t.DanmakuCount = 0
		t.mu.Unlock()
		t.reportDanmaku("empty", 1, fstats.DoneSegs, fstats.TotalSegs, 0, 0, mode, msg)
		return "", fmt.Errorf("%s；已启用「包含弹幕」，请取消勾选后重试", msg)
	}
	advCount := fstats.Mode7Count + fstats.Mode9Count
	t.reportDanmaku("converting", 0.88, fstats.DoneSegs, fstats.TotalSegs, len(elems), advCount, mode, "正在生成 ASS 高级弹幕…")
	assPath := filepath.Join(t.Folder, strconv.FormatInt(t.ID, 10)+".danmaku.ass")
	cstats, werr := danmaku.WriteASSFile(assPath, elems, t.VideoWidth, t.VideoHeight, danmaku.GetStyleConfig())
	if werr != nil {
		_ = os.Remove(assPath)
		t.mu.Lock()
		t.DanmakuStatus = "error:" + werr.Error()
		t.DanmakuCount = 0
		t.mu.Unlock()
		t.reportDanmaku("error", 1, fstats.DoneSegs, fstats.TotalSegs, len(elems), advCount, mode, werr.Error())
		return "", fmt.Errorf("写入 ASS 弹幕文件失败：%w", werr)
	}
	if cstats.RenderedCount == 0 {
		_ = os.Remove(assPath)
		t.mu.Lock()
		t.DanmakuStatus = "empty"
		t.DanmakuCount = 0
		t.mu.Unlock()
		msg := "没有可渲染的有效弹幕事件；如需无字幕导出，请取消勾选「包含弹幕」"
		t.reportDanmaku("empty", 1, fstats.DoneSegs, fstats.TotalSegs, len(elems), advCount, mode, msg)
		return "", errors.New(msg)
	}
	t.mu.Lock()
	t.DanmakuStatus = mode
	t.DanmakuCount = cstats.RenderedCount
	t.mu.Unlock()
	msg := fmt.Sprintf("共 %d 条（高级 %d 条）", cstats.RenderedCount, cstats.Mode7Count+cstats.Mode9Count)
	if fstats.Warning != "" {
		msg = msg + " · " + fstats.Warning
	}
	t.reportDanmaku("done", 1, fstats.DoneSegs, fstats.TotalSegs, cstats.RenderedCount, cstats.Mode7Count+cstats.Mode9Count, mode, msg)
	return assPath, nil
}
