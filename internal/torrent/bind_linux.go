package torrent

import "golang.org/x/sys/unix"

// bindToDevice ties the socket to the interface with SO_BINDTODEVICE.
func bindToDevice(fd int, _, name string, _ int) error {
	return unix.SetsockoptString(fd, unix.SOL_SOCKET, unix.SO_BINDTODEVICE, name)
}
