package ping

import (
	"net"
	"strings"

	"golang.org/x/sys/unix"
)

func bindDevice(fd uintptr, network string, dev *net.Interface) error {
	if strings.HasSuffix(network, "6") {
		return unix.SetsockoptInt(int(fd), unix.IPPROTO_IPV6, unix.IPV6_BOUND_IF, dev.Index)
	}
	return unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_BOUND_IF, dev.Index)
}
