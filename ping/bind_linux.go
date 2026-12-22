package ping

import (
	"net"

	"golang.org/x/sys/unix"
)

func bindDevice(fd uintptr, network string, dev *net.Interface) error {
	return unix.BindToDevice(int(fd), dev.Name)
}
