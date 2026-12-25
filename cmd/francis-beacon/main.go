package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/nandor-magyar/francis-beacon/internal/bluetooth"
	"github.com/nandor-magyar/francis-beacon/internal/client"
	"github.com/nandor-magyar/francis-beacon/internal/desktop"
	"github.com/nandor-magyar/francis-beacon/internal/presence"
	"github.com/nandor-magyar/francis-beacon/internal/server"
)

const (
	listenAddress   = ":8787"
	shutdownTimeout = 5 * time.Second
)

const usage = `francis-beacon tells your desktop whether you are at the desk.

Usage:
  francis-beacon run      measure the phone here and act on this desktop
  francis-beacon server   measure the phone here and publish the state on port 8787
  francis-beacon client   follow a server and act on this desktop
  francis-beacon measure  walk through four places and recommend settings

Run "francis-beacon <command> -h" for the flags of a command.

Settings for run, server and measure, from the environment:
  PHONE_ADDRESS   Bluetooth address of the phone, required
  NEAR_SCORE      at or below is near (default 32)
  FAR_SCORE       at or above is far (default 35)
  NEAR_DWELL      time near before "present" (default 5s)
  FAR_DWELL       time far before "away" (default 20s)
  AWAY_EXPIRY     time before "away" becomes "unknown" (default 10m)
`

var errUsage = errors.New("usage")

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := execute(ctx, os.Args[1:])
	stop()
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
	case errors.Is(err, errUsage):
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	default:
		_, _ = fmt.Fprintln(os.Stderr, "francis-beacon:", err)
		os.Exit(1)
	}
}

func execute(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("%w: choose a command\n\n%s", errUsage, usage)
	}
	command, args := args[0], args[1:]
	flags := flag.NewFlagSet("francis-beacon "+command, flag.ContinueOnError)

	switch command {
	case "run":
		notify := notifyFlag(flags)
		manage := manageFlag(flags)
		if err := parse(flags, args); err != nil {
			return err
		}
		return runLocal(ctx, *notify, *manage)
	case "server":
		manage := manageFlag(flags)
		if err := parse(flags, args); err != nil {
			return err
		}
		return runServer(ctx, *manage)
	case "client":
		url := flags.String("url", "", "base `URL` of the server, for example http://refinery:8787")
		notify := notifyFlag(flags)
		if err := parse(flags, args); err != nil {
			return err
		}
		return runClient(ctx, *url, *notify)
	case "measure":
		manage := manageFlag(flags)
		if err := parse(flags, args); err != nil {
			return err
		}
		return runMeasure(ctx, *manage, os.Stdin, os.Stdout)
	case "help", "-h", "-help", "--help":
		fmt.Print(usage)
		return nil
	default:
		return fmt.Errorf("%w: unknown command %q\n\n%s", errUsage, command, usage)
	}
}

func notifyFlag(flags *flag.FlagSet) *string {
	return flags.String("notify", "all", "desktop notifications, `all` or off")
}

func manageFlag(flags *flag.FlagSet) *bool {
	return flags.Bool("manage-adapter", false, "turn the Bluetooth adapter on, and off again at exit")
}

func parse(flags *flag.FlagSet, args []string) error {
	flags.SetOutput(io.Discard)
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			flags.SetOutput(os.Stdout)
			flags.Usage()
			return err
		}
		return fmt.Errorf("%w: %w", errUsage, err)
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("%w: unexpected argument %q", errUsage, flags.Arg(0))
	}
	return nil
}

func openDesktop(notify string) (*desktop.Desktop, error) {
	if notify != "all" && notify != "off" {
		return nil, fmt.Errorf("%w: --notify must be all or off", errUsage)
	}
	return desktop.New(os.Getenv("XDG_RUNTIME_DIR"), notify == "all")
}

func openSensor(manage bool, level slog.Level) (*bluetooth.Sensor, error) {
	phone, err := phoneAddress(os.Getenv)
	if err != nil {
		return nil, err
	}
	if err := checkCapabilities(); err != nil {
		return nil, err
	}
	return bluetooth.NewSensor(phone, manage, level), nil
}

func runLocal(ctx context.Context, notify string, manage bool) (err error) {
	cfg, err := thresholds(os.Getenv)
	if err != nil {
		return err
	}
	sensor, err := openSensor(manage, slog.LevelDebug)
	if err != nil {
		return err
	}
	d, err := openDesktop(notify)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, d.Close()) }()
	return presence.Track(ctx, sensor, cfg, d.Update)
}

func runClient(ctx context.Context, url, notify string) (err error) {
	c, err := client.New(url)
	if err != nil {
		return fmt.Errorf("%w: %w", errUsage, err)
	}
	d, err := openDesktop(notify)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, d.Close()) }()
	c.Run(ctx, d.Update, d.Lost)
	return nil
}

func runServer(ctx context.Context, manage bool) error {
	cfg, err := thresholds(os.Getenv)
	if err != nil {
		return err
	}
	sensor, err := openSensor(manage, slog.LevelInfo)
	if err != nil {
		return err
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp4", listenAddress)
	if err != nil {
		return err
	}
	return serve(ctx, listener, sensor, cfg)
}

func serve(ctx context.Context, listener net.Listener, sensor presence.Sensor, cfg presence.Config) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	states := server.New()
	httpServer := &http.Server{
		Handler:           states.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	served := make(chan error, 1)
	go func() {
		err := httpServer.Serve(listener)
		cancel()
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		served <- err
	}()

	err := presence.Track(ctx, sensor, cfg, states.Publish)
	cancel()
	shutdown, done := context.WithTimeout(context.Background(), shutdownTimeout)
	defer done()
	return errors.Join(err, httpServer.Shutdown(shutdown), <-served)
}

func runMeasure(ctx context.Context, manage bool, in io.Reader, out io.Writer) error {
	sensor, err := openSensor(manage, slog.LevelDebug)
	if err != nil {
		return err
	}
	return measure(ctx, sensor, in, out)
}
