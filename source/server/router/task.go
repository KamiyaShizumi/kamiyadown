package router

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"kamiyadown/task"
	"kamiyadown/util"
)

var retryCreateMu sync.Mutex

func createTask(w http.ResponseWriter, r *http.Request) {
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
		if (item.DownloadType != "video" && !util.IsValidURL(item.Audio)) || (item.DownloadType != "audio" && !util.IsValidURL(item.Video)) {
			util.Res{Message: "媒体下载地址无效"}.Write(w)
			return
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
		prepared = append(prepared, &task.Task{TaskInDB: item})
	}
	db := util.MustGetDB()
	folder, err := util.GetCurrentFolder(db)
	if err != nil {
		util.Res{Message: "下载目录不可用"}.Write(w)
		return
	}
	for _, item := range prepared {
		item.Folder = folder
	}
	if hasRetry {
		retryCreateMu.Lock()
		deduped := make([]*task.Task, 0, len(prepared))
		seenRetryID := make(map[int64]bool, len(prepared))
		seenRetryKey := make(map[string]bool, len(prepared))
		skippedDuplicate := 0
		skippedNonError := 0
		for _, item := range prepared {
			if item.RetryOf > 0 {
				rk := item.RetryKey()
				if seenRetryID[item.RetryOf] || seenRetryKey[rk] {
					skippedDuplicate++
					continue
				}
				check, checkErr := task.CheckRetryAllowed(db, item.TaskInDB)
				if checkErr != nil {
					retryCreateMu.Unlock()
					util.Res{Message: "校验重试任务状态失败"}.Write(w)
					return
				}
				if check == task.RetrySkipNonError {
					skippedNonError++
					continue
				}
				if check == task.RetrySkipDuplicate {
					skippedDuplicate++
					continue
				}
				seenRetryID[item.RetryOf] = true
				seenRetryKey[rk] = true
			}
			deduped = append(deduped, item)
		}
		if len(deduped) == 0 {
			retryCreateMu.Unlock()
			util.Res{
				Success: true,
				Message: "未创建重复任务，所选失败项已在队列中、已重试或非失败状态",
				Data: map[string]int{
					"created":          0,
					"skippedDuplicate": skippedDuplicate,
					"skippedNonError":  skippedNonError,
				},
			}.Write(w)
			return
		}
		if err = task.CreateBatch(db, deduped); err != nil {
			retryCreateMu.Unlock()
			util.Res{Message: "无法保存下载任务"}.Write(w)
			return
		}
		retryCreateMu.Unlock()
		for _, item := range deduped {
			go item.Start()
		}
		util.Res{
			Success: true,
			Message: fmt.Sprintf("已重试 %d 项任务", len(deduped)),
			Data: map[string]int{
				"created":          len(deduped),
				"skippedDuplicate": skippedDuplicate,
				"skippedNonError":  skippedNonError,
			},
		}.Write(w)
		return
	}
	if err = task.CreateBatch(db, prepared); err != nil {
		util.Res{Message: "无法保存下载任务"}.Write(w)
		return
	}
	for _, item := range prepared {
		go item.Start()
	}
	util.Res{Success: true, Message: "创建成功"}.Write(w)
}

func getActiveTask(w http.ResponseWriter, r *http.Request) {
	util.Res{Success: true, Data: task.Snapshots()}.Write(w)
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
	if !task.Cancel(int64(taskID)) {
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
	if _task.Status != "done" && _task.Status != "error" && _task.Status != "canceled" {
		util.Res{Message: "正在处理的任务暂不能删除"}.Write(w)
		return
	}
	filePath := _task.FilePath()
	err = os.Remove(filePath)
	if err != nil && !os.IsNotExist(err) {
		util.Res{Success: false, Message: fmt.Sprintf("文件删除失败 os.Remove: %v", err)}.Write(w)
		return
	}
	_ = os.Remove(_task.SidecarDanmakuPath())

	err = task.DeleteTask(db, taskID)
	if err != nil {
		util.Res{Success: false, Message: fmt.Sprintf("task.DeleteTask: %v", err)}.Write(w)
		return
	}
	task.Forget(int64(taskID))
	util.Res{Success: true, Message: "删除成功"}.Write(w)
}
