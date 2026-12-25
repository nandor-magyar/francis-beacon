package bluetooth

import (
	"encoding/binary"
	"errors"
	"fmt"
	"time"

	"golang.org/x/sys/unix"
)

const (
	noController   = 0xffff
	headerSize     = 6
	addressBREDR   = 0
	unknownPower   = 127
	settingPowered = 1 << 0
	settingBREDR   = 1 << 7

	commandTimeout = 10 * time.Second
)

const (
	opReadInfo    = 0x0004
	opSetPowered  = 0x0005
	opGetConnInfo = 0x0031
)

const (
	evCommandComplete    = 0x0001
	evCommandStatus      = 0x0002
	evDeviceConnected    = 0x000b
	evDeviceDisconnected = 0x000c
	evConnectFailed      = 0x000d
)

var errShortPacket = errors.New("short management packet")

type Status byte

const (
	StatusNotConnected Status = 0x02
	StatusRFKilled     Status = 0x12
)

func (s Status) Error() string {
	names := map[Status]string{
		0x01:               "unknown command",
		StatusNotConnected: "not connected",
		0x03:               "failed",
		0x04:               "connect failed",
		0x05:               "authentication failed",
		0x08:               "timeout",
		0x0a:               "busy",
		0x0b:               "rejected",
		0x0c:               "not supported",
		0x0d:               "invalid parameters",
		0x0e:               "disconnected",
		0x0f:               "not powered",
		0x11:               "no such adapter",
		StatusRFKilled:     "blocked by rfkill",
		0x14:               "permission denied",
	}
	if name, ok := names[s]; ok {
		return name
	}
	return fmt.Sprintf("management status 0x%02x", byte(s))
}

type Reason byte

const (
	ReasonUnspecified  Reason = 0
	ReasonTimeout      Reason = 1
	ReasonLocalHost    Reason = 2
	ReasonRemoteHost   Reason = 3
	ReasonAuthFailure  Reason = 4
	ReasonLocalSuspend Reason = 5
)

func (r Reason) String() string {
	switch r {
	case ReasonUnspecified:
		return "unspecified"
	case ReasonTimeout:
		return "connection timeout"
	case ReasonLocalHost:
		return "closed by this host"
	case ReasonRemoteHost:
		return "closed by the phone"
	case ReasonAuthFailure:
		return "authentication failure"
	case ReasonLocalSuspend:
		return "this host suspended"
	default:
		return fmt.Sprintf("reason 0x%02x", byte(r))
	}
}

type Event interface{ event() }

type Connected struct{ Address Address }

type Disconnected struct {
	Address Address
	Reason  Reason
}

type ConnectFailed struct {
	Address Address
	Status  Status
}

func (Connected) event()     {}
func (Disconnected) event()  {}
func (ConnectFailed) event() {}

type AdapterInfo struct {
	Address Address
	Powered bool
	BREDR   bool
}

type ConnInfo struct {
	RSSI    int
	TXPower int
}

func (c ConnInfo) Known() bool {
	return c.RSSI != unknownPower && c.TXPower != unknownPower
}

func (c ConnInfo) Score() int {
	return c.TXPower - c.RSSI
}

type Management struct {
	fd      int
	adapter uint16
	onEvent func(Event)
}

func OpenManagement(adapter uint16, onEvent func(Event)) (*Management, error) {
	fd, err := unix.Socket(unix.AF_BLUETOOTH, unix.SOCK_RAW|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, unix.BTPROTO_HCI)
	if err != nil {
		return nil, fmt.Errorf("open management socket: %w", err)
	}
	if err := unix.Bind(fd, &unix.SockaddrHCI{Dev: noController, Channel: unix.HCI_CHANNEL_CONTROL}); err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("bind management socket: %w", err)
	}
	return &Management{fd: fd, adapter: adapter, onEvent: onEvent}, nil
}

func (m *Management) Close() error {
	return unix.Close(m.fd)
}

func (m *Management) ReadInfo() (AdapterInfo, error) {
	data, err := m.command(opReadInfo, nil)
	if err != nil {
		return AdapterInfo{}, fmt.Errorf("read adapter info: %w", err)
	}
	if len(data) < 17 {
		return AdapterInfo{}, fmt.Errorf("read adapter info: %w", errShortPacket)
	}
	settings := binary.LittleEndian.Uint32(data[13:])
	return AdapterInfo{
		Address: Address(data[:6]).reversed(),
		Powered: settings&settingPowered != 0,
		BREDR:   settings&settingBREDR != 0,
	}, nil
}

