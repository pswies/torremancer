//go:build !linux && !darwin

package torrent

import "errors"

func bindToDevice(int, string, string, int) error {
	return errors.New("binding a socket to an interface is not supported on this system")
}
