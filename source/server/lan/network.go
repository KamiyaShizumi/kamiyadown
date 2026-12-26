package lan

import (
	"errors"
	"fmt"
	"math"
	"net"
	"sort"
	"strings"
)

type InterfaceOption struct {
	Name             string  `json:"name"`
	IP               string  `json:"ip"`
	Prefix           string  `json:"prefix"`
	Loopback         bool    `json:"loopback"`
	MACAddress       string  `json:"macAddress"`
	NetworkName      string  `json:"networkName"`
	Description      string  `json:"description,omitempty"`
	ConnectionType   string  `json:"connectionType"` // wired | wifi | loopback | virtual | unknown
	RxLinkSpeedMbps  float64 `json:"rxLinkSpeedMbps,omitempty"`
	TxLinkSpeedMbps  float64 `json:"txLinkSpeedMbps,omitempty"`
	LinkSpeedDisplay string  `json:"linkSpeedDisplay"`
}

type interfaceMetadata struct {
	NetworkName     string
	Description     string
	ConnectionType  string
	RxLinkSpeedMbps float64
	TxLinkSpeedMbps float64
}

// FormatMAC formats a hardware address as uppercase XX:XX:XX:XX:XX:XX, or "未知" when unavailable.
func FormatMAC(hw net.HardwareAddr) string {
	if len(hw) == 0 {
		return "未知"
	}
	parts := make([]string, len(hw))
	for i, b := range hw {
		parts[i] = fmt.Sprintf("%02X", b)
	}
	return strings.Join(parts, ":")
}

func formatMbps(v float64) string {
	if math.Abs(v-math.Round(v)) < 0.05 {
		return fmt.Sprintf("%.0f Mbps", math.Round(v))
	}
	return fmt.Sprintf("%.1f Mbps", v)
}

// FormatLinkSpeed formats ONLY the actual negotiated physical link speed in Mbps.
// Asymmetric Wi-Fi Rx/Tx link speeds are shown separately when they differ.
func FormatLinkSpeed(rxMbps, txMbps float64) string {
	if rxMbps < 0 {
		rxMbps = 0
	}
	if txMbps < 0 {
		txMbps = 0
	}
	if rxMbps > 0 && txMbps > 0 && math.Abs(rxMbps-txMbps) >= 0.5 {
		return fmt.Sprintf("接收 %s / 发送 %s", formatMbps(rxMbps), formatMbps(txMbps))
	}
	v := rxMbps
	if txMbps > v {
		v = txMbps
	}
	if v <= 0 {
		return "未知"
	}
	return formatMbps(v)
}

// IsRFC1918 returns true only for IPv4 private addresses (10/8, 172.16/12, 192.168/16).
func IsRFC1918(ip net.IP) bool {
	v4 := ip.To4()
	if v4 == nil {
		return false
	}
	switch {
	case v4[0] == 10:
		return true
	case v4[0] == 172 && v4[1] >= 16 && v4[1] <= 31:
		return true
	case v4[0] == 192 && v4[1] == 168:
		return true
	default:
		return false
	}
}

// ListPrivateInterfaces enumerates active host IPv4 interfaces limited to RFC1918 addresses plus 127.0.0.1.
func ListPrivateInterfaces() ([]InterfaceOption, error) {
	return listPrivateInterfaces(net.Interfaces)
}

// In restricted containers OS enumeration can be unavailable. Never infer
// host ownership of a private LAN address; offer only the explicit loopback
// address and let net.Listen validate it. Public and RFC1918 checks stay closed.
func loopbackOption() InterfaceOption {
	return InterfaceOption{
		Name: "Loopback", IP: "127.0.0.1", Prefix: "127.0.0.1/8", Loopback: true,
		MACAddress: "未知", NetworkName: "本机回环", ConnectionType: "loopback", LinkSpeedDisplay: "未知",
	}
}

