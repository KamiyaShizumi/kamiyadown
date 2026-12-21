package lan

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDiscoveryLifecycleDedupStaleRecoverExpire(t *testing.T) {
	reg := NewDiscoveryRegistry()
	t0 := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

	dev, err := reg.Announce("sess-alpha-0001", "Phone A", "mobile", "192.168.2.20:54321", true, t0)
	if err != nil {
		t.Fatalf("announce A: %v", err)
	}
	if dev.Status != "online" || !dev.Willing || dev.RemoteIP != "192.168.2.20" {
		t.Fatalf("unexpected dev snapshot: %+v", dev)
	}

	// Re-announcing same sessionId deduplicates and updates label/willing.
	dev2, err := reg.Announce("sess-alpha-0001", "Phone A Renamed", "mobile", "192.168.2.20:54322", true, t0.Add(5*time.Second))
	if err != nil {
		t.Fatalf("re-announce A: %v", err)
	}
	if dev2.Label != "Phone A Renamed" {
		t.Fatalf("expected updated label, got %q", dev2.Label)
	}
	if list := reg.ListDevices(t0.Add(5 * time.Second)); len(list) != 1 {
		t.Fatalf("expected 1 deduplicated device, got %d", len(list))
	}

	// Stale at >= 25s without heartbeat.
	if list := reg.ListDevices(t0.Add(31 * time.Second)); len(list) != 1 || list[0].Status != "stale" {
		t.Fatalf("expected stale device, got %+v", list)
	}

	// Recover via heartbeat.
	if _, ok := reg.Heartbeat("sess-alpha-0001", "192.168.2.20:54323", true, t0.Add(32*time.Second)); !ok {
		t.Fatalf("expected heartbeat to recover session")
	}
	if list := reg.ListDevices(t0.Add(32 * time.Second)); len(list) != 1 || list[0].Status != "online" {
		t.Fatalf("expected recovered online device, got %+v", list)
	}

	// Expire at >= 60s without heartbeat.
	if list := reg.ListDevices(t0.Add(93 * time.Second)); len(list) != 0 {
		t.Fatalf("expected expired device to be pruned, got %+v", list)
	}

	// Explicit leave removes session immediately.
	if _, err := reg.Announce("sess-leave-0001", "Tablet", "tablet", "192.168.2.21:40000", true, t0); err != nil {
		t.Fatalf("announce leave: %v", err)
	}
	// SSE disconnect flips status immediately to stale; heartbeat recovers to online.
	_, detachLeave, ok := reg.AttachSSE("sess-leave-0001", "192.168.2.21:40000", t0)
	if !ok {
		t.Fatalf("attach leave sse failed")
	}
	detachLeave()
	if list := reg.ListDevices(t0); len(list) != 1 || list[0].Status != "stale" {
		t.Fatalf("expected stale immediately after SSE detach, got %+v", list)
	}
	if _, ok := reg.Heartbeat("sess-leave-0001", "192.168.2.21:40000", true, t0.Add(time.Second)); !ok {
		t.Fatalf("expected heartbeat to recover after SSE detach")
	}
	if list := reg.ListDevices(t0.Add(time.Second)); len(list) != 1 || list[0].Status != "online" {
		t.Fatalf("expected online after heartbeat recovery, got %+v", list)
	}
	if !reg.Leave("sess-leave-0001", "192.168.2.21:40001") {
		t.Fatalf("expected leave to succeed")
	}
	if list := reg.ListDevices(t0); len(list) != 0 {
		t.Fatalf("expected 0 devices after leave, got %d", len(list))
	}

	// Per-IP cap rejects 5th active SSE/online session, allows evicting a stale one.
	for i := 0; i < maxSessionsPerIP; i++ {
		sid := "sess-cap-00000" + string(rune('a'+i))
		if _, err := reg.Announce(sid, "Tab", "desktop", "192.168.2.30:50000", true, t0); err != nil {
			t.Fatalf("announce %d: %v", i, err)
		}
		_, detach, ok := reg.AttachSSE(sid, "192.168.2.30:50000", t0)
		if !ok {
			t.Fatalf("attach sse %d failed", i)
		}
		defer detach()
	}
	if _, err := reg.Announce("sess-cap-00000x", "Tab 5", "desktop", "192.168.2.30:50000", true, t0.Add(time.Second)); err == nil {
		t.Fatalf("expected 5th active session from same IP to be rejected")
	}
}

