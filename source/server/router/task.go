// Modified by the kamiyadown contributors; derived from iuroc/bilidown v2.1.1 (Apache-2.0 upstream). See source/UPSTREAM-MODIFICATIONS.md.

package router

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"kamiyadown/lan"
	"kamiyadown/task"
	"kamiyadown/util"
)

var retryCreateMu sync.Mutex

func createTask(w http.ResponseWriter, r *http.Request) {
	createTaskWithOwner(w, r, "", false)
}

func createTaskWithOwner(w http.ResponseWriter, r *http.Request, ownerSession string, fromLAN bool) {
	if r.Method != http.MethodPost {
		util.Res{Message: "不支持的请求方法"}.Write(w)
		return
	}
	defer r.Body.Close()
	var body []task.TaskInDB
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024*1024))
	if err := decoder.Decode(&body); err != nil || len(body) == 0 || len(body) > 200 {
		util.Res{Message: "请提交 1 至 200 项有效下载任务"}.Write(w)
		return
	}
	if decoder.Decode(&struct{}{}) != io.EOF {
		util.Res{Message: "参数错误"}.Write(w)
		return
	}
	prepared := make([]*task.Task, 0, len(body))
	hasRetry := false
	// Validate the complete batch before creating any rows or launching work.
	for _, item := range body {
		if item.DownloadType == "" {
			item.DownloadType = "merge"
		}
		if item.Epid < 0 || item.RetryOf < 0 {
			util.Res{Message: "剧集或重试参数错误"}.Write(w)
			return
		}
		if item.RetryOf > 0 {
			hasRetry = true
		}
		if !util.CheckBvidFormat(item.Bvid) || item.Cid <= 0 || item.Duration < 0 || !util.IsValidFormatCode(item.Format) {
			util.Res{Message: "视频编号、分集或画质参数错误"}.Write(w)
			return
		}
		if item.DownloadType != "audio" && item.DownloadType != "video" && item.DownloadType != "merge" {
			util.Res{Message: "下载方式无效"}.Write(w)
			return
		}
		if item.DownloadType == "audio" {
			item.IncludeDanmaku = false
		}
		if strings.TrimSpace(item.Title) == "" || item.Owner == "" || !util.IsValidURL(item.Cover) {
			util.Res{Message: "视频标题、发布者或封面参数错误"}.Write(w)
			return
		}
		if item.MultiTrack != nil && len(item.MultiTrack.Tracks) > 0 {
			if strings.ToLower(item.OutputExt) != ".mkv" {
				util.Res{Message: "多轨封装仅支持 MKV 容器（MP4/FLAC 不支持多轨模式）"}.Write(w)
				return
			}
			if strings.ToLower(strings.TrimSpace(item.DeliveryMode)) == "direct" {
				util.Res{Message: "直传模式暂不支持多轨 MKV 封装，请改选主机暂存或本机保存"}.Write(w)
				return
			}
			if len(item.MultiTrack.Tracks) > 16 {
				util.Res{Message: "多轨 MKV 单任务最多支持 16 条轨道"}.Write(w)
				return
			}
			seenTrack := map[string]bool{}
			dedupTracks := make([]task.TrackSpec, 0, len(item.MultiTrack.Tracks))
			var firstVideo, firstAudio, defVideo, defAudio string
			hasMedia := false
			for _, tr := range item.MultiTrack.Tracks {
				tr.Kind = strings.ToLower(strings.TrimSpace(tr.Kind))
				tr.URL = strings.TrimSpace(tr.URL)
				if tr.Kind != "video" && tr.Kind != "audio" && tr.Kind != "subtitle" {
					util.Res{Message: "多轨轨道类型无效"}.Write(w)
					return
				}
				if !util.IsValidURL(tr.URL) {
					util.Res{Message: "多轨轨道地址无效"}.Write(w)
					return
				}
				if fromLAN && !lan.IsAllowedLANMediaURL(tr.URL) {
					util.Res{Message: "局域网工作台仅允许拉取受支持的轨道地址"}.Write(w)
					return
				}
				for _, bu := range tr.BackupURLs {
					if !util.IsValidURL(bu) {
						util.Res{Message: "多轨备用地址无效"}.Write(w)
						return
					}
					if fromLAN && !lan.IsAllowedLANMediaURL(bu) {
						util.Res{Message: "局域网工作台仅允许受支持的轨道备用地址"}.Write(w)
						return
					}
				}
				dedupKey := tr.Kind + "|" + tr.URL
				if seenTrack[dedupKey] {
					continue
				}
				seenTrack[dedupKey] = true
				dedupTracks = append(dedupTracks, tr)
				if tr.Kind == "video" {
					hasMedia = true
					if firstVideo == "" {
						firstVideo = tr.URL
					}
					if tr.Default && defVideo == "" {
						defVideo = tr.URL
					}
				} else if tr.Kind == "audio" {
					hasMedia = true
					if firstAudio == "" {
						firstAudio = tr.URL
					}
					if tr.Default && defAudio == "" {
						defAudio = tr.URL
					}
				}
			}
			if !hasMedia {
				util.Res{Message: "多轨 MKV 至少需要选择 1 条视频或音频轨"}.Write(w)
				return
			}
			item.MultiTrack.Tracks = dedupTracks
			if defVideo != "" {
				item.Video = defVideo
			} else if firstVideo != "" {
				item.Video = firstVideo
			}
			if defAudio != "" {
				item.Audio = defAudio
			} else if firstAudio != "" {
				item.Audio = firstAudio
			}
			if item.Video != "" && item.Audio != "" {
				item.DownloadType = "merge"
			} else if item.Video != "" {
				item.DownloadType = "video"
			} else {
				item.DownloadType = "audio"
			}
		} else {
			if (item.DownloadType != "video" && !util.IsValidURL(item.Audio)) || (item.DownloadType != "audio" && !util.IsValidURL(item.Video)) {
				util.Res{Message: "媒体下载地址无效"}.Write(w)
				return
			}
		}
		if fromLAN {
			if (item.DownloadType != "video" && !lan.IsAllowedLANMediaURL(item.Audio)) || (item.DownloadType != "audio" && !lan.IsAllowedLANMediaURL(item.Video)) {
				util.Res{Message: "局域网工作台仅允许拉取受支持的媒体源地址"}.Write(w)
				return
			}
			for _, u := range item.AudioBackupURLs {
				if !lan.IsAllowedLANMediaURL(u) {
					util.Res{Message: "局域网工作台仅允许受支持的音频备用地址"}.Write(w)
					return
				}
			}
			for _, u := range item.VideoBackupURLs {
				if !lan.IsAllowedLANMediaURL(u) {
					util.Res{Message: "局域网工作台仅允许受支持的视频备用地址"}.Write(w)
					return
				}
			}
		}
		switch strings.ToLower(item.OutputExt) {
		case "", ".mp4", ".mkv", ".m4a", ".flac":
		default:
			util.Res{Message: "输出封装格式无效"}.Write(w)
			return
		}
		for _, u := range item.AudioBackupURLs {
			if !util.IsValidURL(u) {
				util.Res{Message: "音频备用地址无效"}.Write(w)
				return
			}
		}
		for _, u := range item.VideoBackupURLs {
			if !util.IsValidURL(u) {
				util.Res{Message: "视频备用地址无效"}.Write(w)
				return
			}
		}
		item.Title = util.FilterFileName(item.Title)
		item.Status = "waiting"
		item.OwnerSession = ownerSession
		modeStr := strings.ToLower(strings.TrimSpace(item.DeliveryMode))
		if fromLAN && modeStr == "" {
			modeStr = "staged"
		}
		switch modeStr {
		case "", "local":
			item.DeliveryMode = "local"
		case "direct":
			item.DeliveryMode = "direct"
			if !lan.GlobalManager.IsRunning() {
				util.Res{Message: "请先在「设置 → 局域网托管」中启用局域网托管并选择私网地址"}.Write(w)
				return
			}
			if verr := lan.ValidateDirectMode(item.DownloadType, item.OutputExt, item.IncludeDanmaku); verr != nil {
				util.Res{Message: verr.Error()}.Write(w)
				return
			}
			if berr := lan.ValidateDirectBufferTier(item.DirectBufferTier); berr != nil {
				util.Res{Message: berr.Error()}.Write(w)
				return
			}
			item.DirectBufferTier = string(lan.NormalizeDirectBufferTier(item.DirectBufferTier))
			cfg := lan.GlobalManager.Config()
			item.StageStatus = "awaiting_claim"
			item.StageExpiresAt = time.Now().UTC().Add(time.Duration(cfg.ClaimTTLMinutes) * time.Minute).Format(time.RFC3339)
		case "staged", "lan":
			item.DeliveryMode = "staged"
			if !lan.GlobalManager.IsRunning() {
				util.Res{Message: "请先在「设置 → 局域网托管」中启用局域网托管并选择私网地址"}.Write(w)
				return
			}
			cfg := lan.GlobalManager.Config()
			item.StageStatus = "staging"
			item.StageExpiresAt = time.Now().UTC().Add(time.Duration(cfg.StageTTLHours) * time.Hour).Format(time.RFC3339)
		default:
			util.Res{Message: "交付方式无效"}.Write(w)
			return
		}
		prepared = append(prepared, &task.Task{TaskInDB: item})
	}
	db := util.MustGetDB()
	folder, err := util.GetCurrentFolder(db)
	if err != nil {
		util.Res{Message: "下载目录不可用"}.Write(w)
		return
	}
	hasStaged := false
	for _, item := range prepared {
		if item.DeliveryMode == "staged" {
			hasStaged = true
			item.Folder = lan.StageDir(folder)
		} else {
			item.Folder = folder
		}
	}
	if hasStaged {
		if merr := os.MkdirAll(lan.StageDir(folder), 0755); merr != nil {
			util.Res{Message: "无法创建主机暂存目录"}.Write(w)
			return
		}
	}
	reserveStagedTasks := func(items []*task.Task) (uint64, []*task.Task, *lan.StagingSpaceAssessment, bool) {
		var stagedTasks []*task.Task
		var stagedItems []lan.StagingSpaceItem
		for _, item := range items {
			if item.DeliveryMode != "staged" {
				continue
			}
			knownB, estB := lan.EstimateTaskMediaBytes(item.TaskInDB)
			stagedTasks = append(stagedTasks, item)
			stagedItems = append(stagedItems, lan.StagingSpaceItem{
				KnownBytes:     knownB,
				EstimatedBytes: estB,
				DownloadType:   item.DownloadType,
				OutputExt:      item.OutputExt,
				IncludeDanmaku: item.IncludeDanmaku,
			})
		}
		if len(stagedTasks) == 0 {
			return 0, nil, nil, true
		}
		cfg := lan.GlobalManager.Config()
		tok, perItemPeak, perItemBasis, assessment, ok := lan.GlobalStagingReservations.TryReserveBatch(folder, cfg.StageMaxMB, stagedItems)
		if !ok {
			return 0, nil, &assessment, false
		}
		for i, item := range stagedTasks {
			item.StageSpaceStatus = assessment.Status
			item.StageSizeBasis = perItemBasis[i]
			item.StageRequiredBytes = perItemPeak[i]
		}
		return tok, stagedTasks, &assessment, true
	}
	type taskCreateReceipt struct {
		ID           int64  `json:"id"`
		Bvid         string `json:"bvid"`
		Cid          int    `json:"cid"`
		Title        string `json:"title,omitempty"`
		Status       string `json:"status"`
		StageStatus  string `json:"stageStatus,omitempty"`
		DeliveryMode string `json:"deliveryMode,omitempty"`
		RetryOf      int64  `json:"retryOf,omitempty"`
		Reused       bool   `json:"reused,omitempty"`
	}
	if hasRetry {
		type retryItemResult struct {
			RetryOf           int64  `json:"retryOf"`
			Outcome           string `json:"outcome"`
			TargetTaskID      int64  `json:"targetTaskId,omitempty"`
			TargetStatus      string `json:"targetStatus,omitempty"`
			TargetStageStatus string `json:"targetStageStatus,omitempty"`
		}
		buildRetryReceipts := func(created []*task.Task, results []retryItemResult) ([]int64, []taskCreateReceipt) {
			seen := make(map[int64]bool, len(created)+len(results))
			ids := make([]int64, 0, len(created)+len(results))
			recs := make([]taskCreateReceipt, 0, len(created)+len(results))
			for _, item := range created {
				if item.ID <= 0 || seen[item.ID] {
					continue
				}
				seen[item.ID] = true
				ids = append(ids, item.ID)
				recs = append(recs, taskCreateReceipt{
					ID:           item.ID,
					Bvid:         item.Bvid,
					Cid:          item.Cid,
					Title:        item.Title,
					Status:       string(item.Status),
					StageStatus:  item.StageStatus,
					DeliveryMode: item.DeliveryMode,
					RetryOf:      item.RetryOf,
					Reused:       false,
				})
			}
			for _, rr := range results {
				if rr.TargetTaskID <= 0 || seen[rr.TargetTaskID] {
					continue
				}
				seen[rr.TargetTaskID] = true
				ids = append(ids, rr.TargetTaskID)
				recs = append(recs, taskCreateReceipt{
					ID:          rr.TargetTaskID,
					Status:      rr.TargetStatus,
					StageStatus: rr.TargetStageStatus,
					RetryOf:     rr.RetryOf,
					Reused:      true,
				})
			}
			return ids, recs
		}
		retryCreateMu.Lock()
		deduped := make([]*task.Task, 0, len(prepared))
		seenRetryID := make(map[int64]bool, len(prepared))
		seenRetryKey := make(map[string]bool, len(prepared))
		retryResults := make([]retryItemResult, 0, len(prepared))
		skippedDuplicate := 0
		skippedNonError := 0
		for _, item := range prepared {
			if item.RetryOf > 0 {
				rk := item.RetryKey()
				if seenRetryID[item.RetryOf] || seenRetryKey[rk] {
					skippedDuplicate++
					retryResults = append(retryResults, retryItemResult{
						RetryOf: item.RetryOf,
						Outcome: "existing_retry",
					})
					continue
				}
				detail, checkErr := task.CheckRetryDetail(db, item.TaskInDB, ownerSession, fromLAN)
				if checkErr != nil {
					retryCreateMu.Unlock()
					util.Res{Message: "校验重试任务状态失败"}.Write(w)
					return
				}
				if detail.Result == task.RetrySkipNonError {
					skippedNonError++
					retryResults = append(retryResults, retryItemResult{
						RetryOf:           item.RetryOf,
						Outcome:           detail.Reason,
						TargetTaskID:      detail.TargetTaskID,
						TargetStatus:      detail.TargetStatus,
						TargetStageStatus: detail.TargetStageStatus,
					})
					continue
				}
				if detail.Result == task.RetrySkipDuplicate {
					skippedDuplicate++
					retryResults = append(retryResults, retryItemResult{
						RetryOf:           item.RetryOf,
						Outcome:           detail.Reason,
						TargetTaskID:      detail.TargetTaskID,
						TargetStatus:      detail.TargetStatus,
						TargetStageStatus: detail.TargetStageStatus,
					})
					continue
				}
				seenRetryID[item.RetryOf] = true
				seenRetryKey[rk] = true
			}
			deduped = append(deduped, item)
		}
		if len(deduped) == 0 {
			retryCreateMu.Unlock()
			taskIDs, receipts := buildRetryReceipts(nil, retryResults)
			util.Res{
				Success: true,
				Message: "未创建重复任务，所选失败项已在队列中、已重试或非失败状态",
				Data: map[string]any{
					"created":          0,
					"skippedDuplicate": skippedDuplicate,
					"skippedNonError":  skippedNonError,
					"retryResults":     retryResults,
					"taskIds":          taskIDs,
					"tasks":            receipts,
				},
			}.Write(w)
			return
		}
		batchTok, stagedTasks, assessment, reservedOK := reserveStagedTasks(deduped)
		if !reservedOK {
			retryCreateMu.Unlock()
			msg := assessment.Summary
			if assessment.NextStep != "" {
				msg += assessment.NextStep
			}
			util.Res{Message: msg, Data: map[string]any{"space": assessment}}.Write(w)
			return
		}
		if err = task.CreateBatch(db, deduped); err != nil {
			lan.GlobalStagingReservations.CancelBatch(batchTok)
			retryCreateMu.Unlock()
			util.Res{Message: "无法保存下载任务"}.Write(w)
			return
		}
		if batchTok != 0 {
			ids := make([]int64, len(stagedTasks))
			for i, st := range stagedTasks {
				ids[i] = st.ID
			}
			lan.GlobalStagingReservations.CommitBatch(batchTok, ids)
		}
		for _, item := range deduped {
			if item.RetryOf > 0 {
				retryResults = append(retryResults, retryItemResult{
					RetryOf:           item.RetryOf,
					Outcome:           "created",
					TargetTaskID:      item.ID,
					TargetStatus:      string(item.Status),
					TargetStageStatus: item.StageStatus,
				})
			}
		}
		retryCreateMu.Unlock()
		claims := startPreparedTasks(db, deduped)
		taskIDs, receipts := buildRetryReceipts(deduped, retryResults)
		respData := map[string]any{
			"created":          len(deduped),
			"skippedDuplicate": skippedDuplicate,
			"skippedNonError":  skippedNonError,
			"retryResults":     retryResults,
			"taskIds":          taskIDs,
			"tasks":            receipts,
		}
		if len(claims) > 0 {
			respData["claims"] = claims
		}
		util.Res{
			Success: true,
			Message: fmt.Sprintf("已重试 %d 项任务", len(deduped)),
			Data:    respData,
		}.Write(w)
		return
	}
	batchTok, stagedTasks, assessment, reservedOK := reserveStagedTasks(prepared)
	if !reservedOK {
		msg := assessment.Summary
		if assessment.NextStep != "" {
			msg += assessment.NextStep
		}
		util.Res{Message: msg, Data: map[string]any{"space": assessment}}.Write(w)
		return
	}
	if err = task.CreateBatch(db, prepared); err != nil {
		lan.GlobalStagingReservations.CancelBatch(batchTok)
		util.Res{Message: "无法保存下载任务"}.Write(w)
		return
	}
	if batchTok != 0 {
		ids := make([]int64, len(stagedTasks))
		for i, st := range stagedTasks {
			ids[i] = st.ID
		}
		lan.GlobalStagingReservations.CommitBatch(batchTok, ids)
	}
	claims := startPreparedTasks(db, prepared)
	taskIDs := make([]int64, 0, len(prepared))
	receipts := make([]taskCreateReceipt, 0, len(prepared))
	for _, item := range prepared {
		taskIDs = append(taskIDs, item.ID)
		receipts = append(receipts, taskCreateReceipt{
			ID:           item.ID,
			Bvid:         item.Bvid,
			Cid:          item.Cid,
			Title:        item.Title,
			Status:       string(item.Status),
			StageStatus:  item.StageStatus,
			DeliveryMode: item.DeliveryMode,
			RetryOf:      item.RetryOf,
		})
	}
	respData := map[string]any{
		"taskIds": taskIDs,
		"tasks":   receipts,
	}
	if len(claims) > 0 {
		respData["claims"] = claims
	}
	util.Res{Success: true, Message: "创建成功", Data: respData}.Write(w)
}

