//go:build !darwin && !linux

package ping

import "net"

// The socket still binds the selected interface's source address.
func bindDevice(fd uintptr, network string, dev *net.Interface) error { return nil }
