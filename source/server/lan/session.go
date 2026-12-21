package lan

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
)

const (
	LANSessionCookieName = "kamiyadown_lan_sid"
	lanSessionMaxCount   = 32
	lanSessionTTL        = 12 * time.Hour
	lanSessionIdleTTL    = 2 * time.Hour
)

type LANSession struct {
	ID        string `json:"id"`
	RemoteIP  string `json:"remoteIp"`
	Label     string `json:"label"`
	CSRFToken string `json:"-"`
	ExpiresAt string `json:"expiresAt"`
	CreatedAt string `json:"createdAt"`
	LastSeen  string `json:"lastSeen"`
}

var allowLoopbackMedia atomic.Bool

// SetAllowLoopbackMedia enables loopback media URLs solely for isolated local synthetic tests.
func SetAllowLoopbackMedia(allow bool) {
	allowLoopbackMedia.Store(allow)
}

func AllowLoopbackMedia() bool {
	return allowLoopbackMedia.Load()
}

func randomHexToken(numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func hashSessionToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func CSRFMatch(expected, actual string) bool {
	if expected == "" || actual == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(expected), []byte(actual)) == 1
}

// CreateLANSession creates a bounded, IP-bound LAN workbench session after explicit human consent.
func (m *Manager) CreateLANSession(db *sql.DB, remoteAddr, rawLabel string, now time.Time) (LANSession, string, error) {
	if db == nil {
		return LANSession{}, "", errors.New("服务未就绪")
	}
	if !IsAllowedRemoteAddr(remoteAddr) {
		return LANSession{}, "", errors.New("仅允许同局域网私网设备接入")
	}
	ip := remoteHostIP(remoteAddr)
	if ip == "" {
		return LANSession{}, "", errors.New("无法识别客户端地址")
	}
	m.PruneExpiredLANSessions(db, now)

	// Enforce bounded session cap (evict oldest idle entry if full).
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM lan_session`).Scan(&count); err == nil && count >= lanSessionMaxCount {
		_, _ = db.Exec(`DELETE FROM lan_session WHERE id IN (SELECT id FROM lan_session ORDER BY last_seen ASC LIMIT ?)`, count-lanSessionMaxCount+1)
	}

	sid, err := randomHexToken(12)
	if err != nil {
		return LANSession{}, "", err
	}
	rawTok, err := randomHexToken(32)
	if err != nil {
		return LANSession{}, "", err
	}
	csrfTok, err := randomHexToken(24)
	if err != nil {
		return LANSession{}, "", err
	}
	label := sanitizeDeviceLabel(rawLabel)
	nowUTC := now.UTC()
	nowStr := nowUTC.Format(time.RFC3339)
	expStr := nowUTC.Add(lanSessionTTL).Format(time.RFC3339)

	_, err = db.Exec(`INSERT INTO lan_session(id, token_hash, csrf_token, remote_ip, label, expires_at, created_at, last_seen) VALUES(?, ?, ?, ?, ?, ?, ?, ?)`,
		sid, hashSessionToken(rawTok), csrfTok, ip, label, expStr, nowStr, nowStr,
	)
	if err != nil {
		return LANSession{}, "", err
	}
	return LANSession{
		ID:        sid,
		RemoteIP:  ip,
		Label:     label,
		CSRFToken: csrfTok,
		ExpiresAt: expStr,
		CreatedAt: nowStr,
		LastSeen:  nowStr,
	}, rawTok, nil
}

// AuthenticateLANSession verifies the HttpOnly session cookie, remote IP binding, and TTL/idle expiry.
func (m *Manager) AuthenticateLANSession(db *sql.DB, r *http.Request, now time.Time) (LANSession, bool) {
	if db == nil {
		return LANSession{}, false
	}
	cookie, err := r.Cookie(LANSessionCookieName)
	if err != nil || strings.TrimSpace(cookie.Value) == "" {
		return LANSession{}, false
	}
	ip := remoteHostIP(r.RemoteAddr)
	if ip == "" || !IsAllowedRemoteAddr(r.RemoteAddr) {
		return LANSession{}, false
	}
	hash := hashSessionToken(strings.TrimSpace(cookie.Value))
	var s LANSession
	var storedHash string
	err = db.QueryRow(`SELECT id, token_hash, csrf_token, remote_ip, label, expires_at, created_at, last_seen FROM lan_session WHERE token_hash = ?`, hash).
		Scan(&s.ID, &storedHash, &s.CSRFToken, &s.RemoteIP, &s.Label, &s.ExpiresAt, &s.CreatedAt, &s.LastSeen)
	if err != nil {
		return LANSession{}, false
	}
	if subtle.ConstantTimeCompare([]byte(storedHash), []byte(hash)) != 1 {
		return LANSession{}, false
	}
	if s.RemoteIP != ip {
		return LANSession{}, false
	}
	nowUTC := now.UTC()
	exp, perr := time.Parse(time.RFC3339, s.ExpiresAt)
	if perr != nil || nowUTC.After(exp) {
		_ = m.DeleteLANSession(db, s.ID)
		return LANSession{}, false
	}
	if last, lerr := time.Parse(time.RFC3339, s.LastSeen); lerr == nil && nowUTC.Sub(last) > lanSessionIdleTTL {
		_ = m.DeleteLANSession(db, s.ID)
		return LANSession{}, false
	}
	newSeen := nowUTC.Format(time.RFC3339)
	s.LastSeen = newSeen
	_, _ = db.Exec(`UPDATE lan_session SET last_seen = ? WHERE id = ?`, newSeen, s.ID)
	return s, true
}

func (m *Manager) DeleteLANSession(db *sql.DB, sessionID string) error {
	if db == nil || sessionID == "" {
		return nil
	}
	_, err := db.Exec(`DELETE FROM lan_session WHERE id = ?`, sessionID)
	return err
}

func (m *Manager) RevokeAllLANSessions(db *sql.DB) (int64, error) {
	if db == nil {
		return 0, nil
	}
	res, err := db.Exec(`DELETE FROM lan_session`)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

func (m *Manager) PruneExpiredLANSessions(db *sql.DB, now time.Time) {
	if db == nil {
		return
	}
	nowUTC := now.UTC()
	nowStr := nowUTC.Format(time.RFC3339)
	idleStr := nowUTC.Add(-lanSessionIdleTTL).Format(time.RFC3339)
	_, _ = db.Exec(`DELETE FROM lan_session WHERE expires_at < ? OR last_seen < ?`, nowStr, idleStr)
}

func (m *Manager) CountActiveLANSessions(db *sql.DB) int {
	if db == nil {
		return 0
	}
	m.PruneExpiredLANSessions(db, time.Now().UTC())
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM lan_session`).Scan(&count); err != nil {
		return 0
	}
	return count
}

