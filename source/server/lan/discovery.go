package lan

import (
	"errors"
	"net"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	maxDiscoveredDevices = 64
	maxSessionsPerIP     = 4
	maxDeviceLabelRunes  = 32
)

var (
	presenceStaleAfter  = 25 * time.Second
	presenceExpireAfter = 60 * time.Second
)

type DiscoveredDevice struct {
	SessionID    string `json:"sessionId"`
	Label        string `json:"label"`
	DeviceType   string `json:"deviceType"` // mobile | tablet | desktop | browser
	RemoteIP     string `json:"remoteIp"`
	Status       string `json:"status"` // online | stale
	Willing      bool   `json:"willing"`
	SSEConnected bool   `json:"sseConnected"`
	FirstSeen    string `json:"firstSeen"`
	LastSeen     string `json:"lastSeen"`
}

type HandoffOffer struct {
	Code   string `json:"code"`
	SentAt string `json:"sentAt"`
}

type discoveryEntry struct {
	sessionID       string
	label           string
	deviceType      string
	remoteIP        string
	willing         bool
	sseConnected    bool
	sseDisconnected bool
	firstSeen       time.Time
	lastSeen        time.Time
	sseCh           chan HandoffOffer
	pendingOffer    *HandoffOffer
}

// DiscoveryRegistry tracks ephemeral browser sessions that explicitly opened /claim
// and opted in to receive offers. It never scans networks, stores persistent identity,
// or broadcasts claim credentials.
type DiscoveryRegistry struct {
	mu      sync.Mutex
	entries map[string]*discoveryEntry
}

func NewDiscoveryRegistry() *DiscoveryRegistry {
	return &DiscoveryRegistry{
		entries: make(map[string]*discoveryEntry),
	}
}

func sanitizeSessionID(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) < 8 || len(s) > 64 {
		return ""
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isOK := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_'
		if !isOK {
			return ""
		}
	}
	return s
}

func sanitizeDeviceLabel(raw string) string {
	var b strings.Builder
	count := 0
	for _, r := range strings.TrimSpace(raw) {
		if unicode.IsControl(r) {
			continue
		}
		if count >= maxDeviceLabelRunes {
			break
		}
		b.WriteRune(r)
		count++
	}
	out := strings.TrimSpace(b.String())
	if out == "" {
		return "浏览器设备"
	}
	return out
}

func normalizeDeviceType(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "mobile", "tablet", "desktop", "browser":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return "browser"
	}
}

func remoteHostIP(remoteAddr string) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(remoteAddr))
	if err != nil {
		host = strings.Trim(strings.TrimSpace(remoteAddr), "[]")
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return ""
	}
	if v4 := ip.To4(); v4 != nil {
		return v4.String()
	}
	return ip.String()
}

func (r *DiscoveryRegistry) pruneLocked(now time.Time) {
	for id, e := range r.entries {
		if now.Sub(e.lastSeen) >= presenceExpireAfter {
			if e.sseCh != nil {
				close(e.sseCh)
				e.sseCh = nil
			}
			delete(r.entries, id)
		}
	}
}

func (e *discoveryEntry) snapshot(now time.Time) DiscoveredDevice {
	status := "online"
	if now.Sub(e.lastSeen) >= presenceStaleAfter || !e.willing || e.sseDisconnected {
		status = "stale"
	}
	return DiscoveredDevice{
		SessionID:    e.sessionID,
		Label:        e.label,
		DeviceType:   e.deviceType,
		RemoteIP:     e.remoteIP,
		Status:       status,
		Willing:      e.willing,
		SSEConnected: e.sseConnected,
		FirstSeen:    e.firstSeen.UTC().Format(time.RFC3339),
		LastSeen:     e.lastSeen.UTC().Format(time.RFC3339),
	}
}

func (r *DiscoveryRegistry) Announce(rawSessionID, rawLabel, rawType, remoteAddr string, willing bool, now time.Time) (DiscoveredDevice, error) {
	sid := sanitizeSessionID(rawSessionID)
	if sid == "" {
		return DiscoveredDevice{}, errors.New("无效的会话标识")
	}
	ip := remoteHostIP(remoteAddr)
	if ip == "" || !IsAllowedRemoteAddr(remoteAddr) {
		return DiscoveredDevice{}, errors.New("仅允许局域网设备")
	}

	label := sanitizeDeviceLabel(rawLabel)
	devType := normalizeDeviceType(rawType)

	r.mu.Lock()
	defer r.mu.Unlock()
	r.pruneLocked(now)

	if existing, ok := r.entries[sid]; ok {
		if existing.remoteIP != ip {
			return DiscoveredDevice{}, errors.New("会话来源地址不匹配")
		}
		existing.label = label
		existing.deviceType = devType
		existing.willing = willing
		existing.sseDisconnected = false
		existing.lastSeen = now
		return existing.snapshot(now), nil
	}

	// Enforce per-IP session cap (evict oldest stale entry from the same IP if present).
	ipCount := 0
	var oldestStaleID string
	var oldestStaleAt time.Time
	for id, e := range r.entries {
		if e.remoteIP != ip {
			continue
		}
		ipCount++
		if now.Sub(e.lastSeen) >= presenceStaleAfter || !e.sseConnected {
			if oldestStaleID == "" || e.lastSeen.Before(oldestStaleAt) {
				oldestStaleID = id
				oldestStaleAt = e.lastSeen
			}
		}
	}
	if ipCount >= maxSessionsPerIP {
		if oldestStaleID != "" {
			if old := r.entries[oldestStaleID]; old.sseCh != nil {
				close(old.sseCh)
			}
			delete(r.entries, oldestStaleID)
		} else {
			return DiscoveredDevice{}, errors.New("同一设备打开的接收页过多")
		}
	}

	if len(r.entries) >= maxDiscoveredDevices {
		var oldestID string
		var oldestAt time.Time
		for id, e := range r.entries {
			if oldestID == "" || e.lastSeen.Before(oldestAt) {
				oldestID = id
				oldestAt = e.lastSeen
			}
		}
		if oldestID != "" {
			if old := r.entries[oldestID]; old.sseCh != nil {
				close(old.sseCh)
			}
			delete(r.entries, oldestID)
		}
	}

	entry := &discoveryEntry{
		sessionID:  sid,
		label:      label,
		deviceType: devType,
		remoteIP:   ip,
		willing:    willing,
		firstSeen:  now,
		lastSeen:   now,
	}
	r.entries[sid] = entry
	return entry.snapshot(now), nil
}

