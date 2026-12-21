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
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"kamiyadown/bilibili"
	"kamiyadown/util"
)

const (
	defaultMaxConcurrentTransfers = 6
	statusCacheTTL                = 3 * time.Second
	maxRateLimitEntries           = 1024
	canceledTaskTTL               = time.Hour
)

type Status struct {
	Config                 Config            `json:"config"`
	Running                bool              `json:"running"`
	BoundAddr              string            `json:"boundAddr,omitempty"`
	ClaimBaseURL           string            `json:"claimBaseUrl,omitempty"`
	TLSFingerprint         string            `json:"tlsFingerprint,omitempty"`
	LastError              string            `json:"lastError,omitempty"`
	Interfaces             []InterfaceOption `json:"interfaces"`
	ActiveInterface        *InterfaceOption  `json:"activeInterface,omitempty"`
	StagingBytes           int64             `json:"stagingBytes"`
	StagingFiles           int               `json:"stagingFiles"`
	ActiveConnections      int               `json:"activeConnections"`
	ActiveTransfers        int               `json:"activeTransfers"`
	ActiveDirect           int               `json:"activeDirect"`
	ActiveStaged           int               `json:"activeStaged"`
	MaxConcurrentTransfers int               `json:"maxConcurrentTransfers"`
	TransferStatus         string            `json:"transferStatus"`
	DirectBufferInUseBytes int64                  `json:"directBufferInUseBytes"`
	DirectBufferCapBytes   int64                  `json:"directBufferCapBytes"`
	DirectBufferChunkBytes int                    `json:"directBufferChunkBytes"`
	ClaimEntryURL          string                 `json:"claimEntryUrl,omitempty"`
	WorkbenchEntryURL      string                 `json:"workbenchEntryUrl,omitempty"`
	ActiveSessions         int                    `json:"activeSessions"`
	ServiceDiscovery       ServiceDiscoveryStatus `json:"serviceDiscovery"`
	DiscoveredDevices      []DiscoveredDevice     `json:"discoveredDevices"`
	UpdatedAt              string                 `json:"updatedAt"`
}

type tcpNoDelayListener struct {
	net.Listener
}

func (l tcpNoDelayListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		if tc, ok := c.(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
			_ = tc.SetKeepAlive(true)
			_ = tc.SetKeepAlivePeriod(30 * time.Second)
		}
	}
	return c, err
}

type rateEntry struct {
	fails       int
	windowStart time.Time
}

type activeTransfer struct {
	id        uint64
	code      string
	taskID    int64
	mode      string // direct | staged
	cancel    context.CancelFunc
	bytesSent atomic.Int64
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
	srvCancel      context.CancelFunc
	cleanupStop    chan struct{}

	directSources   map[int64]DirectSource
	nextTransferID  uint64
	activeTransfers map[uint64]*activeTransfer
	canceledTasks   map[int64]time.Time
	failLimits      map[string]*rateEntry

	// Short-TTL caches to avoid hammering OS NIC queries & disk WalkDir on frequent status polls.
	cachedIfaces   []InterfaceOption
	ifacesCachedAt time.Time
	cachedStageDir string
	cachedStageB   int64
	cachedStageN   int
	stageCachedAt  time.Time

	transferSem  *util.Semaphore
	activeConns  atomic.Int64
	discovery    *DiscoveryRegistry
	mdns         *mdnsAdvertiser
	workbenchAPI http.Handler
	staticDir    string
}

func (m *Manager) SetWorkbenchHandlers(api http.Handler, staticDir string) {
	m.mu.Lock()
	m.workbenchAPI = api
	m.staticDir = staticDir
	m.mu.Unlock()
}

