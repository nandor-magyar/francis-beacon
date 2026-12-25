package bluetooth

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nandor-magyar/francis-beacon/internal/presence"
)

type fakeAdapter struct {
	info  AdapterInfo
	power []bool
}

func (a *fakeAdapter) ReadInfo() (AdapterInfo, error) { return a.info, nil }
func (a *fakeAdapter) SetPowered(on bool) error {
	a.info.Powered = on
	a.power = append(a.power, on)
	return nil
}
func (a *fakeAdapter) ConnInfo(Address) (ConnInfo, error) {
	return ConnInfo{RSSI: -2, TXPower: -6}, nil
}
func (a *fakeAdapter) Drain(time.Duration) error { return nil }
func (a *fakeAdapter) Close() error              { return nil }

type fakeLink struct{ echoes int }

func (l *fakeLink) Echo(time.Duration) (time.Duration, error) {
	if l.echoes == 0 {
		return 0, unix.ECONNRESET
	}
	l.echoes--
	return time.Millisecond, nil
}
func (l *fakeLink) Close() error { return nil }

func runSensor(t *testing.T, a *fakeAdapter, manage bool, d time.Duration, dial func() (echoer, error)) []presence.Observation {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), d)
	defer cancel()
	s := NewSensor(testAddress, manage, slog.LevelDebug)
	s.open = func() (adapter, error) { return a, nil }
	s.dial = dial
	var got []presence.Observation
	if err := s.Run(ctx, func(o presence.Observation) { got = append(got, o) }); err != nil {
		t.Fatal(err)
	}
	return got
}

func TestSensor_Run(t *testing.T) {
	near := presence.Observation{Kind: presence.Measured, Score: -4}
	silent := presence.Observation{Kind: presence.Unreachable}
	faulty := presence.Observation{Kind: presence.Faulty}
	on := AdapterInfo{Powered: true, BREDR: true}
	off := AdapterInfo{BREDR: true}

	t.Run("a closed link is paged again without an observation", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			pages := 0
			got := runSensor(t, &fakeAdapter{info: on}, false, 7*time.Second, func() (echoer, error) {
				pages++
				if pages > 2 {
					return nil, unix.EHOSTDOWN
				}
				return &fakeLink{echoes: 1}, nil
			})
			if want := []presence.Observation{near, near, silent, silent}; !slices.Equal(got, want) {
				t.Errorf("got %v, want %v", got, want)
			}
		})
	})

	t.Run("bluetooth turned off is a fault, and stays off", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			a := &fakeAdapter{info: off}
			got := runSensor(t, a, false, 15*time.Second, func() (echoer, error) {
				return nil, errors.New("dialed a powered-off adapter")
			})
			if want := []presence.Observation{faulty, faulty}; !slices.Equal(got, want) {
				t.Errorf("got %v, want %v", got, want)
			}
			if len(a.power) != 0 {
				t.Errorf("changed the adapter power: %v", a.power)
			}
		})
	})

	t.Run("turned off while running is a fault", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			a := &fakeAdapter{info: on}
			got := runSensor(t, a, false, 5*time.Second, func() (echoer, error) {
				a.info.Powered = false
				return nil, unix.EHOSTUNREACH
			})
			if want := []presence.Observation{faulty}; !slices.Equal(got, want) {
				t.Errorf("got %v, want %v", got, want)
			}
		})
	})

	t.Run("a managed adapter is turned on, then off at exit", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			a := &fakeAdapter{info: off}
			runSensor(t, a, true, 3*time.Second, func() (echoer, error) { return &fakeLink{echoes: 100}, nil })
			if want := []bool{true, false}; !slices.Equal(a.power, want) {
				t.Errorf("power changes %v, want %v", a.power, want)
			}
		})
	})
}
