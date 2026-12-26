// Modified by the kamiyadown contributors; derived from iuroc/bilidown v2.1.1 (Apache-2.0 upstream). See source/UPSTREAM-MODIFICATIONS.md.

package router

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"kamiyadown/common"
	"kamiyadown/danmaku"
	"kamiyadown/service"
	"kamiyadown/task"
	"kamiyadown/util"
	"kamiyadown/util/res_error"
)

var (
	mainHTTPServer   *http.Server
	managedMode      bool
	exitProcess      = os.Exit
	shutdownHook     func()
	shutdownHookOnce sync.Once
)

func SetShutdownHook(fn func()) {
	shutdownHook = fn
}

func SetMainServer(srv *http.Server) {
	mainHTTPServer = srv
}

func SetManagedMode(m bool) {
	managedMode = m
}

func API() *http.ServeMux {
	router := http.NewServeMux()
	router.HandleFunc("/getVideoInfo", getVideoInfo)
	router.HandleFunc("/getSeasonInfo", getSeasonInfo)
	router.HandleFunc("/getQRInfo", getQRInfo)
	router.HandleFunc("/getQRStatus", getQRStatus)
	router.HandleFunc("/checkLogin", checkLogin)
	router.HandleFunc("/getPlayInfo", getPlayInfo)
	router.HandleFunc("/createTask", createTask)
	router.HandleFunc("/cancelTask", cancelTask)
	router.HandleFunc("/prioritizeTask", prioritizeTask)
	router.HandleFunc("/holdTask", holdTask)
	router.HandleFunc("/resumeTask", resumeTask)
	router.HandleFunc("/getActiveTask", getActiveTask)
	router.HandleFunc("/getTaskList", getTaskList)
	router.HandleFunc("/showFile", showFile)
	router.HandleFunc("/getFields", getFields)
	router.HandleFunc("/getStartup", getStartup)
	router.HandleFunc("/setStartup", setStartup)
	router.HandleFunc("/saveFields", saveFields)
	router.HandleFunc("/logout", logout)
	router.HandleFunc("/quit", quit)
	router.HandleFunc("/getPopularVideos", getPopularVideos)
	router.HandleFunc("/deleteTask", deleteTask)
	router.HandleFunc("/getRedirectedLocation", getRedirectedLocation)
	router.HandleFunc("/downloadVideo", downloadVideo)
	router.HandleFunc("/downloadDanmaku", downloadDanmaku)
	router.HandleFunc("/getSeasonsArchivesListFirstBvid", getSeasonsArchivesListFirstBvid)
	router.HandleFunc("/getFavList", getFavList)
	router.HandleFunc("/cleanupOrphanTemps", cleanupOrphanTemps)
	router.HandleFunc("/health", apiHealth)
	return router
}

func cleanupOrphanTemps(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		util.Res{Success: false, Message: "不支持的请求方法"}.Write(w)
		return
	}
	ledger := service.GetTempArtifactLedger()
	if ledger == nil {
		util.Res{Success: true, Message: "无可用临时文件台账", Data: service.OrphanCleanupResult{}}.Write(w)
		return
	}
	res, err := ledger.CleanupVerifiedOrphans()
	if err != nil {
		util.Res{Success: false, Message: fmt.Sprintf("清理孤儿临时文件失败：%v", err), Data: res}.Write(w)
		return
	}
	if sum, serr := ledger.InspectOrphans(); serr == nil {
		service.SetRecoveryOrphanSummary(sum.Count, sum.TotalBytes)
	}
	util.Res{Success: true, Message: "已清理可证明归属的孤儿临时文件", Data: res}.Write(w)
}

func apiHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	util.Res{
		Success: true,
		Data: map[string]any{
			"ok":              true,
			"app":             service.AppName,
			"protocolVersion": service.ProtocolVersion,
			"dataDirId":       service.GetDataDirID(),
			"version":         common.VersionTag,
			"author":          common.Author,
			"mode":            service.LocalMode,
			"hostOs":          runtime.GOOS,
			"uptimeSeconds":   int64(time.Since(service.BootTime()).Seconds()),
			"managed":         managedMode,
			"ffmpeg":          util.FFmpegStatus(),
			"recovery":        service.GetRecoveryReport(),
		},
	}.Write(w)
}

func getRedirectedLocation(w http.ResponseWriter, r *http.Request) {
	if r.ParseForm() != nil {
		res_error.Send(w, res_error.ParamError)
		return
	}
	u := r.FormValue("url")
	if !util.IsValidURL(u) {
		res_error.Send(w, res_error.URLFormatError)
		return
	}
	if location, err := util.GetRedirectedLocation(u); err != nil {
		res_error.Send(w, res_error.NoLocationError)
		return
	} else {
		util.Res{Success: true, Message: "获取成功", Data: location}.Write(w)
		return
	}
}

func StopApplication() {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if mainHTTPServer != nil {
		_ = mainHTTPServer.Shutdown(ctx)
	}
	task.Shutdown(ctx)
	util.CloseDatabase()
	service.CloseRollingLogger()
	shutdownHookOnce.Do(func() {
		if shutdownHook != nil {
			shutdownHook()
		}
	})
}