var GlobalManager = &Manager{
	cfg:             DefaultConfig(),
	directSources:   make(map[int64]DirectSource),
	activeTransfers: make(map[uint64]*activeTransfer),
	canceledTasks:   make(map[int64]time.Time),
	failLimits:      make(map[string]*rateEntry),
	transferSem:     util.NewSemaphore(defaultMaxConcurrentTransfers),
	discovery:       NewDiscoveryRegistry(),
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
				m.sweepMaps()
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

func (m *Manager) sweepMaps() {
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	for host, entry := range m.failLimits {
		if now.Sub(entry.windowStart) > time.Minute {
			delete(m.failLimits, host)
		}
	}
	for id, ts := range m.canceledTasks {
		if now.Sub(ts) > canceledTaskTTL {
			delete(m.canceledTasks, id)
		}
	}
	if m.discovery != nil {
		m.discovery.SweepExpired(now)
	}
	if m.db != nil {
		m.PruneExpiredLANSessions(m.db, now.UTC())
	}
}

func (m *Manager) SetMaxConcurrentTransfers(n int) {
	if n < 1 {
		n = 1
	}
	m.transferSem.SetLimit(n)
}

func (m *Manager) InvalidateStagingCache() {
	m.mu.Lock()
	m.stageCachedAt = time.Time{}
	m.mu.Unlock()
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
	lc := net.ListenConfig{KeepAlive: 30 * time.Second}
	ln, err := lc.Listen(context.Background(), "tcp", addr)
	if err != nil {
		m.mu.Lock()
		m.lastError = fmt.Sprintf("无法监听 %s：%v", addr, err)
		m.mu.Unlock()
		return err
	}
	ln = tcpNoDelayListener{Listener: ln}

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

	srvCtx, srvCancel := context.WithCancel(context.Background())
	baseURL := fmt.Sprintf("%s://%s", scheme, addr)
	handler := m.protectLAN(addr, m.routes())
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 16,
		BaseContext: func(net.Listener) context.Context {
			return srvCtx
		},
		ConnState: func(_ net.Conn, state http.ConnState) {
			switch state {
			case http.StateNew:
				m.activeConns.Add(1)
			case http.StateClosed, http.StateHijacked:
				if m.activeConns.Add(-1) < 0 {
					m.activeConns.Store(0)
				}
			}
		},
	}

	mdns := startMDNSAdvertiser(cfg.BindIP, cfg.Port, cfg.UseTLS)

	m.mu.Lock()
	m.ln = ln
	m.srv = srv
	m.srvCancel = srvCancel
	m.mdns = mdns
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
	srvCancel := m.srvCancel
	mdns := m.mdns
	m.srv = nil
	m.ln = nil
	m.srvCancel = nil
	m.mdns = nil
	m.running = false
	m.boundAddr = ""
	m.claimBaseURL = ""
	m.tlsFingerprint = ""
	m.mu.Unlock()

	if mdns != nil {
		mdns.Stop()
	}
	if m.discovery != nil {
		m.discovery.Clear()
	}
	if srvCancel != nil {
		srvCancel()
	}
	m.CancelAllStreams()

	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = srv.Shutdown(ctx)
		cancel()
	} else if ln != nil {
		_ = ln.Close()
	}
	m.activeConns.Store(0)
}

