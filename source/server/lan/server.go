package lan

import (
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"kamiyadown/bilibili"
	"kamiyadown/task"
	"kamiyadown/util"
)

type Status struct {
	Config         Config            `json:"config"`
	Running        bool              `json:"running"`
	BoundAddr      string            `json:"boundAddr,omitempty"`
	ClaimBaseURL   string            `json:"claimBaseUrl,omitempty"`
	TLSFingerprint string            `json:"tlsFingerprint,omitempty"`
	LastError      string            `json:"lastError,omitempty"`
	Interfaces     []InterfaceOption `json:"interfaces"`
	StagingBytes   int64             `json:"stagingBytes"`
	StagingFiles   int               `json:"stagingFiles"`
}

type rateEntry struct {
	fails       int
	windowStart time.Time
}

type Manager struct {
	mu             sync.RWMutex
	db             *sql.DB
	mainPort       int
	cfg            Config
	running        bool
	boundAddr      string
	claimBaseURL   string
	tlsFingerprint string
	lastError      string
	ln             net.Listener
	srv            *http.Server
	cleanupStop    chan struct{}

	directSources map[int64]DirectSource
	activeStreams map[string]context.CancelFunc // key: code or task:<id>
	canceledTasks map[int64]bool
	failLimits    map[string]*rateEntry
}

var GlobalManager = &Manager{
	cfg:           DefaultConfig(),
	directSources: make(map[int64]DirectSource),
	activeStreams: make(map[string]context.CancelFunc),
	canceledTasks: make(map[int64]bool),
	failLimits:    make(map[string]*rateEntry),
}

func (m *Manager) InitFromDB(db *sql.DB, mainPort int) error {
	m.mu.Lock()
	m.db = db
	m.mainPort = mainPort
	m.cfg = LoadConfig(db)
	m.mu.Unlock()

	_, _ = CleanupExpired(db, time.Now().UTC())
	m.startCleanupLoop()

	if !m.cfg.Enabled {
		return nil
	}
	return m.ApplyConfig(db, m.cfg)
}

func (m *Manager) startCleanupLoop() {
	m.mu.Lock()
	if m.cleanupStop != nil {
		m.mu.Unlock()
		return
	}
	stopCh := make(chan struct{})
	m.cleanupStop = stopCh
	m.mu.Unlock()

	go func() {
		ticker := time.NewTicker(1 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				m.mu.RLock()
				db := m.db
				m.mu.RUnlock()
				if db != nil {
					_, _ = CleanupExpired(db, time.Now().UTC())
				}
			case <-stopCh:
				return
			}
		}
	}()
}

func (m *Manager) ApplyConfig(db *sql.DB, cfg Config) error {
	m.mu.Lock()
	mainPort := m.mainPort
	m.db = db
	m.mu.Unlock()

	if err := ValidateConfig(cfg, mainPort); err != nil {
		return err
	}
	if err := SaveConfig(db, cfg); err != nil {
		return err
	}

	m.stopListener()

	m.mu.Lock()
	m.cfg = cfg
	m.lastError = ""
	m.mu.Unlock()

	if !cfg.Enabled {
		return nil
	}

	addr := net.JoinHostPort(cfg.BindIP, strconv.Itoa(cfg.Port))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		m.mu.Lock()
		m.lastError = fmt.Sprintf("无法监听 %s：%v", addr, err)
		m.mu.Unlock()
		return err
	}

	var tlsFingerprint string
	scheme := "http"
	if cfg.UseTLS {
		tlsCfg, fp, terr := GenerateSelfSignedTLSConfig(cfg.BindIP)
		if terr != nil {
			_ = ln.Close()
			return terr
		}
		ln = tls.NewListener(ln, tlsCfg)
		tlsFingerprint = fp
		scheme = "https"
	}

	baseURL := fmt.Sprintf("%s://%s", scheme, addr)
	handler := m.protectLAN(addr, m.routes())
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	m.mu.Lock()
	m.ln = ln
	m.srv = srv
	m.running = true
	m.boundAddr = addr
	m.claimBaseURL = baseURL
	m.tlsFingerprint = tlsFingerprint
	m.mu.Unlock()

	go func() {
		if serr := srv.Serve(ln); serr != nil && serr != http.ErrServerClosed {
			log.Printf("LAN server stopped: %v", serr)
			m.mu.Lock()
			m.running = false
			m.lastError = serr.Error()
			m.mu.Unlock()
		}
	}()
	return nil
}

func (m *Manager) stopListener() {
	m.mu.Lock()
	srv := m.srv
	ln := m.ln
	m.srv = nil
	m.ln = nil
	m.running = false
	m.boundAddr = ""
	m.claimBaseURL = ""
	m.tlsFingerprint = ""
	m.mu.Unlock()

	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = srv.Shutdown(ctx)
		cancel()
	} else if ln != nil {
		_ = ln.Close()
	}
}