func (m *Management) SetPowered(on bool) error {
	param := []byte{0}
	if on {
		param[0] = 1
	}
	if _, err := m.command(opSetPowered, param); err != nil {
		return fmt.Errorf("set adapter power: %w", err)
	}
	return nil
}

func (m *Management) ConnInfo(addr Address) (ConnInfo, error) {
	wire := addr.reversed()
	data, err := m.command(opGetConnInfo, append(wire[:], addressBREDR))
	if err != nil {
		return ConnInfo{}, fmt.Errorf("read connection info: %w", err)
	}
	if len(data) < 9 {
		return ConnInfo{}, fmt.Errorf("read connection info: %w", errShortPacket)
	}
	return ConnInfo{RSSI: int(int8(data[7])), TXPower: int(int8(data[8]))}, nil
}

func (m *Management) Drain(wait time.Duration) error {
	deadline := time.Now().Add(wait)
	for {
		packet, err := m.read(deadline)
		if errors.Is(err, unix.ETIMEDOUT) {
			return nil
		}
		if err != nil {
			return err
		}
		m.dispatch(packet)
	}
}

type packet struct {
	code    uint16
	adapter uint16
	data    []byte
}

func parsePacket(b []byte) (packet, error) {
	if len(b) < headerSize {
		return packet{}, errShortPacket
	}
	size := int(binary.LittleEndian.Uint16(b[4:]))
	if len(b) < headerSize+size {
		return packet{}, errShortPacket
	}
	return packet{
		code:    binary.LittleEndian.Uint16(b),
		adapter: binary.LittleEndian.Uint16(b[2:]),
		data:    b[headerSize : headerSize+size],
	}, nil
}

func encodeCommand(opcode, adapter uint16, params []byte) []byte {
	b := make([]byte, 0, headerSize+len(params))
	b = binary.LittleEndian.AppendUint16(b, opcode)
	b = binary.LittleEndian.AppendUint16(b, adapter)
	b = binary.LittleEndian.AppendUint16(b, uint16(len(params)))
	return append(b, params...)
}

func (m *Management) command(opcode uint16, params []byte) ([]byte, error) {
	if _, err := unix.Write(m.fd, encodeCommand(opcode, m.adapter, params)); err != nil {
		return nil, fmt.Errorf("write command: %w", err)
	}
	deadline := time.Now().Add(commandTimeout)
	for {
		p, err := m.read(deadline)
		if err != nil {
			return nil, err
		}
		if p.code != evCommandComplete && p.code != evCommandStatus {
			m.dispatch(p)
			continue
		}
		if len(p.data) < 3 {
			return nil, errShortPacket
		}
		if p.adapter != m.adapter || binary.LittleEndian.Uint16(p.data) != opcode {
			continue
		}
		if status := Status(p.data[2]); status != 0 {
			return nil, status
		}
		if p.code == evCommandStatus {
			continue
		}
		return p.data[3:], nil
	}
}

func (m *Management) read(deadline time.Time) (packet, error) {
	for {
		revents, err := poll(m.fd, unix.POLLIN, deadline)
		if err != nil {
			return packet{}, err
		}
		if revents == 0 {
			return packet{}, fmt.Errorf("read management socket: %w", unix.ETIMEDOUT)
		}
		buf := make([]byte, 4096)
		n, err := unix.Read(m.fd, buf)
		if errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return packet{}, fmt.Errorf("read management socket: %w", err)
		}
		return parsePacket(buf[:n])
	}
}

func (m *Management) dispatch(p packet) {
	if p.adapter != m.adapter {
		return
	}
	if e := parseEvent(p); e != nil {
		m.onEvent(e)
	}
}

func parseEvent(p packet) Event {
	if len(p.data) < 7 || p.data[6] != addressBREDR {
		return nil
	}
	addr := Address(p.data[:6]).reversed()
	switch p.code {
	case evDeviceConnected:
		return Connected{Address: addr}
	case evDeviceDisconnected:
		if len(p.data) < 8 {
			return nil
		}
		return Disconnected{Address: addr, Reason: Reason(p.data[7])}
	case evConnectFailed:
		if len(p.data) < 8 {
			return nil
		}
		return ConnectFailed{Address: addr, Status: Status(p.data[7])}
	default:
		return nil
	}
}
