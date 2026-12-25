package bluetooth

import (
	"encoding/binary"
	"errors"
	"fmt"
	"time"

	"golang.org/x/sys/unix"
)

const (
	echoRequest  = 0x08
	echoResponse = 0x09
	firstIdent   = 200
	lastIdent    = 254
)

var (
	ErrEchoTimeout = errors.New("no echo response")
	ErrLinkClosed  = errors.New("link closed")
)

type Link struct {
	fd    int
	ident byte
}

func Dial(addr Address, timeout time.Duration) (*Link, error) {
	fd, err := unix.Socket(unix.AF_BLUETOOTH, unix.SOCK_RAW|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, unix.BTPROTO_L2CAP)
	if err != nil {
		return nil, fmt.Errorf("open l2cap socket: %w", err)
	}
	if err := connect(fd, addr, timeout); err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("page phone: %w", err)
	}
	return &Link{fd: fd, ident: firstIdent}, nil
}

func connect(fd int, addr Address, timeout time.Duration) error {
	err := unix.Connect(fd, &unix.SockaddrL2{Addr: addr, AddrType: addressBREDR})
	if err == nil {
		return nil
	}
	if !errors.Is(err, unix.EINPROGRESS) {
		return err
	}
	revents, err := poll(fd, unix.POLLOUT, time.Now().Add(timeout))
	if err != nil {
		return err
	}
	if revents == 0 {
		return unix.ETIMEDOUT
	}
	return socketError(fd, revents)
}

func socketError(fd int, revents int16) error {
	errno, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_ERROR)
	if err != nil {
		return fmt.Errorf("read socket error: %w", err)
	}
	if errno != 0 {
		return unix.Errno(errno)
	}
	if revents&(unix.POLLERR|unix.POLLHUP) != 0 {
		return ErrLinkClosed
	}
	return nil
}

func (l *Link) Close() error {
	return unix.Close(l.fd)
}

func (l *Link) Echo(timeout time.Duration) (time.Duration, error) {
	ident := l.ident
	l.ident++
	if l.ident > lastIdent {
		l.ident = firstIdent
	}

	start := time.Now()
	if _, err := unix.Write(l.fd, []byte{echoRequest, ident, 0, 0}); err != nil {
		return 0, fmt.Errorf("send echo: %w", err)
	}
	deadline := start.Add(timeout)
	buf := make([]byte, 1024)
	for {
		revents, err := poll(l.fd, unix.POLLIN, deadline)
		if err != nil {
			return 0, err
		}
		if revents == 0 {
			return 0, ErrEchoTimeout
		}
		if err := socketError(l.fd, revents); err != nil {
			return 0, err
		}
		n, err := unix.Read(l.fd, buf)
		if errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return 0, fmt.Errorf("read echo: %w", err)
		}
		if n == 0 {
			return 0, ErrLinkClosed
		}
		if isEchoResponse(buf[:n], ident) {
			return time.Since(start), nil
		}
	}
}

func isEchoResponse(b []byte, ident byte) bool {
	return len(b) >= 4 &&
		b[0] == echoResponse &&
		b[1] == ident &&
		int(binary.LittleEndian.Uint16(b[2:])) <= len(b)-4
}