func (m *Manager) DB() *sql.DB {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.db
}

func (m *Manager) CheckRateLimited(remoteAddr string) bool {
	return m.checkRateLimited(remoteAddr)
}

func (m *Manager) RecordFailure(remoteAddr string) {
	m.recordFailure(remoteAddr)
}

func hostMatchesSuffix(host string, suffixes ...string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	for _, s := range suffixes {
		if h == s || strings.HasSuffix(h, "."+s) {
			return true
		}
	}
	return false
}

// IsAllowedLANMediaURL restricts LAN-initiated downloads to supported Bilibili media CDNs,
// preventing arbitrary LAN/SSRF proxying. Loopback is allowed ONLY when explicitly enabled for synthetic tests.
func IsAllowedLANMediaURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return false
	}
	host := u.Hostname()
	if host == "" {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsLoopback() && AllowLoopbackMedia() {
			return true
		}
		return false
	}
	if strings.EqualFold(host, "localhost") && AllowLoopbackMedia() {
		return true
	}
	return hostMatchesSuffix(host,
		"bilivideo.com",
		"bilivideo.cn",
		"hdslb.com",
		"akamaized.net",
		"bilibili.com",
	)
}

// IsAllowedLANRedirectURL restricts redirect resolution on LAN strictly to Bilibili short links.
func IsAllowedLANRedirectURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return false
	}
	return hostMatchesSuffix(u.Hostname(), "b23.tv", "bilibili.com")
}
