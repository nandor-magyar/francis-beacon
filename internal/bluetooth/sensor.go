package bluetooth

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/nandor-magyar/francis-beacon/internal/presence"
)

const (
	readInterval = 2 * time.Second
	echoTimeout  = 1500 * time.Millisecond
	pageTimeout  = 15 * time.Second
	linkPause    = 500 * time.Millisecond
	faultPause   = 10 * time.Second
)

var (
	errPoweredOff = errors.New("bluetooth is turned off")
	errNoClassic  = errors.New("the adapter has classic bluetooth disabled")
)

type adapter interface {
	ReadInfo() (AdapterInfo, error)
	SetPowered(on bool) error
	ConnInfo(addr Address) (ConnInfo, error)
	Drain(wait time.Duration) error
	Close() error
}

type echoer interface {
	Echo(timeout time.Duration) (time.Duration, error)
	Close() error
}

type Sensor struct {
	phone       Address
	managePower bool
	level       slog.Level

	open      func() (adapter, error)
	dial      func() (echoer, error)
	poweredOn bool
}

func NewSensor(phone Address, managePower bool, level slog.Level) *Sensor {
	s := &Sensor{phone: phone, managePower: managePower, level: level}
	s.open = func() (adapter, error) { return OpenManagement(0, s.logEvent) }
	s.dial = func() (echoer, error) { return Dial(phone, pageTimeout) }
	return s
}

func (s *Sensor) Run(ctx context.Context, emit func(presence.Observation)) error {
	var last string
	for ctx.Err() == nil {
		err := s.session(ctx, emit)
		if err == nil {
			continue
		}
		if err.Error() != last {
			slog.Warn("cannot measure", "error", err)
			last = err.Error()
		}
		emit(presence.Observation{Kind: presence.Faulty})
		sleep(ctx, faultPause)
	}
	return nil
}

func (s *Sensor) session(ctx context.Context, emit func(presence.Observation)) (err error) {
	mgmt, err := s.open()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, mgmt.Close()) }()

	if err := s.prepare(mgmt); err != nil {
		return err
	}
	defer func() {
		if s.poweredOn && ctx.Err() != nil {
			err = errors.Join(err, mgmt.SetPowered(false))
		}
	}()

	for ctx.Err() == nil {
		if err := s.holdLink(ctx, mgmt, emit); err != nil {
			return err
		}
	}
	return nil
}

func (s *Sensor) prepare(mgmt adapter) error {
	info, err := mgmt.ReadInfo()
	if err != nil {
		return err
	}
	if !info.BREDR {
		return errNoClassic
	}
	if info.Powered {
		return nil
	}
	if !s.managePower {
		return errPoweredOff
	}
	if err := mgmt.SetPowered(true); err != nil {
		return err
	}
	s.poweredOn = true
	return nil
}

func (s *Sensor) holdLink(ctx context.Context, mgmt adapter, emit func(presence.Observation)) error {
	link, err := s.dial()
	if err != nil {
		slog.Log(ctx, s.level, "link down", "page_error", err)
		if err := mgmt.Drain(0); err != nil {
			return err
		}
		if info, err := mgmt.ReadInfo(); err != nil {
			return err
		} else if !info.Powered {
			return errPoweredOff
		}
		emit(presence.Observation{Kind: presence.Unreachable})
		sleep(ctx, readInterval)
		return nil
	}
	defer func() { _ = link.Close() }()
	slog.Log(ctx, s.level, "link up")

	for ctx.Err() == nil {
		next := time.Now().Add(readInterval)
		rtt, err := link.Echo(echoTimeout)
		if err != nil && !errors.Is(err, ErrEchoTimeout) {
			slog.Log(ctx, s.level, "link lost", "socket_error", err)
			return mgmt.Drain(linkPause)
		}
		if err := s.read(ctx, mgmt, emit, rtt, err == nil); err != nil {
			return err
		}
		sleep(ctx, time.Until(next))
	}
	return nil
}

func (s *Sensor) read(ctx context.Context, mgmt adapter, emit func(presence.Observation), rtt time.Duration, answered bool) error {
	info, err := mgmt.ConnInfo(s.phone)
	if status, ok := errors.AsType[Status](err); ok {
		slog.Log(ctx, s.level, "no reading", "error", status)
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Known() {
		slog.Log(ctx, s.level, "no reading", "rssi", info.RSSI, "tx_power", info.TXPower)
		return nil
	}
	slog.Log(ctx, s.level, "reading", "echo", answered, "rtt", rtt.Round(time.Millisecond),
		"rssi", info.RSSI, "tx_power", info.TXPower, "score", info.Score())
	emit(presence.Observation{Kind: presence.Measured, Score: info.Score()})
	return nil
}

func (s *Sensor) logEvent(e Event) {
	if d, ok := e.(Disconnected); ok && d.Address == s.phone {
		slog.Log(context.Background(), s.level, "disconnected", "reason", d.Reason)
	}
}

func sleep(ctx context.Context, d time.Duration) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}
