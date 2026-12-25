package desktop

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nandor-magyar/francis-beacon/internal/presence"
)

type fixture struct {
	*Desktop
	commands []string
}

func setup(t *testing.T, previous string) *fixture {
	t.Helper()
	dir := t.TempDir()
	if previous != "" {
		if err := os.WriteFile(filepath.Join(dir, "presence"), []byte(previous), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	d, err := New(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{Desktop: d}
	d.run = func(name string, args ...string) error {
		if name == "notify-send" {
			name += " " + args[2]
		}
		f.commands = append(f.commands, name)
		return nil
	}
	return f
}

func (f *fixture) content(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

func status(s presence.State) presence.Status { return presence.Status{State: s} }

func TestDesktop_Update(t *testing.T) {
	f := setup(t, "")
	score := 40
	for _, s := range []presence.Status{
		status(presence.Unknown),
		status(presence.Present),
		status(presence.Present),
		{State: presence.Away, Score: &score},
		status(presence.Unknown),
	} {
		f.Update(s)
		if got := f.content(t); got != string(s.State) {
			t.Errorf("file says %q, want %q", got, s.State)
		}
	}
	want := []string{
		"notify-send unknown",
		"notify-send present",
		"systemctl",
		"notify-send away, score 40",
		"notify-send unknown",
	}
	if !slices.Equal(f.commands, want) {
		t.Errorf("got  %q\nwant %q", f.commands, want)
	}
	entries, err := os.ReadDir(filepath.Dir(f.path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("left temporary files behind: %v", entries)
	}
}

func TestDesktop_staleFileFromACrash(t *testing.T) {
	f := setup(t, "present\n")
	f.Update(status(presence.Unknown))
	if want := []string{"systemctl", "notify-send unknown"}; !slices.Equal(f.commands, want) {
		t.Errorf("got %q, want %q", f.commands, want)
	}
}

func TestDesktop_Lost(t *testing.T) {
	f := setup(t, "")
	f.Update(status(presence.Present))
	f.commands = nil
	for range 3 {
		f.Lost(errors.New("connection refused"))
	}
	if got := f.content(t); got != "unknown" {
		t.Errorf("file says %q", got)
	}
	if want := []string{"systemctl", "notify-send lost the server"}; !slices.Equal(f.commands, want) {
		t.Errorf("got %q, want %q", f.commands, want)
	}
}

func TestDesktop_Close(t *testing.T) {
	f := setup(t, "")
	f.Update(status(presence.Present))
	f.commands = nil
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(f.path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("state file still exists: %v", err)
	}
	if want := []string{"systemctl"}; !slices.Equal(f.commands, want) {
		t.Errorf("got %q, want %q", f.commands, want)
	}
}