func (r *DiscoveryRegistry) Heartbeat(rawSessionID, remoteAddr string, willing bool, now time.Time) (*HandoffOffer, bool) {
	sid := sanitizeSessionID(rawSessionID)
	ip := remoteHostIP(remoteAddr)
	if sid == "" || ip == "" {
		return nil, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pruneLocked(now)
	e, ok := r.entries[sid]
	if !ok || e.remoteIP != ip {
		return nil, false
	}
	e.willing = willing
	e.sseDisconnected = false
	e.lastSeen = now
	var offer *HandoffOffer
	if e.pendingOffer != nil && e.willing {
		cp := *e.pendingOffer
		offer = &cp
		e.pendingOffer = nil
	}
	return offer, true
}

func (r *DiscoveryRegistry) Leave(rawSessionID, remoteAddr string) bool {
	sid := sanitizeSessionID(rawSessionID)
	ip := remoteHostIP(remoteAddr)
	if sid == "" || ip == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[sid]
	if !ok || e.remoteIP != ip {
		return false
	}
	if e.sseCh != nil {
		close(e.sseCh)
		e.sseCh = nil
	}
	delete(r.entries, sid)
	return true
}

func (r *DiscoveryRegistry) AttachSSE(rawSessionID, remoteAddr string, now time.Time) (<-chan HandoffOffer, func(), bool) {
	sid := sanitizeSessionID(rawSessionID)
	ip := remoteHostIP(remoteAddr)
	if sid == "" || ip == "" {
		return nil, nil, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pruneLocked(now)
	e, ok := r.entries[sid]
	if !ok || e.remoteIP != ip {
		return nil, nil, false
	}
	if e.sseCh != nil {
		close(e.sseCh)
	}
	ch := make(chan HandoffOffer, 2)
	e.sseCh = ch
	e.sseConnected = true
	e.sseDisconnected = false
	e.lastSeen = now
	if e.pendingOffer != nil && e.willing {
		ch <- *e.pendingOffer
		e.pendingOffer = nil
	}
	detach := func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		cur, exists := r.entries[sid]
		if !exists || cur.sseCh != ch {
			return
		}
		cur.sseCh = nil
		cur.sseConnected = false
		cur.sseDisconnected = true
		close(ch)
	}
	return ch, detach, true
}

func (r *DiscoveryRegistry) ListDevices(now time.Time) []DiscoveredDevice {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pruneLocked(now)
	out := make([]DiscoveredDevice, 0, len(r.entries))
	for _, e := range r.entries {
		out = append(out, e.snapshot(now))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Status != out[j].Status {
			return out[i].Status == "online"
		}
		if out[i].Willing != out[j].Willing {
			return out[i].Willing
		}
		return out[i].LastSeen > out[j].LastSeen
	})
	return out
}

func (r *DiscoveryRegistry) SweepExpired(now time.Time) {
	r.mu.Lock()
	r.pruneLocked(now)
	r.mu.Unlock()
}

func (r *DiscoveryRegistry) Clear() {
	r.mu.Lock()
	for id, e := range r.entries {
		if e.sseCh != nil {
			close(e.sseCh)
			e.sseCh = nil
		}
		delete(r.entries, id)
	}
	r.mu.Unlock()
}

// SendHandoffOffer delivers a single-task claim code ONLY to the selected online willing receiver.
// It never includes download tokens, never broadcasts to other peers, and never starts downloading.
func (r *DiscoveryRegistry) SendHandoffOffer(rawSessionID, rawCode string, now time.Time) (DiscoveredDevice, error) {
	sid := sanitizeSessionID(rawSessionID)
	code := NormalizeCode(rawCode)
	if sid == "" {
		return DiscoveredDevice{}, errors.New("目标设备会话无效")
	}
	if code == "" {
		return DiscoveredDevice{}, errors.New("领取码格式无效")
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.pruneLocked(now)
	e, ok := r.entries[sid]
	if !ok {
		return DiscoveredDevice{}, errors.New("目标接收页已离线或已过期，请改用二维码或领取码手工交接")
	}
	if !e.willing {
		return DiscoveredDevice{}, errors.New("目标设备当前未开启「愿意接收」，请对方开启或改用二维码交接")
	}
	if now.Sub(e.lastSeen) >= presenceStaleAfter || e.sseDisconnected {
		return DiscoveredDevice{}, errors.New("目标接收页暂时失联，请等待恢复在线或改用二维码/领取码手工交接")
	}

	offer := HandoffOffer{
		Code:   code,
		SentAt: now.UTC().Format(time.RFC3339),
	}
	if e.sseCh != nil {
		select {
		case e.sseCh <- offer:
			return e.snapshot(now), nil
		default:
			e.pendingOffer = &offer
			return e.snapshot(now), nil
		}
	}
	e.pendingOffer = &offer
	return e.snapshot(now), nil
}
