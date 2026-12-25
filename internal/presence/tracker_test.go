package presence

import (
	"bufio"
	"context"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

type transition struct {
	at    string
	state State
}

func replay(t *testing.T, file string) []transition {
	t.Helper()
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()

	scorePattern := regexp.MustCompile(`INFO reading .* score=(-?\d+)$`)
	var tracker *Tracker
	var got []transition
	lines := bufio.NewScanner(f)
	for lines.Scan() {
		line := lines.Text()
		now, err := time.Parse("2006/01/02 15:04:05", line[:19])
		if err != nil {
			t.Fatal(err)
		}
		if tracker == nil {
			tracker = NewTracker(DefaultConfig, now)
		}
		before := tracker.Status().State
		if m := scorePattern.FindStringSubmatch(line); m != nil {
			score, err := strconv.Atoi(m[1])
			if err != nil {
				t.Fatal(err)
			}
			tracker.Observe(now, Observation{Kind: Measured, Score: score})
		} else if strings.Contains(line, "INFO link down") {
			tracker.Observe(now, Observation{Kind: Unreachable})
		}
		if after := tracker.Status().State; after != before {
			got = append(got, transition{now.Format("15:04:05"), after})
		}
	}
	if err := lines.Err(); err != nil {
		t.Fatal(err)
	}
	return got
}

func TestTracker_recordedWalks(t *testing.T) {
	tests := []struct {
		name string
		file string
		want []transition
	}{
		{
			name: "desk, next room, desk, bluetooth off and on",
			file: "testdata/walk.log",
			want: []transition{
				{"14:08:01", Present},
				{"14:10:48", Away},
				{"14:18:18", Present},
				{"14:20:37", Unknown},
				{"14:21:32", Present},
			},
		},
		{
			name: "pocket, 3 m away, first spot, second spot",
			file: "testdata/pocket.log",
			want: []transition{
				{"14:24:58", Present},
				{"14:27:52", Away},
				{"14:29:23", Present},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := replay(t, tt.file); !slices.Equal(got, tt.want) {
				t.Errorf("got  %v\nwant %v", got, tt.want)
			}
		})
	}
}

type step struct {
	after time.Duration
	o     Observation
	want  State
}

func near(after time.Duration, want State) step {
	return step{after, Observation{Kind: Measured, Score: 10}, want}
}

func far(after time.Duration, want State) step {
	return step{after, Observation{Kind: Measured, Score: 45}, want}
}

func lost(after time.Duration, want State) step {
	return step{after, Observation{Kind: Unreachable}, want}
}

func TestTracker_rules(t *testing.T) {
	arrive := []step{near(0, Unknown), near(5*time.Second, Present)}
	leave := append(slices.Clone(arrive),
		far(2*time.Second, Present), far(2*time.Second, Present), far(20*time.Second, Away))

	tests := []struct {
		name  string
		steps []step
	}{
		{"near needs its dwell time", []step{near(0, Unknown), near(4*time.Second, Unknown), near(time.Second, Present)}},
		{"far from the start is not away", []step{far(0, Unknown), far(time.Minute, Unknown)}},
		{"far needs its dwell time", leave},
		{"one far reading is ignored", append(slices.Clone(arrive),
			far(2*time.Second, Present), near(2*time.Second, Present), near(30*time.Second, Present))},
		{"between the thresholds nothing changes", append(slices.Clone(arrive),
			step{2 * time.Second, Observation{Kind: Measured, Score: 33}, Present},
			step{2 * time.Second, Observation{Kind: Measured, Score: 34}, Present},
			step{time.Minute, Observation{Kind: Measured, Score: 34}, Present})},
		{"silent while near is unknown", append(slices.Clone(arrive), lost(5*time.Second, Unknown))},
		{"silent while far becomes away", append(slices.Clone(arrive),
			far(2*time.Second, Present), far(2*time.Second, Present),
			lost(10*time.Second, Present), lost(10*time.Second, Away))},
		{"silent while away stays away", append(slices.Clone(leave), lost(5*time.Minute, Away))},
		{"away expires and does not return", append(slices.Clone(leave),
			lost(10*time.Minute, Unknown), far(2*time.Second, Unknown), far(time.Minute, Unknown))},
		{"adapter fault is unknown", append(slices.Clone(arrive),
			step{time.Second, Observation{Kind: Faulty}, Unknown})},
		{"coming back is present", append(slices.Clone(leave),
			near(2*time.Second, Away), near(2*time.Second, Away), near(5*time.Second, Present))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			tracker := NewTracker(DefaultConfig, now)
			for i, s := range tt.steps {
				now = now.Add(s.after)
				tracker.Observe(now, s.o)
				if got := tracker.Status().State; got != s.want {
					t.Fatalf("step %d: got %s, want %s", i, got, s.want)
				}
			}
		})
	}
}

type sensorFunc func(ctx context.Context, emit func(Observation)) error

func (f sensorFunc) Run(ctx context.Context, emit func(Observation)) error { return f(ctx, emit) }

func TestTrack_silentSensorBecomesUnknown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		sensor := sensorFunc(func(ctx context.Context, emit func(Observation)) error {
			for range 5 {
				emit(Observation{Kind: Measured, Score: 10})
				time.Sleep(2 * time.Second)
			}
			<-ctx.Done()
			return nil
		})
		var last Status
		var states []State
		done := make(chan error, 1)
		go func() {
			done <- Track(ctx, sensor, DefaultConfig, func(s Status) {
				if s.State != last.State {
					states = append(states, s.State)
				}
				last = s
			})
		}()
		time.Sleep(2 * time.Minute)
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if want := []State{Unknown, Present, Unknown}; !slices.Equal(states, want) {
			t.Errorf("got %v, want %v", states, want)
		}
		if last.Score != nil {
			t.Errorf("stale score %d", *last.Score)
		}
	})
}
