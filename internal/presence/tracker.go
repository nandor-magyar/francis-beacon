package presence

import (
	"context"
	"time"
)

const (
	tickInterval = 5 * time.Second
	staleAfter   = 30 * time.Second
)

type Tracker struct {
	cfg       Config
	state     State
	since     time.Time
	observed  time.Time
	window    Window
	nearSince time.Time
	farSince  time.Time
}

func NewTracker(cfg Config, now time.Time) *Tracker {
	return &Tracker{cfg: cfg, state: Unknown, since: now, observed: now}
}

func (t *Tracker) Status() Status {
	s := Status{State: t.state, Since: t.since.UTC().Truncate(time.Second), Observed: t.observed}
	if len(t.window) > 0 {
		score := t.window.median()
		s.Score = &score
	}
	return s
}

func (t *Tracker) Observe(now time.Time, o Observation) {
	t.observed = now
	t.expire(now)
	switch o.Kind {
	case Measured:
		t.window.Add(o.Score)
		t.apply(now)
	case Unreachable:
		if t.state == Away {
			return
		}
		if t.farSince.IsZero() {
			t.reset(now)
			return
		}
		t.apply(now)
	case Faulty:
		t.reset(now)
	}
}

func (t *Tracker) Tick(now time.Time) {
	t.expire(now)
	if now.Sub(t.observed) > staleAfter {
		t.reset(now)
	}
}

func (t *Tracker) apply(now time.Time) {
	score := t.window.median()
	t.nearSince = mark(t.nearSince, score <= t.cfg.Near, now)
	t.farSince = mark(t.farSince, score >= t.cfg.Far, now)
	switch {
	case held(t.nearSince, t.cfg.NearDwell, now):
		t.set(Present, now)
	case t.state == Present && held(t.farSince, t.cfg.FarDwell, now):
		t.set(Away, now)
	}
}

func (t *Tracker) expire(now time.Time) {
	if t.state == Away && now.Sub(t.since) >= t.cfg.AwayExpiry {
		t.set(Unknown, now)
	}
}

func (t *Tracker) reset(now time.Time) {
	t.window = nil
	t.nearSince = time.Time{}
	t.farSince = time.Time{}
	t.set(Unknown, now)
}

func (t *Tracker) set(s State, now time.Time) {
	if t.state != s {
		t.state = s
		t.since = now
	}
}

func mark(since time.Time, holds bool, now time.Time) time.Time {
	switch {
	case !holds:
		return time.Time{}
	case since.IsZero():
		return now
	default:
		return since
	}
}

func held(since time.Time, dwell time.Duration, now time.Time) bool {
	return !since.IsZero() && now.Sub(since) >= dwell
}

func Track(ctx context.Context, sensor Sensor, cfg Config, publish func(Status)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	observations := make(chan Observation)
	done := make(chan error, 1)
	go func() {
		done <- sensor.Run(ctx, func(o Observation) {
			select {
			case observations <- o:
			case <-ctx.Done():
			}
		})
	}()

	ticker := time.NewTicker(tickInterval)
	defer ticker.Stop()

	tracker := NewTracker(cfg, time.Now())
	publish(tracker.Status())
	for {
		select {
		case o := <-observations:
			tracker.Observe(time.Now(), o)
		case <-ticker.C:
			tracker.Tick(time.Now())
		case err := <-done:
			return err
		}
		publish(tracker.Status())
	}
}
