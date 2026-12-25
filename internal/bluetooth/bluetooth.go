package bluetooth

import (
	"errors"
	"fmt"
	"net"
	"slices"
	"time"

	"golang.org/x/sys/unix"
)

type Address [6]byte

func ParseAddress(s string) (Address, error) {
	mac, err := net.ParseMAC(s)
	if err != nil {
		return Address{}, fmt.Errorf("parse bluetooth address: %w", err)
	}
	if len(mac) != 6 {
		return Address{}, fmt.Errorf("parse bluetooth address: want 6 bytes, got %d", len(mac))
	}
	return Address(mac), nil
}

func (a Address) String() string {
	return net.HardwareAddr(a[:]).String()
}

func (a Address) reversed() Address {
	slices.Reverse(a[:])
	return a
}

func poll(fd int, events int16, deadline time.Time) (int16, error) {
	for {
		remaining := max(time.Until(deadline), 0)
		fds := []unix.PollFd{{Fd: int32(fd), Events: events}}
		_, err := unix.Poll(fds, int(remaining.Milliseconds()))
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return 0, fmt.Errorf("poll: %w", err)
		}
		return fds[0].Revents, nil
	}
}
