package lan

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
)

const (
	mdnsServiceType   = "_kamiyadown._tcp.local."
	mdnsServicesEnum  = "_services._dns-sd._udp.local."
	mdnsMulticastAddr = "224.0.0.251:5353"

	dnsTypeA   uint16 = 1
	dnsTypePTR uint16 = 12
	dnsTypeTXT uint16 = 16
	dnsTypeSRV uint16 = 33
	dnsTypeANY uint16 = 255

	dnsClassIN         uint16 = 1
	dnsClassCacheFlush uint16 = 0x8000 | 1
)

type ServiceDiscoveryStatus struct {
	Protocol    string `json:"protocol"`
	ServiceType string `json:"serviceType"`
	ServiceName string `json:"serviceName,omitempty"`
	Active      bool   `json:"active"`
	Reason      string `json:"reason"`
}

type mdnsAdvertiser struct {
	mu           sync.Mutex
	conn         *net.UDPConn
	bindIP       net.IP
	port         int
	scheme       string
	hostFQDN     string
	instanceName string
	stopCh       chan struct{}
	doneCh       chan struct{}
	status       ServiceDiscoveryStatus
}

func safeMDNSHostLabel() string {
	h, err := os.Hostname()
	if err != nil {
		h = "host"
	}
	var b strings.Builder
	for _, r := range strings.ToLower(h) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else if r == '-' || r == '_' || r == ' ' {
			if b.Len() > 0 && b.String()[b.Len()-1] != '-' {
				b.WriteByte('-')
			}
		}
		if b.Len() >= 24 {
			break
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "host"
	}
	return out
}

func startMDNSAdvertiser(bindIPStr string, port int, useTLS bool) *mdnsAdvertiser {
	scheme := "http"
	if useTLS {
		scheme = "https"
	}
	label := safeMDNSHostLabel()
	adv := &mdnsAdvertiser{
		port:         port,
		scheme:       scheme,
		hostFQDN:     fmt.Sprintf("kamiyadown-%s.local.", label),
		instanceName: fmt.Sprintf("kamiyadown-%s.%s", label, mdnsServiceType),
		status: ServiceDiscoveryStatus{
			Protocol:    "mDNS / DNS-SD",
			ServiceType: mdnsServiceType,
			ServiceName: fmt.Sprintf("kamiyadown-%s", label),
			Active:      false,
		},
	}

	ip := net.ParseIP(strings.TrimSpace(bindIPStr)).To4()
	if ip == nil || ip.IsLoopback() {
		adv.status.Reason = "当前绑定为本机回环 127.0.0.1，仅在绑定私网网卡时启用 mDNS 服务广播；请使用二维码或地址直接打开。"
		return adv
	}
	if !IsRFC1918(ip) {
		adv.status.Reason = "仅对 RFC1918 私网网卡启用 mDNS 服务广播。"
		return adv
	}
	adv.bindIP = ip

	conn, err := openMDNSMulticastConn(ip)
	if err != nil {
		adv.status.Reason = "mDNS 服务广播不可用（系统或网络限制），不影响 HTTP 接收；请使用二维码或局域网地址直接打开。"
		return adv
	}

	adv.conn = conn
	adv.stopCh = make(chan struct{})
	adv.doneCh = make(chan struct{})
	adv.status.Active = true
	adv.status.Reason = "已在当前私网网卡被动响应标准 mDNS / DNS-SD 服务查询（仅暴露 /claim 入口，不广播领取码、MAC、SSID 或文件名）。"

	maddr, _ := net.ResolveUDPAddr("udp4", mdnsMulticastAddr)
	if pkt := adv.buildAnnouncement(120); len(pkt) > 0 && maddr != nil {
		_, _ = conn.WriteToUDP(pkt, maddr)
	}

	go adv.serve(conn, maddr)
	return adv
}

func (a *mdnsAdvertiser) Status() ServiceDiscoveryStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.status
}

