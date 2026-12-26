// Modified by the kamiyadown contributors; derived from iuroc/bilidown v2.1.1 (Apache-2.0 upstream). See source/UPSTREAM-MODIFICATIONS.md.

package router

import (
	"kamiyadown/bilibili"
	"kamiyadown/task"
	"kamiyadown/util"
	"kamiyadown/util/res_error"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// getVideoInfo 通过 BV 号获取视频信息
func getVideoInfo(w http.ResponseWriter, r *http.Request) {
	if r.ParseForm() != nil {
		res_error.Send(w, res_error.ParamError)
		return
	}
	bvid := r.FormValue("bvid")
	if !util.CheckBvidFormat(bvid) {
		res_error.Send(w, res_error.BvidFormatError)
		return
	}
	db := util.MustGetDB()
	isPublic := r.FormValue("public") == "1"
	sessdata := ""
	if !isPublic {
		var err error
		sessdata, err = bilibili.GetSessdata(db)
		if err != nil || sessdata == "" {
			res_error.Send(w, res_error.NotLogin)
			return
		}
	}
	client := bilibili.BiliClient{SESSDATA: sessdata, PublicOnly: isPublic, Context: r.Context()}
	videoInfo, err := client.GetVideoInfo(bvid)
	if err != nil {
		util.Res{Success: false, Message: err.Error()}.Write(w)
		return
	}
	util.Res{Success: true, Message: "获取成功", Data: videoInfo}.Write(w)
}

// getSeasonInfo 通过 EP 号或 SS 号获取视频信息
func getSeasonInfo(w http.ResponseWriter, r *http.Request) {
	if r.ParseForm() != nil {
		util.Res{Success: false, Message: "参数错误"}.Write(w)
		return
	}
	var epid int
	epid, err := strconv.Atoi(r.FormValue("epid"))
	if r.FormValue("epid") != "" && err != nil {
		util.Res{Success: false, Message: "epid 格式错误"}.Write(w)
		return
	}
	var ssid int
	if epid == 0 {
		ssid, err = strconv.Atoi(r.FormValue("ssid"))
		if r.FormValue("ssid") != "" && err != nil {
			util.Res{Success: false, Message: "ssid 格式错误"}.Write(w)
			return
		}
	}
	db := util.MustGetDB()
	sessdata, err := bilibili.GetSessdata(db)
	if err != nil || sessdata == "" {
		res_error.Send(w, res_error.NotLogin)
		return
	}

	client := bilibili.BiliClient{SESSDATA: sessdata, Context: r.Context()}
	seasonInfo, err := client.GetSeasonInfo(epid, ssid)
	if err != nil {
		util.Res{Success: false, Message: err.Error()}.Write(w)
		return
	}
	util.Res{Success: true, Message: "获取成功", Data: seasonInfo}.Write(w)
}

// getPlayInfo 通过 BVID 和 CID 获取视频播放信息
func getPlayInfo(w http.ResponseWriter, r *http.Request) {
	if r.ParseForm() != nil {
		util.Res{Success: false, Message: "参数错误"}.Write(w)
		return
	}

	bvid := r.FormValue("bvid")
	if !util.CheckBvidFormat(bvid) {
		util.Res{Success: false, Message: "bvid 格式错误"}.Write(w)
		return
	}
	cid, err := strconv.Atoi(r.FormValue("cid"))
	if err != nil {
		util.Res{Success: false, Message: "cid 格式错误"}.Write(w)
		return
	}
	epid := 0
	if rawEpid := r.FormValue("epid"); rawEpid != "" {
		epid, err = strconv.Atoi(rawEpid)
		if err != nil || epid < 0 {
			util.Res{Success: false, Message: "epid 格式错误"}.Write(w)
			return
		}
	}
	db := util.MustGetDB()
	isPublic := r.FormValue("public") == "1"
	sessdata := ""
	if !isPublic {
		sessdata, err = bilibili.GetSessdata(db)
		if err != nil || sessdata == "" {
			res_error.Send(w, res_error.NotLogin)
			return
		}
	}
	client := bilibili.BiliClient{SESSDATA: sessdata, PublicOnly: isPublic, Context: r.Context()}
	playInfo, err := client.GetPlayInfoWithOptions(db, bvid, cid, epid)
	if err != nil {
		util.Res{Success: false, Message: fmt.Sprintf("client.GetPlayInfo: %v", err)}.Write(w)
		return
	}
	util.Res{Success: true, Message: "获取成功", Data: playInfo}.Write(w)
}

func getPopularVideos(w http.ResponseWriter, r *http.Request) {
	db := util.MustGetDB()
	sessdata, err := bilibili.GetSessdata(db)
	if err != nil || sessdata == "" {
		res_error.Send(w, res_error.NotLogin)
		return
	}

	client := bilibili.BiliClient{SESSDATA: sessdata, Context: r.Context()}
	videos, err := client.GetPopularVideos()
	if err != nil {
		util.Res{Success: false, Message: err.Error()}.Write(w)
		return
	}
	bvidList := make([]string, 0)
	for _, v := range videos {
		bvidList = append(bvidList, v.Bvid)
	}
	util.Res{Success: true, Message: "获取成功", Data: bvidList}.Write(w)
}

func completedTask(r *http.Request) (*task.TaskInDB, error) {
	id, err := strconv.Atoi(r.URL.Query().Get("id"))
	if err != nil || id <= 0 {
		return nil, fmt.Errorf("请提供有效的下载记录编号")
	}
	record, err := task.GetTask(util.MustGetDB(), id)
	if err != nil || record.Status != "done" {
		return nil, fmt.Errorf("下载记录不存在或尚未完成")
	}
	return record, nil
}
func checkedMediaPath(record *task.TaskInDB) (string, error) {
	folder, err := filepath.EvalSymlinks(record.Folder)
	if err != nil {
		return "", err
	}
	path, err := filepath.EvalSymlinks(record.FilePath())
	if err != nil {
		return "", err
	}
	relative, err := filepath.Rel(folder, path)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) || filepath.IsAbs(relative) {
		return "", fmt.Errorf("媒体文件路径无效")
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("媒体文件不存在")
	}
	return path, nil
}

