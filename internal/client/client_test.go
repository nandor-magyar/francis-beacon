package client

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nandor-magyar/francis-beacon/internal/presence"
	"github.com/nandor-magyar/francis-beacon/internal/server"
)

type record struct {
	states []presence.State
	losses []error
}

func follow(t *testing.T, handler http.Handler, script func()) record {
	t.Helper()
	srv := httptest.NewTestServer(t, handler)
	c, err := New("http://refinery:8787")
	if err != nil {
		t.Fatal(err)
	}
	c.http = srv.Client()
	ctx, cancel := context.WithCancel(t.Context())
	var got record
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.Run(ctx,
			func(s presence.Status) { got.states = append(got.states, s.State) },
			func(err error) { got.losses = append(got.losses, err) })
	}()
	synctest.Wait()
	script()
	cancel()
	<-done
	return got
}

func TestClient_followsServer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := server.New()
		score := 10
		got := follow(t, s.Handler(), func() {
			for _, state := range []presence.State{presence.Present, presence.Present, presence.Away} {
				time.Sleep(2 * time.Minute)
				s.Publish(presence.Status{State: state, Score: &score, Observed: time.Now()})
				synctest.Wait()
			}
		})
		want := []presence.State{presence.Unknown, presence.Present, presence.Away}
		if !slices.Equal(got.states, want) {
			t.Errorf("got %v, want %v", got.states, want)
		}
		if len(got.losses) != 0 {
			t.Errorf("lost a healthy server: %v", got.losses)
		}
	})
}

func TestClient_losesServer(t *testing.T) {
	tests := []struct {
		name    string
		handler http.HandlerFunc
		want    error
	}{
		{"silent before the response", func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }, errSilent},
		{"silent after an event", func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("event: state\ndata: {\"state\":\"present\"}\n\n"))
			_ = http.NewResponseController(w).Flush()
			<-r.Context().Done()
		}, errSilent},
		{"stream ends", func(http.ResponseWriter, *http.Request) {}, errEnded},
		{"error status", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }, nil},
		{"invalid state", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("event: state\ndata: {\"state\":\"here\"}\n\n"))
		}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				got := follow(t, tt.handler, func() {
					time.Sleep(silenceTimeout + time.Second)
					synctest.Wait()
				})
				if len(got.losses) == 0 {
					t.Fatal("did not notice the loss within 46 s")
				}
				if tt.want != nil && !errors.Is(got.losses[0], tt.want) {
					t.Errorf("got %v, want %v", got.losses[0], tt.want)
				}
			})
		})
	}
}

func TestNew_rejectsBadURL(t *testing.T) {
	for _, bad := range []string{"", "refinery:8787", "ftp://refinery", "http://"} {
		if _, err := New(bad); err == nil {
			t.Errorf("New(%q) succeeded", bad)
		}
	}
}