func startPreparedTasks(db *sql.DB, items []*task.Task) []*lan.Claim {
	var claims []*lan.Claim
	cfg := lan.GlobalManager.Config()
	baseURL := lan.GlobalManager.ClaimBaseURL()
	for _, item := range items {
		if item.DeliveryMode == "direct" {
			srcURL := item.Audio
			backups := item.AudioBackupURLs
			ext := item.EffectiveOutputExt()
			contentType := "audio/mp4"
			if ext == ".flac" {
				contentType = "audio/flac"
			}
			if item.DownloadType == "video" || item.DownloadType == "merge" {
				srcURL = item.Video
				backups = item.VideoBackupURLs
				if ext == ".mkv" {
					contentType = "video/x-matroska"
				} else {
					contentType = "video/mp4"
				}
			}
			lan.GlobalManager.RegisterDirectSource(item.ID, lan.DirectSource{
				PrimaryURL:      srcURL,
				BackupURLs:      backups,
				VideoURL:        item.Video,
				VideoBackupURLs: item.VideoBackupURLs,
				AudioURL:        item.Audio,
				AudioBackupURLs: item.AudioBackupURLs,
				DownloadType:    item.DownloadType,
				OutputExt:       ext,
				IncludeDanmaku:  item.IncludeDanmaku,
				Bvid:            item.Bvid,
				Cid:             item.Cid,
				Duration:        item.Duration,
				VideoWidth:      item.VideoWidth,
				VideoHeight:     item.VideoHeight,
				Owner:           item.Owner,
				Filename:        item.Title + ext,
				ContentType:     contentType,
				BufferTier:      lan.NormalizeDirectBufferTier(item.DirectBufferTier),
				RegisteredAt:    time.Now().UTC(),
			})
			if c, cerr := lan.CreateClaim(db, &item.TaskInDB, cfg.ClaimTTLMinutes, baseURL); cerr == nil {
				claims = append(claims, c)
			}
			continue
		}
		if item.DeliveryMode == "staged" {
			lan.GlobalManager.InvalidateStagingCache()
		}
		go item.Start()
	}
	return claims
}