var downloadVideo = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	record, err := completedTask(r)
	if err != nil {
		http.Error(w, "下载记录不存在或尚未完成", http.StatusNotFound)
		return
	}
	path, err := checkedMediaPath(record)
	if err != nil {
		http.Error(w, "下载文件不存在或路径无效", http.StatusNotFound)
		return
	}
	http.ServeFile(w, r, path)
})

var downloadDanmaku = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	record, err := completedTask(r)
	if err != nil {
		http.Error(w, "下载记录不存在或尚未完成", http.StatusNotFound)
		return
	}
	mediaPath, err := checkedMediaPath(record)
	if err != nil {
		http.Error(w, "下载文件不存在或路径无效", http.StatusNotFound)
		return
	}
	safeName := util.FilterFileName(record.Title) + ".ass"
	disposition := fmt.Sprintf("attachment; filename*=UTF-8''%s", url.PathEscape(safeName))

	sidecar := record.SidecarDanmakuPath()
	if info, serr := os.Stat(sidecar); serr == nil && info.Mode().IsRegular() {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition", disposition)
		http.ServeFile(w, r, sidecar)
		return
	}

	if strings.ToLower(filepath.Ext(mediaPath)) != ".mkv" {
		http.Error(w, "该下载任务未包含弹幕文件", http.StatusNotFound)
		return
	}
	ffmpeg, ferr := util.GetFFmpegPath()
	if ferr != nil {
		http.Error(w, "FFmpeg 不可用，无法提取弹幕", http.StatusInternalServerError)
		return
	}
	cmd := util.CommandContext(r.Context(), ffmpeg, "-nostdin", "-hide_banner", "-loglevel", "error", "-i", mediaPath, "-map", "0:s:0", "-f", "ass", "pipe:1")
	stdout, perr := cmd.StdoutPipe()
	if perr != nil {
		http.Error(w, "FFmpeg 管道初始化失败", http.StatusInternalServerError)
		return
	}
	if serr := cmd.Start(); serr != nil {
		http.Error(w, "启动 FFmpeg 提取弹幕失败", http.StatusInternalServerError)
		return
	}
	buf := make([]byte, 64*1024)
	firstN, rerr := io.ReadAtLeast(stdout, buf, 1)
	if firstN == 0 || (rerr != nil && rerr != io.EOF && rerr != io.ErrUnexpectedEOF) {
		_ = stdout.Close()
		_ = cmd.Wait()
		http.Error(w, "该视频未内嵌弹幕轨", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", disposition)
	if _, werr := w.Write(buf[:firstN]); werr == nil {
		_, _ = io.CopyBuffer(w, stdout, buf)
	}
	_ = stdout.Close()
	_ = cmd.Wait()
})

var getSeasonsArchivesListFirstBvid = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	var mid int
	var seasonId int
	var err error
	if mid, err = strconv.Atoi(r.URL.Query().Get("mid")); err != nil {
		res_error.Send(w, res_error.MidFormatError)
		return
	}
	if seasonId, err = strconv.Atoi(r.URL.Query().Get("seasonId")); err != nil {
		res_error.Send(w, res_error.SeasonIdFormatError)
		return
	}
	client := bilibili.BiliClient{Context: r.Context()}
	bvid, err := client.GetSeasonsArchivesListFirstBvid(mid, seasonId)
	if err != nil {
		res_error.Send(w, fmt.Sprintf("client.GetSeasonsArchivesList: %v", err))
		return
	}
	util.Res{Success: true, Message: "获取成功", Data: bvid}.Write(w)
})

var getFavList = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	mediaId, err := strconv.Atoi(r.URL.Query().Get("mediaId"))
	if err != nil {
		res_error.Send(w, res_error.ParamError)
		return
	}
	db := util.MustGetDB()
	sessdata, err := bilibili.GetSessdata(db)
	if err != nil || sessdata == "" {
		res_error.Send(w, res_error.NotLogin)
		return
	}
	client := bilibili.BiliClient{SESSDATA: sessdata, Context: r.Context()}
	favList, err := client.GetFavlist(mediaId)
	if err != nil {
		res_error.Send(w, err.Error())
		return
	}
	util.Res{Success: true, Message: "获取成功", Data: favList}.Write(w)
})