func listPrivateInterfaces(enumerate func() ([]net.Interface, error)) ([]InterfaceOption, error) {
	ifaces, err := enumerate()
	if err != nil {
		loopback := loopbackOption()
		loopback.Description = "网卡枚举不可用，仅提供本机回环"
		return []InterfaceOption{loopback}, nil
	}
	seen := map[string]bool{}
	var out []InterfaceOption
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, addrErr := iface.Addrs()
		if addrErr != nil {
			continue
		}
		var meta interfaceMetadata
		metaLoaded := false
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			v4 := ipNet.IP.To4()
			if v4 == nil {
				continue
			}
			if !IsRFC1918(v4) && !v4.IsLoopback() {
				continue
			}
			ipStr := v4.String()
			if seen[ipStr] {
				continue
			}
			seen[ipStr] = true
			if !metaLoaded {
				meta = inspectInterfaceMetadata(iface)
				metaLoaded = true
			}
			connType := meta.ConnectionType
			if connType == "" {
				if v4.IsLoopback() {
					connType = "loopback"
				} else {
					connType = "unknown"
				}
			}
			netName := strings.TrimSpace(meta.NetworkName)
			if netName == "" {
				if v4.IsLoopback() {
					netName = "本机回环"
				} else {
					netName = "未知"
				}
			}
			rx := meta.RxLinkSpeedMbps
			tx := meta.TxLinkSpeedMbps
			if v4.IsLoopback() || connType == "loopback" {
				rx, tx = 0, 0
			}
			ones, _ := ipNet.Mask.Size()
			out = append(out, InterfaceOption{
				Name:             iface.Name,
				IP:               ipStr,
				Prefix:           fmt.Sprintf("%s/%d", ipStr, ones),
				Loopback:         v4.IsLoopback(),
				MACAddress:       FormatMAC(iface.HardwareAddr),
				NetworkName:      netName,
				Description:      strings.TrimSpace(meta.Description),
				ConnectionType:   connType,
				RxLinkSpeedMbps:  rx,
				TxLinkSpeedMbps:  tx,
				LinkSpeedDisplay: FormatLinkSpeed(rx, tx),
			})
		}
	}
	if !seen["127.0.0.1"] {
		out = append(out, loopbackOption())
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Loopback != out[j].Loopback {
			return !out[i].Loopback
		}
		return out[i].IP < out[j].IP
	})
	return out, nil
}

// IsAllowedBindIP ensures the selected bind address is a concrete host-owned RFC1918 IPv4 or 127.0.0.1.
func IsAllowedBindIP(ipStr string) error {
	ipStr = strings.TrimSpace(ipStr)
	if ipStr == "" {
		return errors.New("请选择要绑定的私网 IPv4 地址")
	}
	ip := net.ParseIP(ipStr)
	if ip == nil {
		return errors.New("监听地址格式无效")
	}
	v4 := ip.To4()
	if v4 == nil {
		return errors.New("仅支持绑定私网 IPv4 地址或 127.0.0.1")
	}
	if v4.IsUnspecified() || v4.IsMulticast() || v4.IsLinkLocalUnicast() || v4.IsLinkLocalMulticast() {
		return errors.New("禁止绑定 0.0.0.0、组播或链路本地地址")
	}
	if !IsRFC1918(v4) && !v4.IsLoopback() {
		return errors.New("禁止绑定公网地址，仅允许 RFC1918 私网地址或 127.0.0.1")
	}
	opts, err := ListPrivateInterfaces()
	if err != nil {
		return err
	}
	for _, opt := range opts {
		if opt.IP == v4.String() {
			return nil
		}
	}
	return fmt.Errorf("本机当前网卡未配置地址 %s", v4.String())
}

// IsAllowedRemoteAddr permits only RFC1918 IPv4 or loopback peers.
func IsAllowedRemoteAddr(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(strings.TrimSpace(remoteAddr))
	if err != nil {
		host = strings.Trim(strings.TrimSpace(remoteAddr), "[]")
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	if ip.IsLoopback() {
		return true
	}
	return IsRFC1918(ip)
}
