package router

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"kamiyadown/lan"
	"kamiyadown/task"
	"kamiyadown/util"

	"github.com/skip2/go-qrcode"
)

func requireLoopback(w http.ResponseWriter, r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	if ip == nil || !ip.IsLoopback() {
		util.Res{Success: false, Message: "请在运行 kamiyadown 的本机操作局域网托管设置"}.Write(w)
		return false
	}
	return true
}

func lanStatus(w http.ResponseWriter, r *http.Request) {
	if !requireLoopback(w, r) {
		return
	}
	db := util.MustGetDB()
	forceRefresh := r.URL.Query().Get("refresh") == "1"
	util.Res{Success: true, Data: lan.GlobalManager.StatusWithOptions(db, forceRefresh)}.Write(w)
}

func lanSaveConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		util.Res{Success: false, Message: "不支持的请求方法"}.Write(w)
		return
	}
	if !requireLoopback(w, r) {
		return
	}
	defer r.Body.Close()
	var cfg lan.Config
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&cfg); err != nil {
		util.Res{Success: false, Message: "参数格式错误"}.Write(w)
		return
	}
	db := util.MustGetDB()
	if err := lan.GlobalManager.ApplyConfig(db, cfg); err != nil {
		util.Res{Success: false, Message: err.Error(), Data: lan.GlobalManager.Status(db)}.Write(w)
		return
	}
	util.Res{Success: true, Message: "局域网托管配置已更新", Data: lan.GlobalManager.Status(db)}.Write(w)
}

func lanCreateClaim(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		util.Res{Success: false, Message: "不支持的请求方法"}.Write(w)
		return
	}
	if !requireLoopback(w, r) {
		return
	}
	defer r.Body.Close()
	var body struct {
		TaskID int64 `json:"taskId"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil || body.TaskID <= 0 {
		util.Res{Success: false, Message: "请提供有效的任务编号"}.Write(w)
		return
	}
	if !lan.GlobalManager.IsRunning() {
		util.Res{Success: false, Message: "局域网托管未启用，请先在设置中开启并绑定私网地址"}.Write(w)
		return
	}
	db := util.MustGetDB()
	tk, err := task.GetTask(db, int(body.TaskID))
	if err != nil {
		util.Res{Success: false, Message: "未找到该任务"}.Write(w)
		return
	}
	cfg := lan.GlobalManager.Config()
	claim, err := lan.CreateClaim(db, tk, cfg.ClaimTTLMinutes, lan.GlobalManager.ClaimBaseURL())
	if err != nil {
		util.Res{Success: false, Message: err.Error()}.Write(w)
		return
	}
	util.Res{Success: true, Data: claim}.Write(w)
}

func lanListClaims(w http.ResponseWriter, r *http.Request) {
	if !requireLoopback(w, r) {
		return
	}
	taskID, _ := strconv.ParseInt(r.URL.Query().Get("taskId"), 10, 64)
	db := util.MustGetDB()
	claims, err := lan.ListClaims(db, taskID, lan.GlobalManager.ClaimBaseURL())
	if err != nil {
		util.Res{Success: false, Message: err.Error()}.Write(w)
		return
	}
	util.Res{Success: true, Data: claims}.Write(w)
}

func lanRevokeClaim(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		util.Res{Success: false, Message: "不支持的请求方法"}.Write(w)
		return
	}
	if !requireLoopback(w, r) {
		return
	}
	defer r.Body.Close()
	var body struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		util.Res{Success: false, Message: "参数错误"}.Write(w)
		return
	}
	db := util.MustGetDB()
	if err := lan.RevokeClaim(db, body.Code); err != nil {
		util.Res{Success: false, Message: err.Error()}.Write(w)
		return
	}
	util.Res{Success: true, Message: "领取码已撤销"}.Write(w)
}

func lanCleanStage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		util.Res{Success: false, Message: "不支持的请求方法"}.Write(w)
		return
	}
	if !requireLoopback(w, r) {
		return
	}
	defer r.Body.Close()
	var body struct {
		TaskID  int64 `json:"taskId"`
		Expired bool  `json:"expired"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body)
	db := util.MustGetDB()
	if body.TaskID > 0 {
		if err := lan.CleanStagedTask(db, body.TaskID); err != nil {
			util.Res{Success: false, Message: err.Error()}.Write(w)
			return
		}
		util.Res{Success: true, Message: "已清理暂存文件", Data: lan.GlobalManager.Status(db)}.Write(w)
		return
	}
	cleaned, err := lan.CleanupExpired(db, time.Now().UTC())
	if err != nil {
		util.Res{Success: false, Message: err.Error()}.Write(w)
		return
	}
	util.Res{
		Success: true,
		Message: fmt.Sprintf("已清理 %d 项过期暂存/领取记录", cleaned),
		Data:    lan.GlobalManager.Status(db),
	}.Write(w)
}

