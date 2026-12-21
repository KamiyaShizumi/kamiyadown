//go:build linux

package lan

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func inspectInterfaceMetadata(iface net.Interface) interfaceMetadata {
	if iface.Flags&net.FlagLoopback != 0 {
		return interfaceMetadata{
			NetworkName:    "本机回环",
			ConnectionType: "loopback",
		}
	}
	meta := interfaceMetadata{
		NetworkName:    iface.Name,
		ConnectionType: "wired",
	}
	sysDir := filepath.Join("/sys/class/net", iface.Name)
	if _, err := os.Stat(filepath.Join(sysDir, "wireless")); err == nil {
		meta.ConnectionType = "wifi"
		meta.NetworkName = "未知"
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		if out, err := exec.CommandContext(ctx, "iwgetid", "-r", iface.Name).Output(); err == nil {
			if ssid := strings.TrimSpace(string(out)); ssid != "" {
				meta.NetworkName = ssid
			}
		}
	}
	if raw, err := os.ReadFile(filepath.Join(sysDir, "speed")); err == nil {
		if mbps, perr := strconv.ParseFloat(strings.TrimSpace(string(raw)), 64); perr == nil && mbps > 0 && mbps < 1_000_000 && mbps != 65535 {
			meta.RxLinkSpeedMbps = mbps
			meta.TxLinkSpeedMbps = mbps
		}
	}
	return meta
}