func getActiveTask(w http.ResponseWriter, r *http.Request) {
	snaps := task.Snapshots()
	task.ApplySnapshotQueuePositions(snaps)
	util.Res{Success: true, Data: snaps}.Write(w)
}

func prioritizeTask(w http.ResponseWriter, r *http.Request) {
	prioritizeTaskWithOwner(w, r, "", false)
}

func prioritizeTaskWithOwner(w http.ResponseWriter, r *http.Request, ownerSession string, restrictOwner bool) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		util.Res{Success: false, Message: "不支持的请求方法"}.Write(w)
		return
	}
	taskIDStr := strings.TrimSpace(r.FormValue("id"))
	taskID, err := strconv.Atoi(taskIDStr)
	if taskIDStr == "" || err != nil || taskID <= 0 {
		defer r.Body.Close()
		var body struct {
			ID int `json:"id"`
		}
		if derr := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); derr == nil && body.ID > 0 {
			taskID = body.ID
			err = nil
		}
	}
	if err != nil || taskID <= 0 {
		util.Res{Success: false, Message: "请提供有效的任务编号"}.Write(w)
		return
	}
	res, perr := task.Prioritize(util.MustGetDB(), int64(taskID), ownerSession, restrictOwner)
	if perr != nil {
		if errors.Is(perr, task.ErrTaskForbidden) {
			w.WriteHeader(http.StatusForbidden)
		}
		util.Res{Success: false, Message: perr.Error()}.Write(w)
		return
	}
	msg := "已设为下一项优先执行"
	if res.AlreadyFirst {
		msg = "该任务已是下一项优先"
	}
	util.Res{Success: true, Message: msg, Data: res}.Write(w)
}

