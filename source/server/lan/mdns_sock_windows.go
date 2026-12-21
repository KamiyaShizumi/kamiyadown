//go:build windows

package lan

import (
	"context"
	"net"
	"syscall"
)

func openMDNSMulticastConn(bindIP net.IP) (*net.UDPConn, error) {
	lc := net.ListenConfig{
		Control: func(_, _ string, c syscall.RawConn) error {
			var ctrlErr error
			_ = c.Control(func(fd uintptr) {
				ctrlErr = syscall.SetsockoptInt(syscall.Handle(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
			})
			return ctrlErr
		},
	}
	pc, err := lc.ListenPacket(context.Background(), "udp4", "0.0.0.0:5353")
	if err != nil {
		return nil, err
	}
	udpConn, ok := pc.(*net.UDPConn)
	if !ok {
		_ = pc.Close()
		return nil, net.ErrClosed
	}

	// Join 224.0.0.251 multicast group on the interface owning bindIP.
	mreq := syscall.IPMreq{
		Multiaddr: [4]byte{224, 0, 0, 251},
	}
	copy(mreq.Interface[:], bindIP.To4())
	var ip4 [4]byte
	copy(ip4[:], bindIP.To4())
	raw, err := udpConn.SyscallConn()
	if err != nil {
		_ = udpConn.Close()
		return nil, err
	}
	var joinErr error
	_ = raw.Control(func(fd uintptr) {
		joinErr = syscall.SetsockoptIPMreq(syscall.Handle(fd), syscall.IPPROTO_IP, syscall.IP_ADD_MEMBERSHIP, &mreq)
		if err := syscall.SetsockoptInet4Addr(syscall.Handle(fd), syscall.IPPROTO_IP, syscall.IP_MULTICAST_IF, ip4); err != nil && joinErr == nil {
			joinErr = err
		}
	})
	if joinErr != nil {
		_ = udpConn.Close()
		return nil, joinErr
	}
	return udpConn, nil
}
