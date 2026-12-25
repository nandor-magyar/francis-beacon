# francis-beacon

swayidle knows you stopped typing. francis-beacon knows you left.

It changes the configuration of a tiling window manager desktop based on whether
you are at the desk. It reads the signal strength of the Bluetooth link to your
phone. The phone needs no app.

**Status:** early. The Bluetooth measurement works on real hardware, with one
phone and one adapter. The commands below are written and tested with recordings
of that hardware, but none of them has run on a real desktop yet. `run` has not
been tried on a laptop, and a phone that was never paired with the computer has not
been tried either.

## Use case

A fixed idle timeout is wrong in both directions:

- You sit at the desk and read, and the screen locks after 3 minutes.
- You walk away, and the screen stays unlocked for those same 3 minutes.

If your phone is close, you are probably there too, so the desktop can pick its
settings from that. The first setting is the idle lock. This is what I use:

| Phone | Screen locks after | Displays turn off after |
|---|---|---|
| at the desk | 60 min idle | 60 min 30 s idle |
| gone | 60 s idle | 3 min 30 s idle |
| can't tell | 3 min idle | 3 min 30 s idle |

"Can't tell" is the normal behaviour of the desktop. It applies whenever
Bluetooth is off or nothing can be measured. Coming back to the desk never unlocks
the screen.

## Commands

It is one binary:

| Command | What it does |
|---|---|
| `francis-beacon run` | Measures the phone with this computer's Bluetooth adapter and acts on this desktop. This is the one for a laptop. |
| `francis-beacon server` | Measures the phone and publishes the state over HTTP on port 8787. |
| `francis-beacon client --url http://host:8787` | Follows a server and acts on this desktop. |
| `francis-beacon measure` | Walks you through four places and recommends settings. |

`server` and `client` are for a desktop without a Bluetooth adapter. Mine has
none, so a small k3s node next to the desk does the measuring.

## Getting started

Build it, and find the Bluetooth address of your phone in its settings:

```sh
CGO_ENABLED=0 go build ./cmd/francis-beacon
export PHONE_ADDRESS=...
```

`run`, `server` and `measure` need two capabilities to read the signal. If they
are missing, the program prints the command that grants them. `client` needs none.

Then find the thresholds for your phone and adapter:

```sh
./francis-beacon measure
```

It measures two places where you usually keep the phone, one elsewhere in the
room and one away, and prints `NEAR_SCORE` and `FAR_SCORE`. Set those in the
environment and start `./francis-beacon run`.

## swayidle

`run` and `client` write `present`, `away` or `unknown` to
`$XDG_RUNTIME_DIR/presence`. Your swayidle commands decide what that means:

```sh
swayidle -w \
  timeout 60   '[ "$(cat "$XDG_RUNTIME_DIR/presence")" = away ] && swaylock -f' \
  timeout 180  '[ "$(cat "$XDG_RUNTIME_DIR/presence")" != present ] && swaylock -f' \
  timeout 3600 'swaylock -f'
```

Run swayidle as the systemd user service `swayidle.service`. francis-beacon
restarts that service when you leave, so that the idle countdown starts again.

Another window manager or another setting works the same way: read the file.

## Limits

- It detects the phone, not the person. A phone left at the desk counts as
  `present`, so keep a lock timeout for that state too.
- A Bluetooth address can be copied. Someone near the desk who imitates the phone
  can hold the state at `present`. That delays the lock, and it never unlocks
  the screen.
- The HTTP endpoint of `server` has no authentication and tells any caller whether
  you are at the desk. Expose it only on a network you trust. `run` opens no port.
- Linux only.

## Design

- [Measuring and server](refinery-presence-service.md): the sensor, the state
  rules, the HTTP interface and the deployment.
- [Desktop](giorgio-presence-client.md): the state file, swayidle and
  notifications.
