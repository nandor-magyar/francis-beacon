package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nandor-magyar/francis-beacon/internal/presence"
)

func get(s *Server, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	return w
}

func TestServer_state(t *testing.T) {
	s := New()
	since := time.Date(2026, 12, 21, 14, 3, 11, 0, time.UTC)
	score := -6
	tests := []struct {
		name   string
		status presence.Status
		want   string
	}{
		{"with a score", presence.Status{State: presence.Present, Score: &score, Since: since},
			`{"state":"present","score":-6,"since":"2026-12-21T14:03:11Z"}`},
		{"without a score", presence.Status{State: presence.Unknown, Since: since},
			`{"state":"unknown","score":null,"since":"2026-12-21T14:03:11Z"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s.Publish(tt.status)
			if got := strings.TrimSpace(get(s, "/state").Body.String()); got != tt.want {
				t.Errorf("got  %s\nwant %s", got, tt.want)
			}
		})
	}
}

func TestServer_healthz(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := New()
		if code := get(s, "/healthz").Code; code != http.StatusOK {
			t.Errorf("at startup: %d", code)
		}
		time.Sleep(2 * time.Minute)
		if code := get(s, "/healthz").Code; code != http.StatusServiceUnavailable {
			t.Errorf("hung sensor: %d", code)
		}
		s.Publish(presence.Status{State: presence.Unknown, Observed: time.Now()})
		if code := get(s, "/healthz").Code; code != http.StatusOK {
			t.Errorf("running sensor: %d", code)
		}
	})
}
