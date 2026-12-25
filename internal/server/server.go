package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/nandor-magyar/francis-beacon/internal/presence"
)

const (
	keepaliveInterval = 15 * time.Second
	writeTimeout      = 10 * time.Second
	hungAfter         = time.Minute
)

type Server struct {
	mu          sync.Mutex
	status      presence.Status
	subscribers map[chan presence.Status]struct{}
}

func New() *Server {
	now := time.Now()
	return &Server{
		status:      presence.Status{State: presence.Unknown, Since: now.UTC().Truncate(time.Second), Observed: now},
		subscribers: make(map[chan presence.Status]struct{}),
	}
}

func (s *Server) Publish(status presence.Status) {
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := status.State != s.status.State
	s.status = status
	if !changed {
		return
	}
	for ch := range s.subscribers {
		select {
		case <-ch:
		default:
		}
		ch <- status
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /state", s.state)
	mux.HandleFunc("GET /events", s.events)
	mux.HandleFunc("GET /healthz", s.healthz)
	return mux
}

func (s *Server) current() presence.Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

func (s *Server) state(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s.current())
}

func (s *Server) healthz(w http.ResponseWriter, _ *http.Request) {
	if time.Since(s.current().Observed) > hungAfter {
		http.Error(w, "the sensor loop is not running", http.StatusServiceUnavailable)
		return
	}
	_, _ = fmt.Fprintln(w, "ok")
}

func (s *Server) subscribe() (chan presence.Status, func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ch := make(chan presence.Status, 1)
	ch <- s.status
	s.subscribers[ch] = struct{}{}
	return ch, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.subscribers, ch)
	}
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	ch, unsubscribe := s.subscribe()
	defer unsubscribe()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	rc := http.NewResponseController(w)
	send := func(text string) bool {
		if err := rc.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
			return false
		}
		if _, err := fmt.Fprint(w, text); err != nil {
			return false
		}
		return rc.Flush() == nil
	}

	keepalive := time.NewTicker(keepaliveInterval)
	defer keepalive.Stop()
	for {
		var text string
		select {
		case <-r.Context().Done():
			return
		case <-keepalive.C:
			text = ": keepalive\n\n"
		case status := <-ch:
			data, err := json.Marshal(status)
			if err != nil {
				return
			}
			text = fmt.Sprintf("event: state\ndata: %s\n\n", data)
		}
		if !send(text) {
			return
		}
	}
}