func parseTaskIDFromRequest(w http.ResponseWriter, r *http.Request) (int, bool) {
	taskIDStr := strings.TrimSpace(r.FormValue("id"))
	taskID, err := strconv.Atoi(taskIDStr)
	if taskIDStr == "" || err != nil || taskID <= 0 {
		defer r.Body.Close()
		var body struct {
			ID int `json:"id"`
		}
		if derr := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); derr == nil && body.ID > 0 {
			taskID = body.ID
			err = nil
		}
	}
	if err != nil || taskID <= 0 {
		util.Res{Success: false, Message: "请提供有效的任务编号"}.Write(w)
		return 0, false
	}
	return taskID, true
}

func holdTask(w http.ResponseWriter, r *http.Request) {
	holdTaskWithOwner(w, r, "", false)
}

func holdTaskWithOwner(w http.ResponseWriter, r *http.Request, ownerSession string, restrictOwner bool) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		util.Res{Success: false, Message: "不支持的请求方法"}.Write(w)
		return
	}
	taskID, ok := parseTaskIDFromRequest(w, r)
	if !ok {
		return
	}
	res, herr := task.Hold(int64(taskID), ownerSession, restrictOwner)
	if herr != nil {
		if errors.Is(herr, task.ErrTaskForbidden) {
			w.WriteHeader(http.StatusForbidden)
		}
		util.Res{Success: false, Message: herr.Error()}.Write(w)
		return
	}
	msg := "已暂缓排队，不占用下载槽"
	if res.AlreadyInState {
		msg = "该任务已处于暂缓状态"
	}
	util.Res{Success: true, Message: msg, Data: res}.Write(w)
}

