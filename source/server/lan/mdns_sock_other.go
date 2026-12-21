//go:build !windows

package lan

import (
	"errors"
	"net"
)

func openMDNSMulticastConn(bindIP net.IP) (*net.UDPConn, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var target *net.Interface
	for i := range ifaces {
		addrs, aerr := ifaces[i].Addrs()
		if aerr != nil {
			continue
		}
		for _, a := range addrs {
			if ipNet, ok := a.(*net.IPNet); ok && ipNet.IP.To4().Equal(bindIP.To4()) {
				cp := ifaces[i]
				target = &cp
				break
			}
		}
		if target != nil {
			break
		}
	}
	if target == nil {
		return nil, errors.New("interface not found")
	}
	maddr, err := net.ResolveUDPAddr("udp4", mdnsMulticastAddr)
	if err != nil {
		return nil, err
	}
	return net.ListenMulticastUDP("udp4", target, maddr)
}