func (a *mdnsAdvertiser) AllowedHost() string {
	if a == nil {
		return ""
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.status.Active || a.hostFQDN == "" || a.port <= 0 {
		return ""
	}
	return strings.TrimSuffix(a.hostFQDN, ".") + ":" + strconv.Itoa(a.port)
}

func (a *mdnsAdvertiser) Stop() {
	a.mu.Lock()
	conn := a.conn
	stopCh := a.stopCh
	doneCh := a.doneCh
	a.conn = nil
	a.stopCh = nil
	a.doneCh = nil
	a.status.Active = false
	a.status.Reason = "局域网托管已关闭"
	a.mu.Unlock()

	if conn == nil {
		return
	}
	if maddr, err := net.ResolveUDPAddr("udp4", mdnsMulticastAddr); err == nil {
		if bye := a.buildAnnouncement(0); len(bye) > 0 {
			_, _ = conn.WriteToUDP(bye, maddr)
		}
	}
	if stopCh != nil {
		close(stopCh)
	}
	_ = conn.Close()
	if doneCh != nil {
		<-doneCh
	}
}

func (a *mdnsAdvertiser) serve(conn *net.UDPConn, maddr *net.UDPAddr) {
	defer close(a.doneCh)
	buf := make([]byte, 1500)
	for {
		n, _, err := conn.ReadFromUDP(buf)
		if err != nil {
			select {
			case <-a.stopCh:
				return
			default:
				return
			}
		}
		if n < 12 {
			continue
		}
		if a.matchesQuery(buf[:n]) && maddr != nil {
			if pkt := a.buildAnnouncement(120); len(pkt) > 0 {
				_, _ = conn.WriteToUDP(pkt, maddr)
			}
		}
	}
}

func (a *mdnsAdvertiser) matchesQuery(pkt []byte) bool {
	if len(pkt) < 12 {
		return false
	}
	flags := binary.BigEndian.Uint16(pkt[2:4])
	if flags&0x8000 != 0 {
		return false // response, not query
	}
	qdCount := int(binary.BigEndian.Uint16(pkt[4:6]))
	offset := 12
	for i := 0; i < qdCount; i++ {
		name, next, ok := decodeDNSName(pkt, offset)
		if !ok || next+4 > len(pkt) {
			return false
		}
		qtype := binary.BigEndian.Uint16(pkt[next : next+2])
		offset = next + 4
		lower := strings.ToLower(name)
		if (lower == mdnsServiceType && (qtype == dnsTypePTR || qtype == dnsTypeANY)) ||
			(lower == mdnsServicesEnum && (qtype == dnsTypePTR || qtype == dnsTypeANY)) ||
			(lower == strings.ToLower(a.instanceName) && (qtype == dnsTypeSRV || qtype == dnsTypeTXT || qtype == dnsTypeANY)) ||
			(lower == strings.ToLower(a.hostFQDN) && (qtype == dnsTypeA || qtype == dnsTypeANY)) {
			return true
		}
	}
	return false
}

// buildAnnouncement encodes a standard RFC 6762/6763 DNS-SD response announcing ONLY
// service type, instance name, host, IPv4, port, and safe TXT metadata (path=/claim, scheme, ver).
// It NEVER includes claim codes, download tokens, filenames, MAC addresses, or Wi-Fi SSIDs.
func (a *mdnsAdvertiser) buildAnnouncement(ttl uint32) []byte {
	var buf bytes.Buffer
	// Header: QR=1, AA=1, 0 questions, 4 answers
	hdr := [12]byte{0, 0, 0x84, 0x00, 0, 0, 0, 4, 0, 0, 0, 0}
	buf.Write(hdr[:])

	// 1. PTR: _kamiyadown._tcp.local. -> instanceName
	writeDNSName(&buf, mdnsServiceType)
	writeRRHeader(&buf, dnsTypePTR, dnsClassIN, ttl)
	var rdata bytes.Buffer
	writeDNSName(&rdata, a.instanceName)
	writeRData(&buf, rdata.Bytes())

	// 2. SRV: instanceName -> hostFQDN:port
	writeDNSName(&buf, a.instanceName)
	writeRRHeader(&buf, dnsTypeSRV, dnsClassCacheFlush, ttl)
	rdata.Reset()
	_ = binary.Write(&rdata, binary.BigEndian, uint16(0)) // priority
	_ = binary.Write(&rdata, binary.BigEndian, uint16(0)) // weight
	_ = binary.Write(&rdata, binary.BigEndian, uint16(a.port))
	writeDNSName(&rdata, a.hostFQDN)
	writeRData(&buf, rdata.Bytes())

	// 3. TXT: instanceName -> path=/claim, scheme=http|https, ver=1
	writeDNSName(&buf, a.instanceName)
	writeRRHeader(&buf, dnsTypeTXT, dnsClassCacheFlush, ttl)
	rdata.Reset()
	for _, kv := range []string{"path=/claim", "scheme=" + a.scheme, "ver=1"} {
		rdata.WriteByte(byte(len(kv)))
		rdata.WriteString(kv)
	}
	writeRData(&buf, rdata.Bytes())

	// 4. A: hostFQDN -> bindIP
	writeDNSName(&buf, a.hostFQDN)
	writeRRHeader(&buf, dnsTypeA, dnsClassCacheFlush, ttl)
	writeRData(&buf, a.bindIP.To4())

	return buf.Bytes()
}

func writeDNSName(buf *bytes.Buffer, name string) {
	trimmed := strings.TrimSuffix(name, ".")
	for _, label := range strings.Split(trimmed, ".") {
		if len(label) == 0 || len(label) > 63 {
			continue
		}
		buf.WriteByte(byte(len(label)))
		buf.WriteString(label)
	}
	buf.WriteByte(0)
}

func writeRRHeader(buf *bytes.Buffer, rtype, rclass uint16, ttl uint32) {
	_ = binary.Write(buf, binary.BigEndian, rtype)
	_ = binary.Write(buf, binary.BigEndian, rclass)
	_ = binary.Write(buf, binary.BigEndian, ttl)
}

func writeRData(buf *bytes.Buffer, rdata []byte) {
	_ = binary.Write(buf, binary.BigEndian, uint16(len(rdata)))
	buf.Write(rdata)
}

func decodeDNSName(pkt []byte, offset int) (string, int, bool) {
	var labels []string
	jumped := false
	nextOffset := offset
	steps := 0
	for {
		if offset >= len(pkt) || steps > 32 {
			return "", 0, false
		}
		steps++
		length := int(pkt[offset])
		if length == 0 {
			if !jumped {
				nextOffset = offset + 1
			}
			break
		}
		if length&0xC0 == 0xC0 {
			if offset+1 >= len(pkt) {
				return "", 0, false
			}
			ptr := ((length & 0x3F) << 8) | int(pkt[offset+1])
			if !jumped {
				nextOffset = offset + 2
				jumped = true
			}
			offset = ptr
			continue
		}
		offset++
		if offset+length > len(pkt) {
			return "", 0, false
		}
		labels = append(labels, string(pkt[offset:offset+length]))
		offset += length
	}
	return strings.Join(labels, ".") + ".", nextOffset, true
}