func lanDevices(w http.ResponseWriter, r *http.Request) {
	if !requireLoopback(w, r) {
		return
	}
	util.Res{
		Success: true,
		Data: map[string]any{
			"serviceDiscovery": lan.GlobalManager.DiscoveryStatus(),
			"devices":          lan.GlobalManager.Discovery().ListDevices(time.Now()),
			"updatedAt":        time.Now().UTC().Format(time.RFC3339),
		},
	}.Write(w)
}

func lanHandoff(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		util.Res{Success: false, Message: "不支持的请求方法"}.Write(w)
		return
	}
	if !requireLoopback(w, r) {
		return
	}
	defer r.Body.Close()
	var body struct {
		Code      string `json:"code"`
		SessionID string `json:"sessionId"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		util.Res{Success: false, Message: "参数错误"}.Write(w)
		return
	}
	if !lan.GlobalManager.IsRunning() {
		util.Res{Success: false, Message: "局域网托管未启用"}.Write(w)
		return
	}
	db := util.MustGetDB()
	claim, err := lan.GetClaimByCode(db, body.Code, lan.GlobalManager.ClaimBaseURL())
	if err != nil {
		util.Res{Success: false, Message: err.Error()}.Write(w)
		return
	}
	if !claim.CanDownload {
		util.Res{Success: false, Message: claim.StatusReason}.Write(w)
		return
	}
	dev, err := lan.GlobalManager.Discovery().SendHandoffOffer(body.SessionID, claim.Code, time.Now())
	if err != nil {
		util.Res{Success: false, Message: err.Error()}.Write(w)
		return
	}
	util.Res{
		Success: true,
		Message: fmt.Sprintf("已向「%s」发送单次领取提示，等待对方在接收页手动确认下载。", dev.Label),
		Data:    dev,
	}.Write(w)
}

func writeQRCodePNG(w http.ResponseWriter, r *http.Request) {
	if !lan.GlobalManager.IsRunning() {
		http.Error(w, "局域网托管未启用", http.StatusServiceUnavailable)
		return
	}
	baseURL := strings.TrimRight(lan.GlobalManager.ClaimBaseURL(), "/")
	targetURL := baseURL + "/"
	if r.URL.Query().Get("entry") == "claim" {
		targetURL = baseURL + "/claim"
	}
	if rawCode := strings.TrimSpace(r.URL.Query().Get("code")); rawCode != "" {
		code := lan.NormalizeCode(rawCode)
		if code == "" {
			http.Error(w, "领取码格式无效", http.StatusBadRequest)
			return
		}
		targetURL = baseURL + "/claim?code=" + code
	}
	png, err := qrcode.Encode(targetURL, qrcode.Medium, 220)
	if err != nil {
		http.Error(w, "无法生成二维码", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(png)
}

func lanQRCode(w http.ResponseWriter, r *http.Request) {
	if !requireLoopback(w, r) {
		return
	}
	writeQRCodePNG(w, r)
}

func lanRevokeAllSessions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		util.Res{Success: false, Message: "不支持的请求方法"}.Write(w)
		return
	}
	if !requireLoopback(w, r) {
		return
	}
	db := util.MustGetDB()
	n, err := lan.GlobalManager.RevokeAllLANSessions(db)
	if err != nil {
		util.Res{Success: false, Message: err.Error()}.Write(w)
		return
	}
	util.Res{
		Success: true,
		Message: fmt.Sprintf("已撤销 %d 个局域网工作台会话", n),
		Data:    lan.GlobalManager.Status(db),
	}.Write(w)
}

func lanRevokeTaskRecovery(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		util.Res{Success: false, Message: "不支持的请求方法"}.Write(w)
		return
	}
	if !requireLoopback(w, r) {
		return
	}
	defer r.Body.Close()
	var body struct {
		TaskID int64 `json:"taskId"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil || body.TaskID <= 0 {
		util.Res{Success: false, Message: "请提供有效的任务编号"}.Write(w)
		return
	}
	if err := lan.RevokeTaskRecovery(util.MustGetDB(), body.TaskID, time.Now().UTC()); err != nil {
		util.Res{Success: false, Message: "撤销恢复凭证失败"}.Write(w)
		return
	}
	util.Res{Success: true, Message: "已撤销该任务的恢复凭证"}.Write(w)
}

func saveStaged(w http.ResponseWriter, r *http.Request) {
	if !requireLoopback(w, r) {
		return
	}
	id, err := strconv.Atoi(r.URL.Query().Get("id"))
	if err != nil || id <= 0 {
		http.Error(w, "请提供有效的任务编号", http.StatusBadRequest)
		return
	}
	record, err := task.GetTask(util.MustGetDB(), id)
	if err != nil {
		http.Error(w, "任务不存在", http.StatusNotFound)
		return
	}
	_ = lan.ServeStagedFile(w, r, record, lan.StagedServeOptions{})
}
