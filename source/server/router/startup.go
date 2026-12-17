package router

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"

	"kamiyadown/startup"
	"kamiyadown/util"
)

// Startup modifies this computer, so only its same-origin local UI can write it.
func localStartupRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		return false
	}
	requestHost, _, hostErr := net.SplitHostPort(r.Host)
	if hostErr != nil {
		requestHost = r.Host
	}
	if !strings.EqualFold(requestHost, "localhost") && !net.ParseIP(strings.Trim(requestHost, "[]")).IsLoopback() {
		return false
	}
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || u.Host != r.Host || (u.Scheme != "http" && u.Scheme != "https") {
			return false
		}
	}
	return true
}

func getStartup(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		http.Error(w, "不支持的请求方法", http.StatusMethodNotAllowed)
		return
	}
	if !localStartupRequest(r) {
		util.Res{Success: true, Data: startup.Status{Message: "请在运行 kamiyadown 的电脑上设置开机自启"}}.Write(w)
		return
	}
	status, err := startup.Get()
	if err != nil {
		util.Res{Success: false, Message: "无法读取开机自启状态：" + err.Error()}.Write(w)
		return
	}
	util.Res{Success: true, Data: status}.Write(w)
}

func setStartup(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		http.Error(w, "不支持的请求方法", http.StatusMethodNotAllowed)
		return
	}
	if !localStartupRequest(r) {
		http.Error(w, "请在本机界面设置开机自启", http.StatusForbidden)
		return
	}
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	decoder.DisallowUnknownFields()
	defer r.Body.Close()
	if err := decoder.Decode(&body); err != nil || body.Enabled == nil {
		util.Res{Success: false, Message: "请提供有效的自启设置"}.Write(w)
		return
	}
	if decoder.Decode(&struct{}{}) != io.EOF {
		util.Res{Success: false, Message: "自启设置格式错误"}.Write(w)
		return
	}
	status, err := startup.Set(*body.Enabled)
	if err != nil {
		util.Res{Success: false, Message: "无法更新开机自启：" + err.Error()}.Write(w)
		return
	}
	util.Res{Success: true, Data: status, Message: "开机自启设置已更新"}.Write(w)
}
