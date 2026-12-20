package lan

import (
	"errors"
	"fmt"
	"net"
	"sort"
	"strings"
)

type InterfaceOption struct {
	Name     string `json:"name"`
	IP       string `json:"ip"`
	Prefix   string `json:"prefix"`
	Loopback bool   `json:"loopback"`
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
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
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
			ones, _ := ipNet.Mask.Size()
			out = append(out, InterfaceOption{
				Name:     iface.Name,
				IP:       ipStr,
				Prefix:   fmt.Sprintf("%s/%d", ipStr, ones),
				Loopback: v4.IsLoopback(),
			})
		}
	}
	if !seen["127.0.0.1"] {
		out = append(out, InterfaceOption{
			Name:     "Loopback",
			IP:       "127.0.0.1",
			Prefix:   "127.0.0.1/8",
			Loopback: true,
		})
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