func resumeTask(w http.ResponseWriter, r *http.Request) {
	resumeTaskWithOwner(w, r, "", false)
}

func resumeTaskWithOwner(w http.ResponseWriter, r *http.Request, ownerSession string, restrictOwner bool) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		util.Res{Success: false, Message: "不支持的请求方法"}.Write(w)
		return
	}
	taskID, ok := parseTaskIDFromRequest(w, r)
	if !ok {
		return
	}
	res, rerr := task.Resume(int64(taskID), ownerSession, restrictOwner)
	if rerr != nil {
		if errors.Is(rerr, task.ErrTaskForbidden) {
			w.WriteHeader(http.StatusForbidden)
		}
		util.Res{Success: false, Message: rerr.Error()}.Write(w)
		return
	}
	msg := "已恢复排队"
	if res.AlreadyInState {
		msg = "该任务已在排队中"
	}
	util.Res{Success: true, Message: msg, Data: res}.Write(w)
}

func cancelTask(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		util.Res{Success: false, Message: "不支持的请求方法"}.Write(w)
		return
	}
	taskID, err := strconv.Atoi(r.FormValue("id"))
	if err != nil || taskID <= 0 {
		util.Res{Success: false, Message: "参数错误"}.Write(w)
		return
	}
	lan.GlobalManager.CancelStreamsByTask(int64(taskID))
	if !task.Cancel(int64(taskID)) {
		if lan.GlobalManager.CancelDirectTask(util.MustGetDB(), int64(taskID)) {
			util.Res{Success: true, Message: "已取消直传任务并撤销领取码"}.Write(w)
			return
		}
		util.Res{Success: false, Message: "任务已完成或无法取消"}.Write(w)
		return
	}
	util.Res{Success: true, Message: "已请求取消任务"}.Write(w)
}

