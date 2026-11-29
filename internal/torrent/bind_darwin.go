package torrent

import (
	"strings"

	"golang.org/x/sys/unix"
)

// bindToDevice ties the socket to the interface with IP_BOUND_IF, or
// IPV6_BOUND_IF for IPv6 sockets.
func bindToDevice(fd int, network, _ string, index int) error {
	if strings.HasSuffix(network, "6") {
		return unix.SetsockoptInt(fd, unix.IPPROTO_IPV6, unix.IPV6_BOUND_IF, index)
	}
	return unix.SetsockoptInt(fd, unix.IPPROTO_IP, unix.IP_BOUND_IF, index)
}
