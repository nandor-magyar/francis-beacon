package bluetooth

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

var (
	testAddress = Address{0x02, 0x11, 0x22, 0x33, 0x44, 0x55}
	testWire    = []byte{0x55, 0x44, 0x33, 0x22, 0x11, 0x02}
)

func socketPair(t *testing.T) (int, int) {
	t.Helper()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Close(fds[0]) })
	return fds[0], fds[1]
}

func send(t *testing.T, fd int, b []byte) {
	t.Helper()
	if _, err := unix.Write(fd, b); err != nil {
		t.Fatal(err)
	}
}

func reply(opcode uint16, status byte, data ...byte) []byte {
	params := binary.LittleEndian.AppendUint16(nil, opcode)
	params = append(params, status)
	return encodeCommand(evCommandComplete, 0, append(params, data...))
}

func TestParseAddress(t *testing.T) {
	got, err := ParseAddress("02:11:22:33:44:55")
	if err != nil || got != testAddress {
		t.Fatalf("got %v, %v", got, err)
	}
	for _, bad := range []string{"", "02:11:22", "02:11:22:33:44:55:66:77"} {
		if _, err := ParseAddress(bad); err == nil {
			t.Errorf("ParseAddress(%q) succeeded", bad)
		}
	}
}

func TestConnInfoDispatchesInterleavedEvents(t *testing.T) {
	fd, kernel := socketPair(t)
	defer func() { _ = unix.Close(kernel) }()
	var events []Event
	m := &Management{fd: fd, onEvent: func(e Event) { events = append(events, e) }}

	send(t, kernel, encodeCommand(evDeviceDisconnected, 0, append(bytes.Clone(testWire), 0, 1)))
	send(t, kernel, encodeCommand(evDeviceDisconnected, 1, append(bytes.Clone(testWire), 0, 3)))
	send(t, kernel, reply(opGetConnInfo, 0, append(bytes.Clone(testWire), 0, 0xf5, 10, 10)...))

	info, err := m.ConnInfo(testAddress)
	if err != nil {
		t.Fatal(err)
	}
	if info != (ConnInfo{RSSI: -11, TXPower: 10}) || info.Score() != 21 || !info.Known() {
		t.Errorf("got %+v, score %d", info, info.Score())
	}
	want := Disconnected{Address: testAddress, Reason: ReasonTimeout}
	if len(events) != 1 || events[0] != want {
		t.Errorf("got events %v, want %v", events, want)
	}

	buf := make([]byte, 64)
	n, err := unix.Read(kernel, buf)
	if err != nil {
		t.Fatal(err)
	}
	wantCommand := append([]byte{0x31, 0, 0, 0, 7, 0}, append(bytes.Clone(testWire), 0)...)
	if !bytes.Equal(buf[:n], wantCommand) {
		t.Errorf("sent % x, want % x", buf[:n], wantCommand)
	}
}

func TestCommandReturnsStatus(t *testing.T) {
	fd, kernel := socketPair(t)
	defer func() { _ = unix.Close(kernel) }()
	m := &Management{fd: fd, onEvent: func(Event) {}}
	send(t, kernel, reply(opGetConnInfo, byte(StatusNotConnected)))
	if _, err := m.ConnInfo(testAddress); !errors.Is(err, StatusNotConnected) {
		t.Errorf("got %v", err)
	}
}

func TestReadInfo(t *testing.T) {
	fd, kernel := socketPair(t)
	defer func() { _ = unix.Close(kernel) }()
	m := &Management{fd: fd, onEvent: func(Event) {}}
	data := append(bytes.Clone(testWire), make([]byte, 274)...)
	binary.LittleEndian.PutUint32(data[13:], settingPowered|settingBREDR)
	send(t, kernel, reply(opReadInfo, 0, data...))
	info, err := m.ReadInfo()
	if err != nil {
		t.Fatal(err)
	}
	if info != (AdapterInfo{Address: testAddress, Powered: true, BREDR: true}) {
		t.Errorf("got %+v", info)
	}
}

func TestParsePacketRejectsTruncatedInput(t *testing.T) {
	for _, b := range [][]byte{nil, {1, 0, 0}, {1, 0, 0, 0, 5, 0, 1}} {
		if _, err := parsePacket(b); !errors.Is(err, errShortPacket) {
			t.Errorf("parsePacket(% x) = %v", b, err)
		}
	}
}

func TestEcho(t *testing.T) {
	fd, phone := socketPair(t)
	l := &Link{fd: fd, ident: lastIdent}

	send(t, phone, []byte{echoResponse, firstIdent, 0, 0})
	send(t, phone, []byte{echoResponse, lastIdent, 0, 0})
	if _, err := l.Echo(time.Second); err != nil {
		t.Fatal(err)
	}
	if l.ident != firstIdent {
		t.Errorf("ident did not wrap: %d", l.ident)
	}

	if _, err := l.Echo(20 * time.Millisecond); !errors.Is(err, ErrEchoTimeout) {
		t.Errorf("silent phone: got %v", err)
	}

	if err := unix.Close(phone); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Echo(time.Second); err == nil || errors.Is(err, ErrEchoTimeout) {
		t.Errorf("closed link: got %v", err)
	}
}