func getTaskList(w http.ResponseWriter, r *http.Request) {
	err := r.ParseForm()
	if err != nil {
		util.Res{Success: false, Message: "参数错误"}.Write(w)
		return
	}
	db := util.MustGetDB()
	page, err := strconv.Atoi(r.FormValue("page"))
	if err != nil {
		page = 0
	}
	pageSize, err := strconv.Atoi(r.FormValue("pageSize"))
	if err != nil {
		pageSize = 360
	}
	if page < 0 {
		page = 0
	}
	if pageSize < 1 {
		pageSize = 60
	}
	if pageSize > 200 {
		pageSize = 200
	}
	tasks, err := task.GetTaskList(db, page, pageSize)
	if err != nil {
		util.Res{Success: false, Message: err.Error()}.Write(w)
		return
	}
	task.ApplyQueuePositions(tasks)
	task.ApplyRetryFollowups(db, tasks, "", false)
	task.ApplyThrottleOutcomes(tasks)
	util.Res{Success: true, Message: "获取成功", Data: tasks}.Write(w)
}

// showFile 调用 Explorer 查看文件位置
func showFile(w http.ResponseWriter, r *http.Request) {
	record, err := completedTask(r)
	if err != nil {
		util.Res{Message: err.Error()}.Write(w)
		return
	}
	filePath, err := checkedMediaPath(record)
	if err != nil {
		util.Res{Message: "下载文件不存在或路径无效"}.Write(w)
		return
	}

	var cmd *exec.Cmd

	// 根据操作系统选择命令
	switch runtime.GOOS {
	case "windows":
		// Windows 使用 explorer
		cmd = exec.Command("explorer", "/select,", filePath)
	case "darwin":
		// macOS 使用 open
		cmd = exec.Command("open", "-R", filePath)
	case "linux":
		// Linux 使用 xdg-open
		cmd = exec.Command("xdg-open", filePath)
	default:
		util.Res{Success: false, Message: "不支持的操作系统"}.Write(w)
		return
	}
	err = cmd.Start()
	if err != nil {
		util.Res{Success: false, Message: err.Error()}.Write(w)
		return
	}
	cmd.Process.Release()
	util.Res{Success: true, Message: "操作成功"}.Write(w)
}

