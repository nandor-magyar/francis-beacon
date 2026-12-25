package desktop

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/nandor-magyar/francis-beacon/internal/presence"
)

const commandTimeout = 5 * time.Second

type Desktop struct {
	path   string
	notify bool
	run    func(name string, args ...string) error

	last  presence.State
	known bool
	lost  bool
}

func New(runtimeDir string, notify bool) (*Desktop, error) {
	if runtimeDir == "" {
		return nil, errors.New("XDG_RUNTIME_DIR is not set")
	}
	d := &Desktop{path: filepath.Join(runtimeDir, "presence"), notify: notify, run: runCommand}
	previous, err := os.ReadFile(d.path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("read state file: %w", err)
	}
	d.last = presence.State(strings.TrimSpace(string(previous)))
	return d, nil
}

func (d *Desktop) Update(s presence.Status) {
	d.lost = false
	d.apply(s.State, func() { d.send(summary(s), describe(s.State)) })
}

func (d *Desktop) Lost(err error) {
	if d.lost {
		return
	}
	d.lost = true
	slog.Warn("lost the server", "error", err)
	d.apply(presence.Unknown, nil)
	d.send("lost the server", err.Error())
}

func (d *Desktop) Close() error {
	if err := os.Remove(d.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove state file: %w", err)
	}
	if d.last == presence.Present {
		d.restartIdle()
	}
	return nil
}

func (d *Desktop) apply(state presence.State, announce func()) {
	if d.known && state == d.last {
		return
	}
	if err := d.write(state); err != nil {
		slog.Error("cannot write the state file", "error", err)
		return
	}
	slog.Info("state", "state", state)
	if d.last == presence.Present && state != presence.Present {
		d.restartIdle()
	}
	d.last = state
	d.known = true
	if announce != nil {
		announce()
	}
}

func (d *Desktop) write(state presence.State) error {
	tmp, err := os.CreateTemp(filepath.Dir(d.path), ".presence-*")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(tmp, state)
	err = errors.Join(err, tmp.Close())
	if err == nil {
		err = os.Rename(tmp.Name(), d.path)
	}
	if err != nil {
		return errors.Join(err, os.Remove(tmp.Name()))
	}
	return nil
}

func (d *Desktop) restartIdle() {
	if err := d.run("systemctl", "--user", "--no-block", "--job-mode=fail", "try-restart", "swayidle.service"); err != nil {
		slog.Error("cannot restart swayidle", "error", err)
	}
}

func (d *Desktop) send(title, body string) {
	if !d.notify {
		return
	}
	if err := d.run("notify-send", "--app-name=francis-beacon", "--", title, body); err != nil {
		slog.Warn("cannot send a notification", "error", err)
	}
}

func summary(s presence.Status) string {
	if s.Score == nil {
		return string(s.State)
	}
	return fmt.Sprintf("%s, score %d", s.State, *s.Score)
}

func describe(s presence.State) string {
	switch s {
	case presence.Present:
		return "The screen stays unlocked for longer."
	case presence.Away:
		return "The screen locks sooner."
	default:
		return "The screen locks at the normal time."
	}
}

func runCommand(name string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(string(out)))
	}
	return nil
}
