package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"time"

	"github.com/nandor-magyar/francis-beacon/internal/presence"
)

const (
	connectTimeout = 45 * time.Second
	sampleTime     = 30 * time.Second
	minGap         = 3
	defaultGap     = 8
)

type place struct {
	title  string
	action string
	travel time.Duration
}

var places = []place{
	{"your first usual spot", "put the phone where you usually keep it at the desk", 5 * time.Second},
	{"your second usual spot", "move the phone to the other usual spot, for example your pocket, and sit down", 10 * time.Second},
	{"elsewhere in the room", "take the phone a few metres away, in the same room", 20 * time.Second},
	{"away", "take the phone to where you count as away, for example the next room", 40 * time.Second},
}

type recorder struct {
	mu          sync.Mutex
	window      presence.Window
	recording   bool
	scores      []int
	unreachable int
	connected   chan struct{}
	once        sync.Once
}

func (r *recorder) observe(o presence.Observation) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch o.Kind {
	case presence.Measured:
		r.once.Do(func() { close(r.connected) })
		score := r.window.Add(o.Score)
		if r.recording {
			r.scores = append(r.scores, score)
		}
	case presence.Unreachable:
		if r.recording {
			r.unreachable++
		}
	}
}

func (r *recorder) start() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.recording, r.window, r.scores, r.unreachable = true, nil, nil, 0
}

func (r *recorder) stop() ([]int, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.recording = false
	return r.scores, r.unreachable
}

func measure(ctx context.Context, sensor presence.Sensor, in io.Reader, out io.Writer) (err error) {
	ctx, cancel := context.WithCancel(ctx)
	rec := &recorder{connected: make(chan struct{})}
	done := make(chan error, 1)
	go func() { done <- sensor.Run(ctx, rec.observe) }()
	defer func() {
		cancel()
		err = errors.Join(err, <-done)
	}()

	say := func(format string, args ...any) { _, _ = fmt.Fprintf(out, format, args...) }
	say("Keep the phone close to this computer, with Bluetooth on. Connecting...\n")
	select {
	case <-rec.connected:
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(connectTimeout):
		return errors.New("the phone did not answer; check PHONE_ADDRESS and that Bluetooth is on")
	}

	enter := bufio.NewReader(in)
	results := make([][]int, len(places))
	for i, p := range places {
		say("\n%d of %d: %s\nPress Enter, then %s.\nMeasuring starts %.0f s after that and takes %.0f s. ",
			i+1, len(places), p.title, p.action, p.travel.Seconds(), sampleTime.Seconds())
		if err := waitEnter(ctx, enter); err != nil {
			return err
		}
		if err := wait(ctx, p.travel); err != nil {
			return err
		}
		say("Measuring...\n")
		rec.start()
		if err := wait(ctx, sampleTime); err != nil {
			return err
		}
		scores, unreachable := rec.stop()
		results[i] = scores
		say("\a%s\n", describeScores(scores, unreachable))
	}

	here := slices.Concat(results[0], results[1])
	if len(results[0]) == 0 || len(results[1]) == 0 {
		return errors.New("no readings from one of your usual spots, so there is nothing to recommend")
	}
	near, far, note, err := recommend(here, results[2], results[3])
	if err != nil {
		return err
	}
	say("\n%s\n\nRecommended settings:\n\nNEAR_SCORE=%d\nFAR_SCORE=%d\n", note, near, far)
	return nil
}

func describeScores(scores []int, unreachable int) string {
	if len(scores) == 0 {
		return fmt.Sprintf("Done. No readings, %d failed attempts to reach the phone.", unreachable)
	}
	return fmt.Sprintf("Done. Scores %d to %d in %d readings.", slices.Min(scores), slices.Max(scores), len(scores))
}

func recommend(here, room, away []int) (near, far int, note string, err error) {
	highest := slices.Max(here)
	limit := highest + defaultGap
	if len(away) > 0 {
		limit = slices.Min(away)
		if limit-highest < minGap {
			return 0, 0, "", fmt.Errorf("your usual spots reach a score of %d and away starts at %d, which is too close to tell them apart", highest, limit)
		}
	}
	note = "Elsewhere in the room looks like your usual spots, so it does not count as away."
	if len(room) == 0 {
		note = "The phone was out of reach elsewhere in the room."
	} else if low := lowTenth(room); low-highest >= minGap {
		note = "Elsewhere in the room counts as away."
		if len(away) == 0 {
			limit = low
		}
		limit = min(limit, low)
	}
	margin := (limit - highest) / 3
	return highest + margin, limit - margin, note, nil
}

func lowTenth(scores []int) int {
	sorted := slices.Sorted(slices.Values(scores))
	return sorted[len(sorted)/10]
}

func waitEnter(ctx context.Context, in *bufio.Reader) error {
	read := make(chan error, 1)
	go func() {
		_, err := in.ReadString('\n')
		read <- err
	}()
	select {
	case err := <-read:
		if err != nil {
			return fmt.Errorf("measure needs a terminal: %w", err)
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func wait(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