func deleteTask(w http.ResponseWriter, r *http.Request) {
	taskIDStr := r.FormValue("id")
	taskID, err := strconv.Atoi(taskIDStr)
	if err != nil {
		util.Res{Success: false, Message: "参数错误"}.Write(w)
		return
	}
	db := util.MustGetDB()

	_task, err := task.GetTask(db, taskID)
	if err == sql.ErrNoRows {
		util.Res{Success: true, Message: "数据库中没有该条记录，所以本次操作被忽略，可以算作成功。"}.Write(w)
		return
	}
	if err != nil {
		util.Res{Success: false, Message: fmt.Sprintf("task.GetTask: %v", err)}.Write(w)
		return
	}
	if _task.Status != "done" && _task.Status != "error" && _task.Status != "canceled" && _task.StageStatus != "awaiting_claim" {
		util.Res{Message: "正在处理的任务暂不能删除"}.Write(w)
		return
	}
	lan.GlobalManager.CancelStreamsByTask(int64(taskID))
	lan.GlobalManager.RemoveDirectSource(int64(taskID))
	_, _ = db.Exec(`UPDATE lan_claim SET status = 'revoked', download_token = '' WHERE task_id = ? AND status IN ('active', 'confirmed')`, taskID)
	_ = lan.DeleteTaskRecovery(db, int64(taskID))
	filePath := _task.FilePath()
	err = os.Remove(filePath)
	if err != nil && !os.IsNotExist(err) {
		util.Res{Success: false, Message: fmt.Sprintf("文件删除失败 os.Remove: %v", err)}.Write(w)
		return
	}
	_ = os.Remove(_task.SidecarDanmakuPath())
	if _task.EffectiveDeliveryMode() == "staged" {
		lan.GlobalStagingReservations.Release(int64(taskID))
		lan.GlobalManager.InvalidateStagingCache()
	}

	err = task.DeleteTask(db, taskID)
	if err != nil {
		util.Res{Success: false, Message: fmt.Sprintf("task.DeleteTask: %v", err)}.Write(w)
		return
	}
	task.Forget(int64(taskID))
	util.Res{Success: true, Message: "删除成功"}.Write(w)
}
