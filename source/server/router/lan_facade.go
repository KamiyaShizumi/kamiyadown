package router

import (
	"encoding/json"
	"fmt"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"time"

	"kamiyadown/bilibili"
	"kamiyadown/lan"
	"kamiyadown/service"
	"kamiyadown/task"
	"kamiyadown/util"
)

const lanCSRFHeader = "X-Kamiya-CSRF"

var mainHTTPServer *http.Server

func SetMainServer(srv *http.Server) {
	mainHTTPServer = srv
}

func checkHostSessdata() bool {
	db := util.MustGetDB()
	s, err := bilibili.GetSessdata(db)
	return err == nil && strings.TrimSpace(s) != ""
}

func apiHealth(w http.ResponseWriter, r *http.Request, mode string) {
	w.Header().Set("Cache-Control", "no-store")
	util.Res{
		Success: true,
		Data: map[string]any{
			"ok":            true,
			"mode":          mode,
			"hostOs":        runtime.GOOS,
			"uptimeSeconds": int64(time.Since(service.BootTime()).Seconds()),
			"recovery":      service.GetRecoveryReport(),
		},
	}.Write(w)
}

func localStagingSpaceCheck(w http.ResponseWriter, r *http.Request) {
	if !requireLoopback(w, r) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		util.Res{Success: false, Message: "不支持的请求方法"}.Write(w)
		return
	}
	handleStagingSpaceCheck(w, r)
}