func TestDiscoveryHandoffTargetedNoBroadcastAndNoAutoToken(t *testing.T) {
	reg := NewDiscoveryRegistry()
	t0 := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

	_, err := reg.Announce("sess-peer-aaaa1", "Peer A", "mobile", "192.168.2.20:10001", true, t0)
	if err != nil {
		t.Fatalf("announce A: %v", err)
	}
	_, err = reg.Announce("sess-peer-bbbb2", "Peer B", "mobile", "192.168.2.21:10002", true, t0)
	if err != nil {
		t.Fatalf("announce B: %v", err)
	}
	chA, detachA, ok := reg.AttachSSE("sess-peer-aaaa1", "192.168.2.20:10001", t0)
	if !ok {
		t.Fatalf("attach A failed")
	}
	defer detachA()
	chB, detachB, ok := reg.AttachSSE("sess-peer-bbbb2", "192.168.2.21:10002", t0)
	if !ok {
		t.Fatalf("attach B failed")
	}
	defer detachB()

	code := "ABCD-EFGH-JKLM-NPQR"
	if _, err := reg.SendHandoffOffer("sess-peer-aaaa1", code, t0.Add(time.Second)); err != nil {
		t.Fatalf("SendHandoffOffer A: %v", err)
	}

	select {
	case offer := <-chA:
		if offer.Code != code {
			t.Fatalf("unexpected code: %q", offer.Code)
		}
		raw, _ := json.Marshal(offer)
		if strings.Contains(strings.ToLower(string(raw)), "token") {
			t.Fatalf("handoff offer must never include download token: %s", raw)
		}
	case <-time.After(time.Second):
		t.Fatalf("expected offer on peer A channel")
	}

	select {
	case offer := <-chB:
		t.Fatalf("peer B must not receive A's handoff offer: %+v", offer)
	default:
	}

	// Reject stale or non-willing receiver.
	if _, err := reg.SendHandoffOffer("sess-peer-aaaa1", code, t0.Add(30*time.Second)); err == nil {
		t.Fatalf("expected stale session handoff to fail")
	}
	_, _ = reg.Announce("sess-peer-cccc3", "Peer C", "tablet", "192.168.2.22:10003", false, t0)
	if _, err := reg.SendHandoffOffer("sess-peer-cccc3", code, t0.Add(time.Second)); err == nil {
		t.Fatalf("expected non-willing session handoff to fail")
	}
}

func TestLANPresenceHTTPBoundary(t *testing.T) {
	mgr := &Manager{
		discovery: NewDiscoveryRegistry(),
	}
	handler := mgr.RoutesForTest("127.0.0.1:18615")

	// Reject wrong Host.
	req := httptest.NewRequest(http.MethodPost, "http://evil.example/claim/api/presence/announce",
		strings.NewReader(`{"sessionId":"sess-http-00001","label":"A","deviceType":"mobile","willing":true}`))
	req.RemoteAddr = "192.168.2.20:50000"
	req.Host = "evil.example"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for wrong Host, got %d", rec.Code)
	}

	// Reject cross-site Sec-Fetch-Site.
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18615/claim/api/presence/announce",
		strings.NewReader(`{"sessionId":"sess-http-00001","label":"A","deviceType":"mobile","willing":true}`))
	req.RemoteAddr = "192.168.2.20:50000"
	req.Host = "127.0.0.1:18615"
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-site request, got %d", rec.Code)
	}

	// Reject public remote IP.
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18615/claim/api/presence/announce",
		strings.NewReader(`{"sessionId":"sess-http-00001","label":"A","deviceType":"mobile","willing":true}`))
	req.RemoteAddr = "8.8.8.8:50000"
	req.Host = "127.0.0.1:18615"
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for public IP, got %d", rec.Code)
	}

	// Valid announce returns ONLY caller's own session fields.
	_, _ = mgr.discovery.Announce("sess-other-peer1", "SecretPeer", "desktop", "192.168.2.99:44444", true, time.Now())
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18615/claim/api/presence/announce",
		strings.NewReader(`{"sessionId":"sess-http-00001","label":"Phone","deviceType":"mobile","willing":true}`))
	req.RemoteAddr = "192.168.2.20:50000"
	req.Host = "127.0.0.1:18615"
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	body := rec.Body.String()
	for _, forbidden := range []string{"SecretPeer", "sess-other-peer1", "macAddress", "networkName", "linkSpeedDisplay", "ssid"} {
		if strings.Contains(strings.ToLower(body), strings.ToLower(forbidden)) {
			t.Fatalf("announce response leaked %q: %s", forbidden, body)
		}
	}
}