func quit(w http.ResponseWriter, r *http.Request) {
	util.Res{Success: true, Message: "退出成功"}.Write(w)
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
	go func() { StopApplication(); exitProcess(0) }()
}

func getFields(w http.ResponseWriter, r *http.Request) {
	db := util.MustGetDB()
	fields, err := util.GetFields(db, util.FieldUtil{}.AllowSelect()...)
	if err != nil {
		util.Res{Success: false, Message: err.Error()}.Write(w)
		return
	}
	util.Res{Success: true, Data: fields}.Write(w)
}

func saveFields(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		util.Res{Success: false, Message: "不支持的请求方法"}.Write(w)
		return
	}
	defer r.Body.Close()
	var body [][2]string
	err := json.NewDecoder(r.Body).Decode(&body)
	if err != nil {
		util.Res{Success: false, Message: "参数错误"}.Write(w)
		return
	}

	db := util.MustGetDB()
	fu := util.FieldUtil{}

	for _, d := range body {
		if !fu.IsAllowUpdate(d[0]) {
			util.Res{Success: false, Message: fmt.Sprintf("字段 %s 不允许修改", d[0])}.Write(w)
			return
		}
		if d[0] == "download_folder" {
			if strings.TrimSpace(d[1]) == "" {
				util.Res{Message: "请输入下载目录"}.Write(w)
				return
			}
			if info, err := os.Stat(d[1]); os.IsNotExist(err) {
				if err := os.MkdirAll(d[1], os.ModePerm); err != nil {
					util.Res{Success: false, Message: fmt.Sprintf("目录创建失败：%s", d[1])}.Write(w)
					return
				}
			} else if err == nil && !info.IsDir() {
				util.Res{Message: "保存位置必须是文件夹"}.Write(w)
				return
			} else if err != nil {
				util.Res{Success: false, Message: fmt.Sprintf("路径设置失败：%v", err)}.Write(w)
				return
			}
		}
		if d[0] == "ffmpeg_path" {
			val := strings.TrimSpace(d[1])
			if val != "" {
				info, serr := os.Stat(val)
				if serr != nil || info.IsDir() {
					util.Res{Success: false, Message: fmt.Sprintf("指定的 FFmpeg 可执行文件无效：%s", val)}.Write(w)
					return
				}
			}
		}
		if d[0] == "max_concurrent_downloads" {
			val, convErr := strconv.Atoi(d[1])
			if convErr != nil || val < 1 || val > 8 {
				util.Res{Success: false, Message: "同时下载任务数需为 1 至 8 之间的整数"}.Write(w)
				return
			}
		}
		if d[0] == "download_threads" {
			val, convErr := strconv.Atoi(d[1])
			if convErr != nil || val < 1 || val > 16 {
				util.Res{Success: false, Message: "单流并发连接数需为 1 至 16 之间的整数"}.Write(w)
				return
			}
		}
		if d[0] == "danmaku_opacity" {
			val, convErr := strconv.ParseFloat(d[1], 64)
			if convErr != nil || val < 0.1 || val > 1.0 {
				util.Res{Success: false, Message: "弹幕不透明度需在 0.1 至 1.0 之间"}.Write(w)
				return
			}
		}
		if d[0] == "danmaku_area" {
			val, convErr := strconv.ParseFloat(d[1], 64)
			if convErr != nil || val < 0.2 || val > 1.0 {
				util.Res{Success: false, Message: "弹幕显示区域需在 0.2 至 1.0 之间"}.Write(w)
				return
			}
		}
		if d[0] == "danmaku_font_scale" {
			val, convErr := strconv.ParseFloat(d[1], 64)
			if convErr != nil || val < 0.5 || val > 2.5 {
				util.Res{Success: false, Message: "弹幕字号缩放需在 0.5 至 2.5 之间"}.Write(w)
				return
			}
		}
		if d[0] == "danmaku_overlap" {
			if d[1] != "smart" && d[1] != "overlap" {
				util.Res{Success: false, Message: "弹幕防重叠策略无效"}.Write(w)
				return
			}
		}
	}

	err = util.SaveFields(db, body)
	if err != nil {
		util.Res{Success: false, Message: err.Error()}.Write(w)
		return
	}
	danmakuUpdated := false
	for _, d := range body {
		if d[0] == "max_concurrent_downloads" {
			if val, convErr := strconv.Atoi(d[1]); convErr == nil {
				task.SetMaxConcurrentDownloads(val)
			}
		} else if d[0] == "download_threads" {
			if val, convErr := strconv.Atoi(d[1]); convErr == nil {
				task.SetDownloadThreads(val)
			}
		} else if d[0] == "ffmpeg_path" {
			util.SetConfiguredFFmpegPath(strings.TrimSpace(d[1]))
		} else if strings.HasPrefix(d[0], "danmaku_") {
			danmakuUpdated = true
		}
	}
	if danmakuUpdated {
		if allFields, ferr := util.GetFields(db, "danmaku_opacity", "danmaku_area", "danmaku_font_scale", "danmaku_overlap"); ferr == nil {
			danmaku.SetStyleConfig(danmaku.ParseStyleFields(allFields))
		}
	}
	util.Res{Success: true, Message: "保存成功"}.Write(w)
}