func (m *Manager) Shutdown(ctx context.Context) {
	m.mu.Lock()
	stopCh := m.cleanupStop
	m.cleanupStop = nil
	m.mu.Unlock()
	if stopCh != nil {
		close(stopCh)
	}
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

func (m *Manager) getInterfacesCached(forceRefresh bool) []InterfaceOption {
	m.mu.RLock()
	if !forceRefresh && len(m.cachedIfaces) > 0 && time.Since(m.ifacesCachedAt) < statusCacheTTL {
		out := make([]InterfaceOption, len(m.cachedIfaces))
		copy(out, m.cachedIfaces)
		m.mu.RUnlock()
		return out
	}
	m.mu.RUnlock()

	ifaces, _ := ListPrivateInterfaces()
	m.mu.Lock()
	m.cachedIfaces = make([]InterfaceOption, len(ifaces))
	copy(m.cachedIfaces, ifaces)
	m.ifacesCachedAt = time.Now()
	m.mu.Unlock()
	return ifaces
}

func (m *Manager) getStagingUsageCached(folder string, forceRefresh bool) (int64, int) {
	m.mu.RLock()
	if !forceRefresh && m.cachedStageDir == folder && !m.stageCachedAt.IsZero() && time.Since(m.stageCachedAt) < statusCacheTTL {
		used, cnt := m.cachedStageB, m.cachedStageN
		m.mu.RUnlock()
		return used, cnt
	}
	m.mu.RUnlock()

	used, cnt, _ := StagingUsage(folder)
	m.mu.Lock()
	m.cachedStageDir = folder
	m.cachedStageB = used
	m.cachedStageN = cnt
	m.stageCachedAt = time.Now()
	m.mu.Unlock()
	return used, cnt
}

func (m *Manager) Status(db *sql.DB) Status {
	return m.StatusWithOptions(db, false)
}

func (m *Manager) StatusWithOptions(db *sql.DB, forceRefresh bool) Status {
	m.mu.RLock()
	st := Status{
		Config:                 m.cfg,
		Running:                m.running,
		BoundAddr:              m.boundAddr,
		ClaimBaseURL:           m.claimBaseURL,
		TLSFingerprint:         m.tlsFingerprint,
		LastError:              m.lastError,
		MaxConcurrentTransfers: m.transferSem.Limit(),
		DirectBufferInUseBytes: GlobalDirectBufferBudget.InUseBytes(),
		DirectBufferCapBytes:   GlobalDirectBufferBudget.CapBytes(),
		DirectBufferChunkBytes: DirectBufferBytes,
		UpdatedAt:              time.Now().UTC().Format(time.RFC3339),
	}
	for _, tr := range m.activeTransfers {
		st.ActiveTransfers++
		if tr.mode == "direct" {
			st.ActiveDirect++
		} else {
			st.ActiveStaged++
		}
	}
	mdns := m.mdns
	m.mu.RUnlock()

	if st.Running && st.ClaimBaseURL != "" {
		st.ClaimEntryURL = st.ClaimBaseURL + "/claim"
		st.WorkbenchEntryURL = st.ClaimBaseURL + "/"
	}
	if db != nil {
		st.ActiveSessions = m.CountActiveLANSessions(db)
	}
	if mdns != nil {
		st.ServiceDiscovery = mdns.Status()
	} else {
		st.ServiceDiscovery = ServiceDiscoveryStatus{
			Protocol:    "mDNS / DNS-SD",
			ServiceType: mdnsServiceType,
			Active:      false,
			Reason:      "局域网托管未启用；开启并绑定私网地址后启用被动 mDNS 服务发现。",
		}
	}
	if m.discovery != nil {
		st.DiscoveredDevices = m.discovery.ListDevices(time.Now())
	} else {
		st.DiscoveredDevices = []DiscoveredDevice{}
	}

	st.ActiveConnections = int(m.activeConns.Load())
	switch {
	case !st.Running:
		st.TransferStatus = "未启用"
	case st.ActiveTransfers > 0:
		st.TransferStatus = fmt.Sprintf("传输中（直传 %d / 暂存 %d）", st.ActiveDirect, st.ActiveStaged)
	default:
		st.TransferStatus = "空闲"
	}

	ifaces := m.getInterfacesCached(forceRefresh)
	st.Interfaces = ifaces
	targetIP := st.Config.BindIP
	if st.Running && st.BoundAddr != "" {
		if host, _, err := net.SplitHostPort(st.BoundAddr); err == nil {
			targetIP = host
		}
	}
	for i := range ifaces {
		if ifaces[i].IP == targetIP {
			cp := ifaces[i]
			st.ActiveInterface = &cp
			break
		}
	}
	if st.ActiveInterface == nil && len(ifaces) > 0 {
		cp := ifaces[0]
		st.ActiveInterface = &cp
	}

	if db != nil {
		if folder, err := util.GetCurrentFolder(db); err == nil {
			used, cnt := m.getStagingUsageCached(folder, forceRefresh)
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

func (m *Manager) UpdateDirectSourceMeta(taskID int64, etag, lastMod string, totalBytes int64, resumable bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	src, ok := m.directSources[taskID]
	if !ok {
		return
	}
	if etag != "" {
		src.ETag = etag
	}
	if lastMod != "" {
		src.LastModified = lastMod
	}
	if totalBytes > 0 {
		src.TotalBytes = totalBytes
	}
	r := resumable
	src.KnownResumable = &r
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

func (m *Manager) registerActiveTransfer(code string, taskID int64, mode string, cancel context.CancelFunc, rejectDuplicateCode bool) (*activeTransfer, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if rejectDuplicateCode {
		for _, tr := range m.activeTransfers {
			if tr.code == code && tr.mode == "direct" {
				return nil, false
			}
		}
	}
	m.nextTransferID++
	tr := &activeTransfer{
		id:     m.nextTransferID,
		code:   code,
		taskID: taskID,
		mode:   mode,
		cancel: cancel,
	}
	m.activeTransfers[tr.id] = tr
	return tr, true
}

func (m *Manager) unregisterActiveTransfer(id uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.activeTransfers, id)
}

func (m *Manager) ActiveTransferBytes(code string) (int64, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var best int64
	found := false
	for _, tr := range m.activeTransfers {
		if tr.code == code {
			found = true
			if v := tr.bytesSent.Load(); v > best {
				best = v
			}
		}
	}
	return best, found
}

func (m *Manager) CancelStreamByCode(code string) {
	m.mu.Lock()
	var cancels []context.CancelFunc
	for _, tr := range m.activeTransfers {
		if tr.code == code && tr.cancel != nil {
			cancels = append(cancels, tr.cancel)
		}
	}
	m.mu.Unlock()
	for _, fn := range cancels {
		fn()
	}
}

func (m *Manager) CancelStreamsByTask(taskID int64) {
	m.mu.Lock()
	var cancels []context.CancelFunc
	for _, tr := range m.activeTransfers {
		if tr.taskID == taskID && tr.cancel != nil {
			cancels = append(cancels, tr.cancel)
		}
	}
	m.mu.Unlock()
	for _, fn := range cancels {
		fn()
	}
}

func (m *Manager) CancelDirectTask(db *sql.DB, taskID int64) bool {
	var deliveryMode string
	if err := db.QueryRow(`SELECT COALESCE(delivery_mode,'') FROM task WHERE id = ?`, taskID).Scan(&deliveryMode); err != nil || deliveryMode != "direct" {
		return false
	}
	m.mu.Lock()
	m.canceledTasks[taskID] = time.Now()
	var cancels []context.CancelFunc
	for _, tr := range m.activeTransfers {
		if tr.taskID == taskID && tr.cancel != nil {
			cancels = append(cancels, tr.cancel)
		}
	}
	delete(m.directSources, taskID)
	m.mu.Unlock()

	for _, fn := range cancels {
		fn()
	}
	_, _ = db.Exec(`UPDATE lan_claim SET status = 'revoked', download_token = '' WHERE task_id = ? AND status IN ('active', 'confirmed', 'streaming', 'interrupted')`, taskID)
	_, _ = db.Exec(`UPDATE task SET status = 'canceled', stage_status = 'revoked', stage_bytes = 0, error_message = '任务已取消' WHERE id = ?`, taskID)
	return true
}

func (m *Manager) WasTaskCanceled(taskID int64) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, ok := m.canceledTasks[taskID]
	return ok
}

func (m *Manager) CancelAllStreams() {
	m.mu.Lock()
	cancels := make([]context.CancelFunc, 0, len(m.activeTransfers))
	for _, tr := range m.activeTransfers {
		if tr.cancel != nil {
			cancels = append(cancels, tr.cancel)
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
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.failLimits[host]
	if !ok || now.Sub(entry.windowStart) > time.Minute {
		if len(m.failLimits) >= maxRateLimitEntries {
			for k, v := range m.failLimits {
				if now.Sub(v.windowStart) > time.Minute {
					delete(m.failLimits, k)
				}
			}
			if len(m.failLimits) >= maxRateLimitEntries {
				return
			}
		}
		m.failLimits[host] = &rateEntry{fails: 1, windowStart: now}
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
		allowedHost := false
		if r.Host == boundAddr {
			allowedHost = true
		} else {
			m.mu.RLock()
			mdns := m.mdns
			m.mu.RUnlock()
			if mdns != nil {
				if allowed := mdns.AllowedHost(); allowed != "" && strings.EqualFold(r.Host, allowed) {
					allowedHost = true
				}
			}
		}
		if !allowedHost {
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

func (m *Manager) Discovery() *DiscoveryRegistry {
	return m.discovery
}

func (m *Manager) DiscoveryStatus() ServiceDiscoveryStatus {
	m.mu.RLock()
	mdns := m.mdns
	m.mu.RUnlock()
	if mdns != nil {
		return mdns.Status()
	}
	return ServiceDiscoveryStatus{
		Protocol:    "mDNS / DNS-SD",
		ServiceType: mdnsServiceType,
		Active:      false,
		Reason:      "局域网托管未启用；开启并绑定私网地址后启用被动 mDNS 服务发现。",
	}
}

func (m *Manager) routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/claim", m.handleClaimPage)
	mux.HandleFunc("/claim/api/info", m.handleClaimInfo)
	mux.HandleFunc("/claim/api/confirm", m.handleClaimConfirm)
	mux.HandleFunc("/claim/api/download", m.handleClaimDownload)
	mux.HandleFunc("/claim/api/status", m.handleClaimStatus)
	mux.HandleFunc("/claim/api/presence/announce", m.handlePresenceAnnounce)
	mux.HandleFunc("/claim/api/presence/heartbeat", m.handlePresenceHeartbeat)
	mux.HandleFunc("/claim/api/presence/leave", m.handlePresenceLeave)
	mux.HandleFunc("/claim/api/presence/events", m.handlePresenceEvents)
	mux.HandleFunc("/api/", m.handleWorkbenchAPI)
	mux.HandleFunc("/", m.handleWorkbenchStatic)
	return mux
}

func (m *Manager) handleWorkbenchAPI(w http.ResponseWriter, r *http.Request) {
	m.mu.RLock()
	api := m.workbenchAPI
	m.mu.RUnlock()
	if api == nil {
		http.NotFound(w, r)
		return
	}
	http.StripPrefix("/api", api).ServeHTTP(w, r)
}

func (m *Manager) handleWorkbenchStatic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	m.mu.RLock()
	dir := m.staticDir
	m.mu.RUnlock()
	if dir == "" {
		http.Redirect(w, r, "/claim", http.StatusFound)
		return
	}
	clean := filepath.Clean(strings.TrimPrefix(r.URL.Path, "/"))
	if clean == "." || clean == "" || clean == "index.html" {
		w.Header().Set("Cache-Control", "no-store")
		http.ServeFile(w, r, filepath.Join(dir, "index.html"))
		return
	}
	if strings.Contains(clean, "..") || filepath.IsAbs(clean) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	target := filepath.Join(dir, clean)
	rel, err := filepath.Rel(dir, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	info, err := os.Stat(target)
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	http.ServeFile(w, r, target)
}

func (m *Manager) handlePresenceAnnounce(w http.ResponseWriter, r *http.Request) {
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
		SessionID  string `json:"sessionId"`
		Label      string `json:"label"`
		DeviceType string `json:"deviceType"`
		Willing    bool   `json:"willing"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		util.Res{Success: false, Message: "参数错误"}.Write(w)
		return
	}
	dev, err := m.discovery.Announce(body.SessionID, body.Label, body.DeviceType, r.RemoteAddr, body.Willing, time.Now())
	if err != nil {
		m.recordFailure(r.RemoteAddr)
		util.Res{Success: false, Message: err.Error()}.Write(w)
		return
	}
	// Return ONLY the caller's own session status — never expose other peers or host metadata.
	util.Res{Success: true, Data: map[string]any{
		"sessionId": dev.SessionID,
		"label":     dev.Label,
		"status":    dev.Status,
		"willing":   dev.Willing,
	}}.Write(w)
}

func (m *Manager) handlePresenceHeartbeat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		util.Res{Success: false, Message: "不支持的请求方法"}.Write(w)
		return
	}
	defer r.Body.Close()
	var body struct {
		SessionID string `json:"sessionId"`
		Willing   bool   `json:"willing"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&body); err != nil {
		util.Res{Success: false, Message: "参数错误"}.Write(w)
		return
	}
	offer, ok := m.discovery.Heartbeat(body.SessionID, r.RemoteAddr, body.Willing, time.Now())
	if !ok {
		util.Res{Success: false, Message: "会话已过期，请重新上线"}.Write(w)
		return
	}
	data := map[string]any{"ok": true}
	if offer != nil {
		data["handoff"] = offer
	}
	util.Res{Success: true, Data: data}.Write(w)
}

func (m *Manager) handlePresenceLeave(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		util.Res{Success: false, Message: "不支持的请求方法"}.Write(w)
		return
	}
	defer r.Body.Close()
	var body struct {
		SessionID string `json:"sessionId"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&body)
	if body.SessionID == "" {
		body.SessionID = r.URL.Query().Get("sessionId")
	}
	m.discovery.Leave(body.SessionID, r.RemoteAddr)
	util.Res{Success: true}.Write(w)
}

func (m *Manager) handlePresenceEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming unsupported", http.StatusInternalServerError)
		return
	}
	sid := r.URL.Query().Get("sessionId")
	ch, detach, attached := m.discovery.AttachSSE(sid, r.RemoteAddr, time.Now())
	if !attached {
		http.Error(w, "会话不存在或已过期", http.StatusNotFound)
		return
	}
	defer detach()

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	_, _ = fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	ping := time.NewTicker(10 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case offer, open := <-ch:
			if !open {
				return
			}
			payload, _ := json.Marshal(offer)
			_, _ = fmt.Fprintf(w, "event: handoff\ndata: %s\n\n", payload)
			flusher.Flush()
		case <-ping.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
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
	c, tk, err := getClaimWithTask(db, code, "")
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
	if tk == nil {
		http.Error(w, "关联任务不存在", http.StatusNotFound)
		return
	}

	// Enforce bounded concurrency / backpressure across active LAN transfers.
	waitCtx, waitCancel := context.WithTimeout(r.Context(), 2*time.Second)
	if serr := m.transferSem.AcquireContext(waitCtx); serr != nil {
		waitCancel()
		if r.Context().Err() != nil {
			return
		}
		w.Header().Set("Retry-After", "3")
		http.Error(w, "当前局域网并发传输已满，请稍后重试", http.StatusServiceUnavailable)
		return
	}
	waitCancel()
	defer m.transferSem.Release()

	reqCtx, reqCancel := context.WithCancel(r.Context())
	defer reqCancel()
	tr, ok := m.registerActiveTransfer(c.Code, tk.ID, c.Mode, reqCancel, c.Mode == "direct" && r.Method == http.MethodGet)
	if !ok {
		http.Error(w, "该直传领取码正在传输中，请勿重复并发拉取", http.StatusConflict)
		return
	}
	defer m.unregisterActiveTransfer(tr.id)

	if c.Mode == "staged" {
		if r.Method == http.MethodGet {
			UpdateClaimTransfer(db, c.Code, "streaming", 0, tk.StageBytes, true, "")
		}
		res := ServeStagedFile(w, r.WithContext(reqCtx), tk, StagedServeOptions{
			OnBytes: func(n int64) {
				tr.bytesSent.Store(n)
			},
		})
		if r.Method != http.MethodGet || res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusInternalServerError || res.StatusCode == http.StatusRequestedRangeNotSatisfiable {
			return
		}
		transferred := res.Start + res.Written
		if res.Err == nil && res.CompletedFile {
			UpdateClaimTransfer(db, c.Code, "completed", res.Total, res.Total, true, "")
			return
		}
		if res.Err == nil && res.StatusCode == http.StatusPartialContent {
			// Clean intermediate range chunk: keep confirmed/resumable for subsequent chunks.
			UpdateClaimTransfer(db, c.Code, "confirmed", transferred, res.Total, true, "")
			return
		}
		if isClaimOrTaskRevoked(db, c.Code, tk.ID) {
			UpdateClaimTransfer(db, c.Code, "revoked", transferred, res.Total, false, "领取码已撤销，暂存传输已中止")
			return
		}
		errMsg := "连接已断开"
		if res.Err != nil {
			errMsg = res.Err.Error()
		}
		UpdateClaimTransfer(db, c.Code, "interrupted", transferred, res.Total, true, fmt.Sprintf("暂存传输中断（已发送 %d 字节，支持 Range 断点续传）：%s", transferred, errMsg))
		return
	}

	// Direct mode: stream bounded from upstream (with optional FFmpeg streaming mux) without touching host disk.
	src, ok := m.GetDirectSource(tk.ID)
	if !ok {
		http.Error(w, "直传源地址已失效", http.StatusGone)
		return
	}
	sessdata, _ := bilibili.GetSessdata(db)
	client := &bilibili.BiliClient{SESSDATA: sessdata, Context: reqCtx}
	StreamDirect(w, r.WithContext(reqCtx), client, db, tk.ID, c.Code, src, &tr.bytesSent)
}