func TestMDNSAnnouncementNoSecretsAndLoopbackDisabled(t *testing.T) {
	loopAdv := startMDNSAdvertiser("127.0.0.1", 18615, false)
	st := loopAdv.Status()
	if st.Active {
		t.Fatalf("expected loopback mDNS to stay inactive")
	}
	if !strings.Contains(st.Reason, "127.0.0.1") {
		t.Fatalf("expected clear loopback reason, got %q", st.Reason)
	}
	if loopAdv.AllowedHost() != "" {
		t.Fatalf("expected empty AllowedHost when inactive")
	}

	adv := &mdnsAdvertiser{
		bindIP:       []byte{192, 168, 2, 15},
		port:         18621,
		scheme:       "http",
		hostFQDN:     "kamiyadown-test.local.",
		instanceName: "kamiyadown-test." + mdnsServiceType,
		status:       ServiceDiscoveryStatus{Active: true},
	}
	pkt := adv.buildAnnouncement(120)
	if len(pkt) < 12 {
		t.Fatalf("announcement too short")
	}
	if got := binary.BigEndian.Uint16(pkt[6:8]); got != 4 {
		t.Fatalf("expected 4 answers (PTR, SRV, TXT, A), got %d", got)
	}
	if !bytes.Contains(pkt, []byte("path=/claim")) || !bytes.Contains(pkt, []byte("scheme=http")) {
		t.Fatalf("expected path=/claim and scheme=http in TXT record")
	}
	lower := strings.ToLower(string(pkt))
	for _, forbidden := range []string{"token", "claimcode", "download", "mac", "ssid", ".mp4", ".mkv"} {
		if strings.Contains(lower, forbidden) {
			t.Fatalf("mDNS announcement leaked %q", forbidden)
		}
	}

	// Build a minimal PTR query for _kamiyadown._tcp.local.
	var q bytes.Buffer
	q.Write([]byte{0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0})
	writeDNSName(&q, mdnsServiceType)
	_ = binary.Write(&q, binary.BigEndian, dnsTypePTR)
	_ = binary.Write(&q, binary.BigEndian, dnsClassIN)
	if !adv.matchesQuery(q.Bytes()) {
		t.Fatalf("expected PTR query for %s to match", mdnsServiceType)
	}

	// Response packet (QR=1) must be ignored.
	if adv.matchesQuery(pkt) {
		t.Fatalf("expected response packet not to match query")
	}

	// Unrelated query must be ignored.
	var u bytes.Buffer
	u.Write([]byte{0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0})
	writeDNSName(&u, "_http._tcp.local.")
	_ = binary.Write(&u, binary.BigEndian, dnsTypePTR)
	_ = binary.Write(&u, binary.BigEndian, dnsClassIN)
	if adv.matchesQuery(u.Bytes()) {
		t.Fatalf("expected unrelated query to be ignored")
	}
}