func (m *Manager) Shutdown(ctx context.Context) {
	m.mu.Lock()
	stopCh := m.cleanupStop
	m.cleanupStop = nil
	m.mu.Unlock()
	if stopCh != nil {
		close(stopCh)
	}
	m.CancelAllStreams()
	m.stopListener()
}

func (m *Manager) IsRunning() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.running
}

func (m *Manager) ClaimBaseURL() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.claimBaseURL
}

func (m *Manager) Config() Config {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cfg
}

func (m *Manager) Status(db *sql.DB) Status {
	m.mu.RLock()
	st := Status{
		Config:         m.cfg,
		Running:        m.running,
		BoundAddr:      m.boundAddr,
		ClaimBaseURL:   m.claimBaseURL,
		TLSFingerprint: m.tlsFingerprint,
		LastError:      m.lastError,
	}
	m.mu.RUnlock()

	ifaces, _ := ListPrivateInterfaces()
	st.Interfaces = ifaces
	if db != nil {
		if folder, err := util.GetCurrentFolder(db); err == nil {
			used, cnt, _ := StagingUsage(folder)
			st.StagingBytes = used
			st.StagingFiles = cnt
		}
	}
	return st
}

func (m *Manager) RegisterDirectSource(taskID int64, src DirectSource) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.canceledTasks, taskID)
	m.directSources[taskID] = src
}

func (m *Manager) GetDirectSource(taskID int64) (DirectSource, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	src, ok := m.directSources[taskID]
	return src, ok
}

func (m *Manager) HasDirectSource(taskID int64) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, ok := m.directSources[taskID]
	return ok
}

func (m *Manager) RemoveDirectSource(taskID int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.directSources, taskID)
}

func (m *Manager) RegisterActiveStream(code string, taskID int64, cancel context.CancelFunc) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.activeStreams[code] = cancel
	m.activeStreams[fmt.Sprintf("task:%d", taskID)] = cancel
}

func (m *Manager) UnregisterActiveStream(code string, taskID int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.activeStreams, code)
	delete(m.activeStreams, fmt.Sprintf("task:%d", taskID))
}

func (m *Manager) CancelStreamByCode(code string) {
	m.mu.Lock()
	cancel := m.activeStreams[code]
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (m *Manager) CancelDirectTask(db *sql.DB, taskID int64) bool {
	tk, err := task.GetTask(db, int(taskID))
	if err != nil || tk.EffectiveDeliveryMode() != "direct" {
		return false
	}
	m.mu.Lock()
	m.canceledTasks[taskID] = true
	cancel := m.activeStreams[fmt.Sprintf("task:%d", taskID)]
	delete(m.directSources, taskID)
	m.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	_, _ = db.Exec(`UPDATE lan_claim SET status = 'revoked', download_token = '' WHERE task_id = ? AND status IN ('active', 'confirmed', 'streaming', 'interrupted')`, taskID)
	_ = task.UpdateTaskStatusAndStage(db, taskID, "canceled", "revoked", 0, "任务已取消")
	return true
}

func (m *Manager) WasTaskCanceled(taskID int64) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.canceledTasks[taskID]
}

func (m *Manager) CancelAllStreams() {
	m.mu.Lock()
	cancels := make([]context.CancelFunc, 0, len(m.activeStreams))
	for _, fn := range m.activeStreams {
		if fn != nil {
			cancels = append(cancels, fn)
		}
	}
	m.mu.Unlock()
	for _, fn := range cancels {
		fn()
	}
}

func (m *Manager) checkRateLimited(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.failLimits[host]
	if !ok {
		return false
	}
	if time.Since(entry.windowStart) > time.Minute {
		delete(m.failLimits, host)
		return false
	}
	return entry.fails >= 20
}

func (m *Manager) recordFailure(remoteAddr string) {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.failLimits[host]
	if !ok || time.Since(entry.windowStart) > time.Minute {
		m.failLimits[host] = &rateEntry{fails: 1, windowStart: time.Now()}
		return
	}
	entry.fails++
}

func (m *Manager) protectLAN(boundAddr string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !IsAllowedRemoteAddr(r.RemoteAddr) {
			http.Error(w, "仅允许同局域网私网设备访问", http.StatusForbidden)
			return
		}
		if r.Host != boundAddr {
			http.Error(w, "无效的访问主机", http.StatusForbidden)
			return
		}
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "不允许跨站请求", http.StatusForbidden)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			parsed, err := url.Parse(origin)
			if err != nil || parsed.Host != r.Host || (parsed.Scheme != "http" && parsed.Scheme != "https") {
				http.Error(w, "不允许跨站请求", http.StatusForbidden)
				return
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		next.ServeHTTP(w, r)
	})
}

func (m *Manager) routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/claim", m.handleClaimPage)
	mux.HandleFunc("/claim/api/info", m.handleClaimInfo)
	mux.HandleFunc("/claim/api/confirm", m.handleClaimConfirm)
	mux.HandleFunc("/claim/api/download", m.handleClaimDownload)
	mux.HandleFunc("/claim/api/status", m.handleClaimStatus)
	return mux
}

