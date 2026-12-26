package task

import (
	"kamiyadown/bilibili"
	"kamiyadown/danmaku"
	"kamiyadown/service"
	"kamiyadown/util"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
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
	defer t.cancelExecution()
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
		var postCommit *postCommitStatusError
		if errors.As(err, &postCommit) {
			log.Printf("cannot persist completed task %d after output commit: %s", t.ID, sanitizePersistenceMessage(postCommit.cause.Error()))
			if t.EffectiveDeliveryMode() == "staged" {
				if serr := t.persistStageState(db, "error", 0, "", PostCommitPersistFailureMsg); serr != nil {
					log.Printf("cannot persist post-commit stage error for task %d: %s", t.ID, sanitizePersistenceMessage(serr.Error()))
				}
			}
			if updateErr := t.UpdateStatus(db, "error", errors.New(PostCommitPersistFailureMsg)); updateErr != nil {
				log.Printf("cannot persist post-commit error task %d: %s", t.ID, sanitizePersistenceMessage(updateErr.Error()))
				t.markPersistenceLostTerminal(PostCommitPersistFailureMsg)
			}
			return
		}
		if t.wasCanceledByUser() {
			if t.EffectiveDeliveryMode() == "staged" {
				_ = t.persistStageState(db, "canceled", 0, "", "任务已取消")
			}
			if updateErr := t.UpdateStatus(db, "canceled", errors.New("任务已取消")); updateErr != nil {
				log.Printf("cannot persist canceled task %d: %s", t.ID, sanitizePersistenceMessage(updateErr.Error()))
				t.markPersistenceLostTerminal("任务已取消，但状态持久化失败")
			}
			return
		}
		if IsDiskFullError(err) {
			err = SanitizeDiskFullError(t.EffectiveDeliveryMode())
			if t.EffectiveDeliveryMode() == "staged" {
				t.mu.RLock()
				basis := t.StageSizeBasis
				t.mu.RUnlock()
				_ = t.persistStageSpaceStatus(db, "insufficient", basis)
			}
		}
		safeErrMsg := sanitizePersistenceMessage(err.Error())
		if t.EffectiveDeliveryMode() == "staged" {
			_ = t.persistStageState(db, "error", 0, "", safeErrMsg)
		}
		if updateErr := t.UpdateStatus(db, "error", err); updateErr != nil {
			log.Printf("cannot persist failed task %d: %s", t.ID, sanitizePersistenceMessage(updateErr.Error()))
			t.markPersistenceLostTerminal(safeErrMsg)
		}
	}
}

