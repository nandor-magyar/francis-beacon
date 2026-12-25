package main

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nandor-magyar/francis-beacon/internal/bluetooth"
	"github.com/nandor-magyar/francis-beacon/internal/presence"
)

func phoneAddress(getenv func(string) string) (bluetooth.Address, error) {
	value := getenv("PHONE_ADDRESS")
	if value == "" {
		return bluetooth.Address{}, fmt.Errorf("%w: set PHONE_ADDRESS to the Bluetooth address of the phone", errUsage)
	}
	address, err := bluetooth.ParseAddress(value)
	if err != nil {
		return bluetooth.Address{}, fmt.Errorf("%w: PHONE_ADDRESS: %w", errUsage, err)
	}
	return address, nil
}

func thresholds(getenv func(string) string) (presence.Config, error) {
	cfg := presence.DefaultConfig
	err := errors.Join(
		fromEnv(getenv, "NEAR_SCORE", &cfg.Near, strconv.Atoi),
		fromEnv(getenv, "FAR_SCORE", &cfg.Far, strconv.Atoi),
		fromEnv(getenv, "NEAR_DWELL", &cfg.NearDwell, time.ParseDuration),
		fromEnv(getenv, "FAR_DWELL", &cfg.FarDwell, time.ParseDuration),
		fromEnv(getenv, "AWAY_EXPIRY", &cfg.AwayExpiry, time.ParseDuration),
	)
	if err == nil {
		err = cfg.Validate()
	}
	if err != nil {
		return presence.Config{}, fmt.Errorf("%w: %w", errUsage, err)
	}
	return cfg, nil
}

func fromEnv[T any](getenv func(string) string, name string, target *T, parse func(string) (T, error)) error {
	value := getenv(name)
	if value == "" {
		return nil
	}
	parsed, err := parse(value)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	*target = parsed
	return nil
}

func checkCapabilities() error {
	header := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	var data [2]unix.CapUserData
	if err := unix.Capget(&header, &data[0]); err != nil {
		return fmt.Errorf("read capabilities: %w", err)
	}
	const needed = 1<<unix.CAP_NET_ADMIN | 1<<unix.CAP_NET_RAW
	if data[0].Effective&needed == needed {
		return nil
	}
	path, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find own path: %w", err)
	}
	return errors.New(capabilityHelp(path))
}

func capabilityHelp(path string) string {
	const setcap = "sudo setcap cap_net_admin,cap_net_raw+ep "
	if strings.HasPrefix(path, "/nix/store/") {
		const target = "/usr/local/bin/francis-beacon"
		return "reading the Bluetooth signal needs two capabilities, and files in the Nix store cannot hold them.\n" +
			"Run this after every update, then start " + target + ":\n\n" +
			"  sudo install -D -m 755 " + quote(path) + " " + target + " && " + setcap + target + "\n"
	}
	return "reading the Bluetooth signal needs two capabilities.\n" +
		"Run this after every update, then start francis-beacon again:\n\n" +
		"  " + setcap + quote(path) + "\n"
}

func quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