// RoutesForTest exposes the protected LAN handler for unit/integration tests without opening a TCP socket.
func (m *Manager) RoutesForTest(boundAddr string) http.Handler {
	return m.protectLAN(boundAddr, m.routes())
}

func (m *Manager) handleClaimPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(claimPageHTML))
}

func (m *Manager) handleClaimInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		util.Res{Success: false, Message: "不支持的请求方法"}.Write(w)
		return
	}
	if m.checkRateLimited(r.RemoteAddr) {
		http.Error(w, "尝试过于频繁，请稍后再试", http.StatusTooManyRequests)
		return
	}
	m.mu.RLock()
	db := m.db
	baseURL := m.claimBaseURL
	m.mu.RUnlock()
	if db == nil {
		util.Res{Success: false, Message: "服务未就绪"}.Write(w)
		return
	}
	c, err := GetClaimByCode(db, r.URL.Query().Get("code"), baseURL)
	if err != nil {
		m.recordFailure(r.RemoteAddr)
		util.Res{Success: false, Message: err.Error()}.Write(w)
		return
	}
	util.Res{Success: true, Data: c}.Write(w)
}

func (m *Manager) handleClaimConfirm(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		util.Res{Success: false, Message: "不支持的请求方法"}.Write(w)
		return
	}
	if m.checkRateLimited(r.RemoteAddr) {
		http.Error(w, "尝试过于频繁，请稍后再试", http.StatusTooManyRequests)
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
	m.mu.RLock()
	db := m.db
	baseURL := m.claimBaseURL
	m.mu.RUnlock()
	if db == nil {
		util.Res{Success: false, Message: "服务未就绪"}.Write(w)
		return
	}
	c, err := ConfirmClaim(db, body.Code, baseURL)
	if err != nil {
		m.recordFailure(r.RemoteAddr)
		util.Res{Success: false, Message: err.Error()}.Write(w)
		return
	}
	dlURL := fmt.Sprintf("/claim/api/download?code=%s&token=%s", url.QueryEscape(c.Code), url.QueryEscape(c.DownloadToken))
	util.Res{
		Success: true,
		Data: map[string]any{
			"claim":       c,
			"downloadUrl": dlURL,
		},
	}.Write(w)
}

func (m *Manager) handleClaimStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		util.Res{Success: false, Message: "不支持的请求方法"}.Write(w)
		return
	}
	m.mu.RLock()
	db := m.db
	baseURL := m.claimBaseURL
	m.mu.RUnlock()
	if db == nil {
		util.Res{Success: false, Message: "服务未就绪"}.Write(w)
		return
	}
	c, err := GetClaimByCode(db, r.URL.Query().Get("code"), baseURL)
	if err != nil {
		util.Res{Success: false, Message: err.Error()}.Write(w)
		return
	}
	util.Res{Success: true, Data: c}.Write(w)
}

func (m *Manager) handleClaimDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "不支持的请求方法", http.StatusMethodNotAllowed)
		return
	}
	m.mu.RLock()
	db := m.db
	m.mu.RUnlock()
	if db == nil {
		http.Error(w, "服务未就绪", http.StatusServiceUnavailable)
		return
	}
	code := r.URL.Query().Get("code")
	token := r.URL.Query().Get("token")
	c, err := GetClaimByCode(db, code, "")
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	if c.Status == "revoked" || c.Status == "expired" || !TokensEqual(c.DownloadToken, token) {
		http.Error(w, "领取令牌无效、已过期或已撤销", http.StatusForbidden)
		return
	}
	if !c.CanDownload {
		http.Error(w, c.StatusReason, http.StatusConflict)
		return
	}

	tk, gerr := task.GetTask(db, int(c.TaskID))
	if gerr != nil {
		http.Error(w, "关联任务不存在", http.StatusNotFound)
		return
	}

	if c.Mode == "staged" {
		path, perr := CheckedStagedFilePath(tk)
		if perr != nil {
			http.Error(w, perr.Error(), http.StatusNotFound)
			return
		}
		f, oerr := os.Open(path)
		if oerr != nil {
			http.Error(w, "无法读取暂存文件", http.StatusNotFound)
			return
		}
		defer f.Close()
		info, serr := f.Stat()
		if serr != nil {
			http.Error(w, "无法读取文件信息", http.StatusInternalServerError)
			return
		}
		safeName := util.FilterFileName(tk.Title) + tk.EffectiveOutputExt()
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename*=UTF-8''%s", url.PathEscape(safeName)))
		http.ServeContent(w, r, filepath.Base(path), info.ModTime(), f)
		return
	}

	// Direct mode: stream bounded from upstream without touching disk.
	src, ok := m.GetDirectSource(tk.ID)
	if !ok {
		http.Error(w, "直传源地址已失效", http.StatusGone)
		return
	}
	sessdata, _ := bilibili.GetSessdata(db)
	client := &bilibili.BiliClient{SESSDATA: sessdata, Context: r.Context()}
	StreamDirect(w, r, client, db, tk.ID, c.Code, src)
}
