package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nandor-magyar/francis-beacon/internal/presence"
)

type sensorFunc func(ctx context.Context, emit func(presence.Observation)) error

func (f sensorFunc) Run(ctx context.Context, emit func(presence.Observation)) error {
	return f(ctx, emit)
}

func TestExecute_usageErrors(t *testing.T) {
	for _, args := range [][]string{
		nil,
		{"dance"},
		{"client"},
		{"client", "--url", "refinery"},
		{"client", "--url", "http://refinery", "--notify", "maybe"},
		{"server", "extra"},
	} {
		if err := execute(t.Context(), args); !errors.Is(err, errUsage) {
			t.Errorf("%q: got %v", args, err)
		}
	}
}

func TestServe(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	emitted := make(chan struct{})
	sensor := sensorFunc(func(ctx context.Context, emit func(presence.Observation)) error {
		emit(presence.Observation{Kind: presence.Measured, Score: 7})
		emit(presence.Observation{Kind: presence.Measured, Score: 7})
		close(emitted)
		<-ctx.Done()
		return nil
	})
	done := make(chan error, 1)
	go func() { done <- serve(ctx, listener, sensor, presence.DefaultConfig) }()
	<-emitted

	base := "http://" + listener.Addr().String()
	events, err := http.Get(base + "/events")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = events.Body.Close() }()
	resp, err := http.Get(base + "/state")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var status presence.Status
	if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
		t.Fatal(err)
	}
	if status.State != presence.Unknown || status.Score == nil || *status.Score != 7 {
		t.Errorf("got %+v", status)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(4 * time.Second):
		t.Error("did not stop while a client was following /events")
	}
}

func TestThresholds(t *testing.T) {
	env := map[string]string{"NEAR_SCORE": "20", "FAR_DWELL": "30s"}
	cfg, err := thresholds(func(name string) string { return env[name] })
	if err != nil {
		t.Fatal(err)
	}
	want := presence.DefaultConfig
	want.Near = 20
	want.FarDwell = 30 * time.Second
	if cfg != want {
		t.Errorf("got %+v", cfg)
	}
	for _, bad := range []map[string]string{{"NEAR_SCORE": "x"}, {"NEAR_SCORE": "40"}, {"AWAY_EXPIRY": "0s"}, {"FAR_DWELL": "20"}} {
		if _, err := thresholds(func(name string) string { return bad[name] }); !errors.Is(err, errUsage) {
			t.Errorf("%v: got %v", bad, err)
		}
	}
}

func TestCapabilityHelp(t *testing.T) {
	if got := capabilityHelp("/home/me/it's/francis-beacon"); !strings.Contains(got,
		`  sudo setcap cap_net_admin,cap_net_raw+ep '/home/me/it'\''s/francis-beacon'`+"\n") {
		t.Errorf("got %s", got)
	}
	if got := capabilityHelp("/nix/store/abc/bin/francis-beacon"); !strings.Contains(got,
		`sudo setcap cap_net_admin,cap_net_raw+ep /usr/local/bin/francis-beacon`+"\n") {
		t.Errorf("got %s", got)
	}
}

func TestMeasure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		sensor := sensorFunc(func(ctx context.Context, emit func(presence.Observation)) error {
			for ctx.Err() == nil {
				score := 10
				switch at := time.Since(start); {
				case at > 135*time.Second:
					score = 48
				case at > 85*time.Second:
					score = 36
				case at > 36*time.Second:
					score = 24
				}
				emit(presence.Observation{Kind: presence.Measured, Score: score})
				select {
				case <-time.After(2 * time.Second):
				case <-ctx.Done():
				}
			}
			return nil
		})
		var out strings.Builder
		if err := measure(t.Context(), sensor, strings.NewReader("\n\n\n\n"), &out); err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(out.String(), "Elsewhere in the room counts as away.\n\nRecommended settings:\n\nNEAR_SCORE=28\nFAR_SCORE=32\n") {
			t.Errorf("got:\n%s", out.String())
		}
	})
}

func TestRecommend(t *testing.T) {
	tests := []struct {
		name             string
		here, room, away []int
		near, far        int
		wantErr          bool
	}{
		{"everything is distinct", []int{10, 30}, []int{35, 40}, []int{42, 50}, 31, 34, false},
		{"the room looks like the desk", []int{10, 20}, []int{15, 22}, []int{41, 50}, 27, 34, false},
		{"away is out of reach", []int{10, 20}, []int{15, 22}, nil, 22, 26, false},
		{"away looks like the desk", []int{10, 20}, []int{15, 22}, []int{21, 50}, 0, 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			near, far, _, err := recommend(tt.here, tt.room, tt.away)
			if (err != nil) != tt.wantErr || near != tt.near || far != tt.far {
				t.Errorf("got near %d, far %d, err %v", near, far, err)
			}
		})
	}
}
