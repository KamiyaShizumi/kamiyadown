//go:build !windows && !linux && !darwin

package lan

import "net"

func inspectInterfaceMetadata(iface net.Interface) interfaceMetadata {
	if iface.Flags&net.FlagLoopback != 0 {
		return interfaceMetadata{
			NetworkName:    "本机回环",
			ConnectionType: "loopback",
		}
	}
	return interfaceMetadata{
		NetworkName:    iface.Name,
		ConnectionType: "unknown",
	}
}