func handleStagingSpaceCheck(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	var req struct {
		Items []lan.StagingSpaceItem `json:"items"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		util.Res{Success: false, Message: "空间检查请求参数无效"}.Write(w)
		return
	}
	if len(req.Items) == 0 || len(req.Items) > 200 {
		w.WriteHeader(http.StatusBadRequest)
		util.Res{Success: false, Message: "请提供 1 至 200 项待检查的任务"}.Write(w)
		return
	}
	for i := range req.Items {
		if req.Items[i].KnownBytes < 0 {
			req.Items[i].KnownBytes = 0
		}
		if req.Items[i].EstimatedBytes < 0 {
			req.Items[i].EstimatedBytes = 0
		}
	}
	folder, err := util.GetCurrentFolder(util.MustGetDB())
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		util.Res{Success: false, Message: "主机暂存目录暂时不可用"}.Write(w)
		return
	}
	cfg := lan.GlobalManager.Config()
	assessment := lan.GlobalStagingReservations.Assess(folder, cfg.StageMaxMB, req.Items)
	util.Res{Success: true, Data: assessment}.Write(w)
}

func localWorkbenchContext(w http.ResponseWriter, r *http.Request) {
	if !requireLoopback(w, r) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	cfg := lan.GlobalManager.Config()
	util.Res{
		Success: true,
		Data: map[string]any{
			"mode":                     "local",
			"authorized":               true,
			"hostLoggedIn":             checkHostSessdata(),
			"lanRunning":               lan.GlobalManager.IsRunning(),
			"directBufferCapBytes":     lan.GlobalDirectBufferBudget.CapBytes(),
			"stageMaxMb":               cfg.StageMaxMB,
			"hostPresetStorageEnabled": true,
			"hostOs":                   runtime.GOOS,
			"recovery":                 service.GetRecoveryReport(),
		},
	}.Write(w)
}

func sanitizeTaskFolder(tk *task.TaskInDB) {
	if tk.EffectiveDeliveryMode() == "local" {
		tk.Folder = "主机预设存储目录"
	} else {
		tk.Folder = "主机暂存区"
	}
}

func sanitizeTasks(list []task.TaskInDB) []task.TaskInDB {
	out := make([]task.TaskInDB, len(list))
	copy(out, list)
	for i := range out {
		sanitizeTaskFolder(&out[i])
	}
	return out
}

func writeLANUnauthorized(w http.ResponseWriter) {
	w.WriteHeader(http.StatusUnauthorized)
	util.Res{Success: false, Message: "请先在当前浏览器同意接入工作台"}.Write(w)
}

func writeLANForbidden(w http.ResponseWriter, msg string) {
	w.WriteHeader(http.StatusForbidden)
	util.Res{Success: false, Message: msg}.Write(w)
}

func requireLANAuth(w http.ResponseWriter, r *http.Request, requireCSRF bool) (lan.LANSession, bool) {
	db := util.MustGetDB()
	sess, ok := lan.GlobalManager.AuthenticateLANSession(db, r, time.Now().UTC())
	if !ok {
		writeLANUnauthorized(w)
		return lan.LANSession{}, false
	}
	if requireCSRF && r.Method != http.MethodGet && r.Method != http.MethodHead {
		if !lan.CSRFMatch(sess.CSRFToken, r.Header.Get(lanCSRFHeader)) {
			writeLANForbidden(w, "安全校验失败（CSRF 令牌无效），请刷新页面后重试")
			return lan.LANSession{}, false
		}
	}
	return sess, true
}

func verifyLANTaskOwner(w http.ResponseWriter, sess lan.LANSession, taskID int) (*task.TaskInDB, bool) {
	if taskID <= 0 {
		util.Res{Success: false, Message: "请提供有效的任务编号"}.Write(w)
		return nil, false
	}
	tk, err := task.GetTask(util.MustGetDB(), taskID)
	if err != nil {
		w.WriteHeader(http.StatusNotFound)
		util.Res{Success: false, Message: "任务不存在"}.Write(w)
		return nil, false
	}
	if tk.OwnerSession != sess.ID {
		writeLANForbidden(w, "无权访问其他设备或主机的任务")
		return nil, false
	}
	return tk, true
}

func buildLANContextPayload(sess *lan.LANSession) map[string]any {
	cfg := lan.GlobalManager.Config()
	payload := map[string]any{
		"mode":                     "lan",
		"authorized":               sess != nil,
		"hostLoggedIn":             checkHostSessdata(),
		"lanRunning":               true,
		"directBufferCapBytes":     lan.GlobalDirectBufferBudget.CapBytes(),
		"stageMaxMb":               cfg.StageMaxMB,
		"hostPresetStorageEnabled": true,
		"hostOs":                   runtime.GOOS,
		"recovery":                 service.GetRecoveryReport(),
	}
	if sess != nil {
		payload["csrfToken"] = sess.CSRFToken
		payload["sessionId"] = sess.ID
		payload["sessionLabel"] = sess.Label
		payload["expiresAt"] = sess.ExpiresAt
	}
	return payload
}

// LANWorkbenchAPI returns the strictly restricted HTTP handler mounted at /api/ on the LAN listener.
// Host administration, arbitrary filesystem paths, credentials, startup, and network settings are never exposed.
func LANWorkbenchAPI() http.Handler {
	mux := http.NewServeMux()

	// Public (still protected by protectLAN: RFC1918 + Host + Origin + Sec-Fetch-Site)
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		apiHealth(w, r, "lan")
	})

	mux.HandleFunc("/workbench/context", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		db := util.MustGetDB()
		if sess, ok := lan.GlobalManager.AuthenticateLANSession(db, r, time.Now().UTC()); ok {
			util.Res{Success: true, Data: buildLANContextPayload(&sess)}.Write(w)
			return
		}
		util.Res{Success: true, Data: buildLANContextPayload(nil)}.Write(w)
	})
	mux.HandleFunc("/workbench/staging/check", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			util.Res{Success: false, Message: "不支持的请求方法"}.Write(w)
			return
		}
		if _, ok := requireLANAuth(w, r, true); !ok {
			return
		}
		handleStagingSpaceCheck(w, r)
	})

	mux.HandleFunc("/workbench/session/consent", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			util.Res{Success: false, Message: "不支持的请求方法"}.Write(w)
			return
		}
		if lan.GlobalManager.CheckRateLimited(r.RemoteAddr) {
			http.Error(w, "尝试过于频繁，请稍后再试", http.StatusTooManyRequests)
			return
		}
		defer r.Body.Close()
		var body struct {
			Consent        bool   `json:"consent"`
			Label          string `json:"label"`
			DeviceType     string `json:"deviceType"`
			WillingReceive bool   `json:"willingReceive"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil || !body.Consent {
			lan.GlobalManager.RecordFailure(r.RemoteAddr)
			w.WriteHeader(http.StatusBadRequest)
			util.Res{Success: false, Message: "请明确勾选并同意接入本局域网工作台"}.Write(w)
			return
		}
		db := util.MustGetDB()
		sess, rawTok, err := lan.GlobalManager.CreateLANSession(db, r.RemoteAddr, body.Label, time.Now().UTC())
		if err != nil {
			lan.GlobalManager.RecordFailure(r.RemoteAddr)
			writeLANForbidden(w, err.Error())
			return
		}
		if body.WillingReceive {
			_, _ = lan.GlobalManager.Discovery().Announce(sess.ID, sess.Label, body.DeviceType, r.RemoteAddr, true, time.Now())
		}
		http.SetCookie(w, &http.Cookie{
			Name:     lan.LANSessionCookieName,
			Value:    rawTok,
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteStrictMode,
			Secure:   lan.GlobalManager.Config().UseTLS,
			MaxAge:   12 * 3600,
		})
		util.Res{Success: true, Message: "已接入局域网工作台", Data: buildLANContextPayload(&sess)}.Write(w)
	})

	mux.HandleFunc("/workbench/session/logout", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			util.Res{Success: false, Message: "不支持的请求方法"}.Write(w)
			return
		}
		sess, ok := requireLANAuth(w, r, true)
		if !ok {
			return
		}
		_ = lan.GlobalManager.DeleteLANSession(util.MustGetDB(), sess.ID)
		lan.GlobalManager.Discovery().Leave(sess.ID, r.RemoteAddr)
		http.SetCookie(w, &http.Cookie{
			Name:     lan.LANSessionCookieName,
			Value:    "",
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteStrictMode,
			MaxAge:   -1,
		})
		util.Res{Success: true, Message: "已退出当前局域网会话"}.Write(w)
	})

	// Authenticated read/parse endpoints (no credentials leaked)
	mux.HandleFunc("/checkLogin", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := requireLANAuth(w, r, false); !ok {
			return
		}
		if checkHostSessdata() {
			util.Res{Success: true, Message: "主机账号已就绪"}.Write(w)
		} else {
			util.Res{Success: false, Message: "主机尚未登录账号"}.Write(w)
		}
	})
	mux.HandleFunc("/getVideoInfo", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := requireLANAuth(w, r, false); !ok {
			return
		}
		getVideoInfo(w, r)
	})
	mux.HandleFunc("/getSeasonInfo", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := requireLANAuth(w, r, false); !ok {
			return
		}
		getSeasonInfo(w, r)
	})
	mux.HandleFunc("/getPlayInfo", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := requireLANAuth(w, r, false); !ok {
			return
		}
		getPlayInfo(w, r)
	})
	mux.HandleFunc("/getFavList", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := requireLANAuth(w, r, false); !ok {
			return
		}
		getFavList(w, r)
	})
	mux.HandleFunc("/getSeasonsArchivesListFirstBvid", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := requireLANAuth(w, r, false); !ok {
			return
		}
		getSeasonsArchivesListFirstBvid(w, r)
	})
	mux.HandleFunc("/getRedirectedLocation", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := requireLANAuth(w, r, false); !ok {
			return
		}
		target := r.URL.Query().Get("url")
		if !lan.IsAllowedLANRedirectURL(target) {
			writeLANForbidden(w, "局域网仅允许解析受支持的 Bilibili 链接")
			return
		}
		getRedirectedLocation(w, r)
	})

	// Session-isolated task lifecycle
	mux.HandleFunc("/createTask", func(w http.ResponseWriter, r *http.Request) {
		sess, ok := requireLANAuth(w, r, true)
		if !ok {
			return
		}
		if lan.GlobalManager.CheckRateLimited(r.RemoteAddr) {
			http.Error(w, "请求过于频繁，请稍后再试", http.StatusTooManyRequests)
			return
		}
		createTaskWithOwner(w, r, sess.ID, true)
	})
	mux.HandleFunc("/getTaskList", func(w http.ResponseWriter, r *http.Request) {
		sess, ok := requireLANAuth(w, r, false)
		if !ok {
			return
		}
		_ = r.ParseForm()
		page, _ := strconv.Atoi(r.FormValue("page"))
		pageSize, err := strconv.Atoi(r.FormValue("pageSize"))
		if err != nil || pageSize < 1 {
			pageSize = 60
		}
		if page < 0 {
			page = 0
		}
		if pageSize > 200 {
			pageSize = 200
		}
		tasks, err := task.GetTaskListByOwner(util.MustGetDB(), sess.ID, page, pageSize)
		if err != nil {
			util.Res{Success: false, Message: err.Error()}.Write(w)
			return
		}
		sanitized := sanitizeTasks(tasks)
		task.ApplyQueuePositions(sanitized)
		task.ApplyRetryFollowups(util.MustGetDB(), sanitized, sess.ID, true)
		task.ApplyThrottleOutcomes(sanitized)
		util.Res{Success: true, Message: "获取成功", Data: sanitized}.Write(w)
	})
	mux.HandleFunc("/getActiveTask", func(w http.ResponseWriter, r *http.Request) {
		sess, ok := requireLANAuth(w, r, false)
		if !ok {
			return
		}
		all := task.Snapshots()
		filtered := make([]task.Snapshot, 0, len(all))
		for _, snap := range all {
			if snap.OwnerSession != sess.ID {
				continue
			}
			sanitizeTaskFolder(&snap.TaskInDB)
			filtered = append(filtered, snap)
		}
		task.ApplySnapshotQueuePositions(filtered)
		util.Res{Success: true, Data: filtered}.Write(w)
	})
	mux.HandleFunc("/cancelTask", func(w http.ResponseWriter, r *http.Request) {
		sess, ok := requireLANAuth(w, r, true)
		if !ok {
			return
		}
		taskID, _ := strconv.Atoi(r.FormValue("id"))
		if _, ok := verifyLANTaskOwner(w, sess, taskID); !ok {
			return
		}
		cancelTask(w, r)
	})
	mux.HandleFunc("/prioritizeTask", func(w http.ResponseWriter, r *http.Request) {
		sess, ok := requireLANAuth(w, r, true)
		if !ok {
			return
		}
		taskID, _ := strconv.Atoi(r.FormValue("id"))
		if _, ok := verifyLANTaskOwner(w, sess, taskID); !ok {
			return
		}
		prioritizeTaskWithOwner(w, r, sess.ID, true)
	})
	mux.HandleFunc("/holdTask", func(w http.ResponseWriter, r *http.Request) {
		sess, ok := requireLANAuth(w, r, true)
		if !ok {
			return
		}
		taskID, _ := strconv.Atoi(r.FormValue("id"))
		if _, ok := verifyLANTaskOwner(w, sess, taskID); !ok {
			return
		}
		holdTaskWithOwner(w, r, sess.ID, true)
	})
	mux.HandleFunc("/resumeTask", func(w http.ResponseWriter, r *http.Request) {
		sess, ok := requireLANAuth(w, r, true)
		if !ok {
			return
		}
		taskID, _ := strconv.Atoi(r.FormValue("id"))
		if _, ok := verifyLANTaskOwner(w, sess, taskID); !ok {
			return
		}
		resumeTaskWithOwner(w, r, sess.ID, true)
	})
	mux.HandleFunc("/deleteTask", func(w http.ResponseWriter, r *http.Request) {
		sess, ok := requireLANAuth(w, r, true)
		if !ok {
			return
		}
		taskID, _ := strconv.Atoi(r.FormValue("id"))
		if _, ok := verifyLANTaskOwner(w, sess, taskID); !ok {
			return
		}
		deleteTask(w, r)
	})

	// Session-isolated downloads
	mux.HandleFunc("/saveStaged", func(w http.ResponseWriter, r *http.Request) {
		sess, ok := requireLANAuth(w, r, false)
		if !ok {
			return
		}
		id, _ := strconv.Atoi(r.URL.Query().Get("id"))
		record, ok := verifyLANTaskOwner(w, sess, id)
		if !ok {
			return
		}
		_ = lan.ServeStagedFile(w, r, record, lan.StagedServeOptions{})
	})
	mux.HandleFunc("/downloadVideo", func(w http.ResponseWriter, r *http.Request) {
		sess, ok := requireLANAuth(w, r, false)
		if !ok {
			return
		}
		id, _ := strconv.Atoi(r.URL.Query().Get("id"))
		if _, ok := verifyLANTaskOwner(w, sess, id); !ok {
			return
		}
		downloadVideo.ServeHTTP(w, r)
	})
	mux.HandleFunc("/downloadDanmaku", func(w http.ResponseWriter, r *http.Request) {
		sess, ok := requireLANAuth(w, r, false)
		if !ok {
			return
		}
		id, _ := strconv.Atoi(r.URL.Query().Get("id"))
		if _, ok := verifyLANTaskOwner(w, sess, id); !ok {
			return
		}
		downloadDanmaku.ServeHTTP(w, r)
	})

	// Session-isolated single-task revocable recovery credentials (never via URL query / logs / referrer).
	setNoStoreNoReferrer := func(w http.ResponseWriter) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
	}
	mux.HandleFunc("/workbench/task/recovery/create", func(w http.ResponseWriter, r *http.Request) {
		setNoStoreNoReferrer(w)
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			util.Res{Success: false, Message: "不支持的请求方法"}.Write(w)
			return
		}
		sess, ok := requireLANAuth(w, r, true)
		if !ok {
			return
		}
		defer r.Body.Close()
		var body struct {
			TaskID int64 `json:"taskId"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil || body.TaskID <= 0 {
			w.WriteHeader(http.StatusBadRequest)
			util.Res{Success: false, Message: "请提供有效的任务编号"}.Write(w)
			return
		}
		if _, ok := verifyLANTaskOwner(w, sess, int(body.TaskID)); !ok {
			return
		}
		issue, err := lan.IssueTaskRecovery(util.MustGetDB(), body.TaskID, time.Now().UTC())
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			util.Res{Success: false, Message: err.Error()}.Write(w)
			return
		}
		util.Res{Success: true, Message: "已生成单任务恢复凭证，请妥善保存", Data: issue}.Write(w)
	})
	mux.HandleFunc("/workbench/task/recovery/revoke", func(w http.ResponseWriter, r *http.Request) {
		setNoStoreNoReferrer(w)
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			util.Res{Success: false, Message: "不支持的请求方法"}.Write(w)
			return
		}
		sess, ok := requireLANAuth(w, r, true)
		if !ok {
			return
		}
		defer r.Body.Close()
		var body struct {
			TaskID int64 `json:"taskId"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil || body.TaskID <= 0 {
			w.WriteHeader(http.StatusBadRequest)
			util.Res{Success: false, Message: "请提供有效的任务编号"}.Write(w)
			return
		}
		if _, ok := verifyLANTaskOwner(w, sess, int(body.TaskID)); !ok {
			return
		}
		if err := lan.RevokeTaskRecovery(util.MustGetDB(), body.TaskID, time.Now().UTC()); err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			util.Res{Success: false, Message: "撤销恢复凭证失败"}.Write(w)
			return
		}
		util.Res{Success: true, Message: "单任务恢复凭证已撤销"}.Write(w)
	})
	mux.HandleFunc("/workbench/task/recovery/status", func(w http.ResponseWriter, r *http.Request) {
		setNoStoreNoReferrer(w)
		sess, ok := requireLANAuth(w, r, false)
		if !ok {
			return
		}
		db := util.MustGetDB()
		owned, err := task.GetTaskListByOwner(db, sess.ID, 0, 200)
		if err != nil {
			util.Res{Success: false, Message: "读取恢复凭证状态失败"}.Write(w)
			return
		}
		ids := make([]int64, 0, len(owned))
		for _, tk := range owned {
			ids = append(ids, tk.ID)
		}
		statuses, err := lan.ListTaskRecoveryStatuses(db, ids)
		if err != nil {
			util.Res{Success: false, Message: "读取恢复凭证状态失败"}.Write(w)
			return
		}
		util.Res{Success: true, Data: statuses}.Write(w)
	})
	mux.HandleFunc("/workbench/task/recover", func(w http.ResponseWriter, r *http.Request) {
		setNoStoreNoReferrer(w)
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			util.Res{Success: false, Message: "不支持的请求方法"}.Write(w)
			return
		}
		sess, ok := requireLANAuth(w, r, true)
		if !ok {
			return
		}
		if lan.GlobalManager.CheckRateLimited(r.RemoteAddr) {
			http.Error(w, "尝试过于频繁，请稍后再试", http.StatusTooManyRequests)
			return
		}
		defer r.Body.Close()
		var body struct {
			RecoveryCode string `json:"recoveryCode"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
			lan.GlobalManager.RecordFailure(r.RemoteAddr)
			w.WriteHeader(http.StatusBadRequest)
			util.Res{Success: false, Message: "请通过请求体提交恢复凭证"}.Write(w)
			return
		}
		tk, err := lan.RecoverTaskByCode(util.MustGetDB(), body.RecoveryCode, sess.ID, time.Now().UTC())
		if err != nil {
			lan.GlobalManager.RecordFailure(r.RemoteAddr)
			writeLANForbidden(w, lan.ErrInvalidRecoveryCode.Error())
			return
		}
		sanitizeTaskFolder(tk)
		util.Res{Success: true, Message: "已找回该条任务（仅恢复凭证对应的这一项）", Data: tk}.Write(w)
	})

	// Session-isolated secondary cross-device claim helpers
	mux.HandleFunc("/lan/claims/create", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			util.Res{Success: false, Message: "不支持的请求方法"}.Write(w)
			return
		}
		sess, ok := requireLANAuth(w, r, true)
		if !ok {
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
		tk, ok := verifyLANTaskOwner(w, sess, int(body.TaskID))
		if !ok {
			return
		}
		cfg := lan.GlobalManager.Config()
		claim, err := lan.CreateClaim(util.MustGetDB(), tk, cfg.ClaimTTLMinutes, lan.GlobalManager.ClaimBaseURL())
		if err != nil {
			util.Res{Success: false, Message: err.Error()}.Write(w)
			return
		}
		util.Res{Success: true, Data: claim}.Write(w)
	})
	mux.HandleFunc("/lan/claims", func(w http.ResponseWriter, r *http.Request) {
		sess, ok := requireLANAuth(w, r, false)
		if !ok {
			return
		}
		db := util.MustGetDB()
		taskID, _ := strconv.ParseInt(r.URL.Query().Get("taskId"), 10, 64)
		claims, err := lan.ListClaims(db, taskID, lan.GlobalManager.ClaimBaseURL())
		if err != nil {
			util.Res{Success: false, Message: err.Error()}.Write(w)
			return
		}
		owned := make([]lan.Claim, 0, len(claims))
		for _, c := range claims {
			if tk, terr := task.GetTask(db, int(c.TaskID)); terr == nil && tk.OwnerSession == sess.ID {
				owned = append(owned, c)
			}
		}
		util.Res{Success: true, Data: owned}.Write(w)
	})
	mux.HandleFunc("/lan/claims/revoke", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			util.Res{Success: false, Message: "不支持的请求方法"}.Write(w)
			return
		}
		sess, ok := requireLANAuth(w, r, true)
		if !ok {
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
		claim, err := lan.GetClaimByCode(db, body.Code, lan.GlobalManager.ClaimBaseURL())
		if err != nil {
			util.Res{Success: false, Message: err.Error()}.Write(w)
			return
		}
		if _, ok := verifyLANTaskOwner(w, sess, int(claim.TaskID)); !ok {
			return
		}
		if err := lan.RevokeClaim(db, body.Code); err != nil {
			util.Res{Success: false, Message: err.Error()}.Write(w)
			return
		}
		util.Res{Success: true, Message: "领取码已撤销"}.Write(w)
	})
	mux.HandleFunc("/lan/qrcode", func(w http.ResponseWriter, r *http.Request) {
		sess, ok := requireLANAuth(w, r, false)
		if !ok {
			return
		}
		rawCode := strings.TrimSpace(r.URL.Query().Get("code"))
		if rawCode != "" {
			claim, err := lan.GetClaimByCode(util.MustGetDB(), rawCode, lan.GlobalManager.ClaimBaseURL())
			if err != nil {
				http.Error(w, "领取码无效", http.StatusBadRequest)
				return
			}
			if _, ok := verifyLANTaskOwner(w, sess, int(claim.TaskID)); !ok {
				return
			}
		}
		writeQRCodePNG(w, r)
	})

	// Explicit deny-by-default for every host admin endpoint.
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeLANForbidden(w, fmt.Sprintf("该管理接口仅限主机本机访问"))
	})

	return mux
}
