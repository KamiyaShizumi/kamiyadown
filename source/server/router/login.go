// Modified by the kamiyadown contributors; derived from iuroc/bilidown v2.1.1 (Apache-2.0 upstream). See source/UPSTREAM-MODIFICATIONS.md.

package router

import (
	"encoding/base64"
	"net/http"

	"kamiyadown/bilibili"
	"kamiyadown/util"

	"github.com/skip2/go-qrcode"
)

func getQRInfo(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate, max-age=0")
	client := bilibili.BiliClient{Context: r.Context()}
	qrInfo, err := client.NewQRInfo()
	if err != nil {
		util.Res{Success: false, Message: err.Error()}.Write(w)
		return
	}
	qr, err := qrcode.New(qrInfo.URL, qrcode.Medium)
	if err != nil {
		util.Res{Success: false, Message: err.Error()}.Write(w)
		return
	}
	imageData, err := qr.PNG(256)
	if err != nil {
		util.Res{Success: false, Message: err.Error()}.Write(w)
		return
	}
	base64Str := base64.StdEncoding.EncodeToString(imageData)
	var matrix []string
	if r.URL.Query().Get("matrix") == "1" {
		bmp := qr.Bitmap()
		matrix = make([]string, len(bmp))
		for y, row := range bmp {
			b := make([]byte, len(row))
			for x, dark := range row {
				if dark {
					b[x] = '#'
				} else {
					b[x] = '.'
				}
			}
			matrix[y] = string(b)
		}
	}
	util.Res{
		Success: true,
		Message: "获取成功",
		Data: struct {
			Key    string   `json:"key"`
			Image  string   `json:"image"`
			Matrix []string `json:"matrix,omitempty"`
		}{
			Key:    qrInfo.QrcodeKey,
			Image:  "data:image/png;base64," + base64Str,
			Matrix: matrix,
		}}.Write(w)
}

func checkLogin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate, max-age=0")
	db := util.MustGetDB()
	sessdata, err := bilibili.GetSessdata(db)
	if err != nil || sessdata == "" {
		util.Res{Success: false, Message: "未登录"}.Write(w)
		return
	}
	client := bilibili.BiliClient{SESSDATA: sessdata, Context: r.Context()}
	check, err := client.CheckLogin()
	if err != nil {
		util.Res{Success: false, Message: err.Error()}.Write(w)
		return
	}
	if check {
		util.Res{Success: true, Message: "登录成功"}.Write(w)
	} else {
		util.Res{Success: false, Message: "登录失败"}.Write(w)
	}
}

// getQRStatus 获取二维码状态
func getQRStatus(w http.ResponseWriter, r *http.Request) {
	if r.ParseForm() != nil {
		util.Res{Success: false, Message: "参数错误"}.Write(w)
		return
	}

	key := r.FormValue("key")
	if key == "" {
		util.Res{Success: false, Message: "key 不能为空"}.Write(w)
		return
	}
	client := bilibili.BiliClient{Context: r.Context()}
	qrStatus, sessdata, err := client.GetQRStatus(key)
	if err != nil {
		util.Res{Success: false, Message: err.Error()}.Write(w)
		return
	}
	statusName := "unknown"
	switch qrStatus.Code {
	case bilibili.QR_SUCCESS:
		statusName = "confirmed"
	case bilibili.QR_NO_SCAN:
		statusName = "waiting"
	case bilibili.QR_NO_CLICK:
		statusName = "scanned"
	case bilibili.QR_EXPIRES:
		statusName = "expired"
	}
	statusData := map[string]any{
		"code":   qrStatus.Code,
		"status": statusName,
	}
	if qrStatus.Code != bilibili.QR_SUCCESS {
		util.Res{Success: false, Message: qrStatus.Message, Data: statusData}.Write(w)
		return
	}
	db := util.MustGetDB()
	err = bilibili.SaveSessdata(db, sessdata)
	if err != nil {
		util.Res{Success: false, Message: err.Error()}.Write(w)
		return
	}
	util.Res{Success: true, Message: "登录成功", Data: statusData}.Write(w)
}

func logout(w http.ResponseWriter, r *http.Request) {
	db := util.MustGetDB()
	err := bilibili.SaveSessdata(db, "")
	if err != nil {
		util.Res{Success: false, Message: err.Error()}.Write(w)
		return
	}
	util.Res{Success: true, Message: "退出成功"}.Write(w)
}
