package client

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/nandor-magyar/francis-beacon/internal/presence"
)

const (
	silenceTimeout = 45 * time.Second
	firstBackoff   = time.Second
	maxBackoff     = 30 * time.Second
)

var (
	errSilent = errors.New("the server went silent")
	errEnded  = errors.New("the server closed the stream")
)

type Client struct {
	events string
	http   *http.Client
}

func New(baseURL string) (*Client, error) {
	u, err := url.Parse(baseURL)
	if err != nil {
		return nil, fmt.Errorf("parse server url: %w", err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("server url %q must look like http://host:8787", baseURL)
	}
	return &Client{events: u.JoinPath("events").String(), http: &http.Client{}}, nil
}

func (c *Client) Run(ctx context.Context, publish func(presence.Status), lost func(error)) {
	backoff := firstBackoff
	for {
		err := c.stream(ctx, func(s presence.Status) {
			backoff = firstBackoff
			publish(s)
		})
		if ctx.Err() != nil {
			return
		}
		lost(err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

func (c *Client) stream(ctx context.Context, publish func(presence.Status)) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	silence := time.AfterFunc(silenceTimeout, func() { cancel(errSilent) })
	defer silence.Stop()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.events, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	resp, err := c.http.Do(req)
	if err != nil {
		return cause(ctx, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the server answered %s", resp.Status)
	}

	var event, data string
	lines := bufio.NewScanner(resp.Body)
	for lines.Scan() {
		silence.Reset(silenceTimeout)
		line := lines.Text()
		if line != "" {
			field, value, _ := strings.Cut(line, ":")
			value = strings.TrimPrefix(value, " ")
			switch field {
			case "event":
				event = value
			case "data":
				data = value
			}
			continue
		}
		if event == "state" {
			var status presence.Status
			if err := json.Unmarshal([]byte(data), &status); err != nil {
				return fmt.Errorf("decode state: %w", err)
			}
			if !status.State.Valid() {
				return fmt.Errorf("the server sent an unknown state %q", status.State)
			}
			publish(status)
		}
		event, data = "", ""
	}
	if err := lines.Err(); err != nil {
		return cause(ctx, err)
	}
	return errEnded
}

func cause(ctx context.Context, err error) error {
	if errors.Is(context.Cause(ctx), errSilent) {
		return errSilent
	}
	if failed, ok := errors.AsType[*url.Error](err); ok {
		return failed.Err
	}
	return err
}