func (t *Task) checkOutputAvailable() error {
	outPath := t.FilePath()
	if _, err := os.Stat(outPath); err == nil {
		return ErrTargetExists
	} else if !os.IsNotExist(err) {
		return err
	}
	if t.IncludeDanmaku && t.DownloadType != "audio" && t.EffectiveOutputExt() == ".mp4" {
		sidecar := t.SidecarDanmakuPath()
		if _, err := os.Stat(sidecar); err == nil {
			return errors.New("目标弹幕文件已经存在，未覆盖已有文件")
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func (t *Task) execute(db *sql.DB, client *bilibili.BiliClient) error {
	if t.MultiTrack != nil && len(t.MultiTrack.Tracks) > 0 {
		return t.executeMultiTrack(db, client)
	}
	if err := t.checkOutputAvailable(); err != nil {
		return err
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

	// Isolate every intermediate file inside a unique owned work directory so cleanup
	// can never remove pre-existing user files sharing a predictable name in t.Folder.
	workDir, err := os.MkdirTemp(t.Folder, fmt.Sprintf(".kamiyadown-work-%d-*", t.ID))
	if err != nil {
		return err
	}
	workToken, regErr := service.RegisterWorkDir(t.ID, workDir)
	if regErr != nil {
		log.Printf("temp artifact ledger register workDir warning (task=%d): %v", t.ID, regErr)
		workToken = ""
	}
	fragments := make([]string, len(media))
	var danmakuASSPath string
	cleanup := func() {
		if workDir != "" {
			if remErr := os.RemoveAll(workDir); remErr != nil && !os.IsNotExist(remErr) {
				log.Printf("temporary workdir cleanup: %v", remErr)
			} else {
				service.UnregisterTempArtifact(workToken)
			}
			workDir = ""
			workToken = ""
		}
	}
	defer cleanup()

	// Always release the download slot before waiting for the merge slot.
	err = func() error {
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

		// Normal tier (threads == 1): download media tracks strictly sequentially (peak source concurrency = 1).
		// Higher tiers: download tracks concurrently sharing ONE per-task connection semaphore.
		var wg sync.WaitGroup
		var errOnce sync.Once
		var firstErr error
		setErr := func(e error) {
			errOnce.Do(func() {
				firstErr = e
				t.cancelExecution()
			})
		}

		if threads == 1 {
			for i, item := range media {
				fragPath := filepath.Join(workDir, item.kind)
				fragments[i] = fragPath
				dlOpts := DownloadOptions{
					Threads:     threads,
					TaskConnSem: taskConnSem,
					TargetPath:  fragPath,
					NoOverwrite: true,
				}
				if dlErr := DownloadMediaWithOptions(client, item.urls, t, item.kind, dlOpts); dlErr != nil {
					setErr(fmt.Errorf("下载%s失败：%w", item.kind, dlErr))
					return firstErr
				}
			}
			if t.IncludeDanmaku && t.DownloadType != "audio" {
				assPath, dmErr := t.prepareDanmakuInDir(client, threads, taskConnSem, workDir)
				if dmErr != nil {
					setErr(dmErr)
					return firstErr
				}
				danmakuASSPath = assPath
			}
			return firstErr
		}

		for i, item := range media {
			idx := i
			it := item
			fragPath := filepath.Join(workDir, it.kind)
			fragments[idx] = fragPath
			wg.Add(1)
			go func() {
				defer wg.Done()
				dlOpts := DownloadOptions{
					Threads:     threads,
					TaskConnSem: taskConnSem,
					TargetPath:  fragPath,
					NoOverwrite: true,
				}
				if dlErr := DownloadMediaWithOptions(client, it.urls, t, it.kind, dlOpts); dlErr != nil {
					setErr(fmt.Errorf("下载%s失败：%w", it.kind, dlErr))
				}
			}()
		}
		if t.IncludeDanmaku && t.DownloadType != "audio" {
			wg.Add(1)
			go func() {
				defer wg.Done()
				assPath, dmErr := t.prepareDanmakuInDir(client, threads, taskConnSem, workDir)
				if dmErr != nil {
					setErr(dmErr)
					return
				}
				danmakuASSPath = assPath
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
	for i, m := range media {
		if m.kind == "video" {
			ordered = append(ordered, fragments[i])
		}
	}
	for i, m := range media {
		if m.kind == "audio" {
			ordered = append(ordered, fragments[i])
		}
	}
	if err := t.MergeMediaWithDanmaku(t.FilePath(), danmakuASSPath, ordered...); err != nil {
		return err
	}
	// MergeMediaWithDanmaku returning nil is the commit point: the output has been atomically
	// published. Do not delete a committed output on a late concurrent cancel.
	cleanup()
	if t.EffectiveDeliveryMode() == "staged" {
		var stagedSize int64
		if info, serr := os.Stat(t.FilePath()); serr == nil {
			stagedSize = info.Size()
		}
		if spErr := t.persistStageSpaceStatus(db, "sufficient", "known"); spErr != nil {
			log.Printf("cannot persist staged space state for task %d: %s", t.ID, sanitizePersistenceMessage(spErr.Error()))
		}
		if uerr := t.persistStageState(db, "ready", stagedSize, "", ""); uerr != nil {
			log.Printf("cannot persist staged ready state for task %d: %s", t.ID, sanitizePersistenceMessage(uerr.Error()))
		}
	}
	if uerr := t.UpdateStatus(db, "done"); uerr != nil {
		return &postCommitStatusError{cause: uerr}
	}
	return nil
}

func (t *Task) prepareDanmaku(client *bilibili.BiliClient) (string, error) {
	return t.prepareDanmakuWithOptions(client, GetDownloadThreads(), nil)
}

func (t *Task) prepareDanmakuWithOptions(client *bilibili.BiliClient, threads int, taskConnSem *util.Semaphore) (string, error) {
	return t.prepareDanmakuInDir(client, threads, taskConnSem, t.Folder)
}

func (t *Task) prepareDanmakuInDir(client *bilibili.BiliClient, threads int, taskConnSem *util.Semaphore, dir string) (string, error) {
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
	// Never use a predictable fixed filename like ID.danmaku.ass that could collide with user files.
	tmpASS, terr := os.CreateTemp(dir, fmt.Sprintf(".kamiyadown-danmaku-%d-*.ass", t.ID))
	if terr != nil {
		t.mu.Lock()
		t.DanmakuStatus = "error:" + terr.Error()
		t.DanmakuCount = 0
		t.mu.Unlock()
		t.reportDanmaku("error", 1, fstats.DoneSegs, fstats.TotalSegs, len(elems), advCount, mode, terr.Error())
		return "", fmt.Errorf("创建临时 ASS 弹幕文件失败：%w", terr)
	}
	assPath := tmpASS.Name()
	_ = tmpASS.Close()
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
