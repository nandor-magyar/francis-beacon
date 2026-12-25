# Presence-aware screen lock on giorgio

The screen lock on my desktop `giorgio` depends on whether my phone is near the
desk. A [service](refinery-presence-service.md) on the k3s node `refinery`
reports that state. This document covers the client that runs on giorgio, and
what swayidle does with the state.

The client is `francis-beacon client`. On a computer with its own Bluetooth
adapter, `francis-beacon run` treats the desktop in the same way, without a server.
The swayidle configuration and the systemd user service live in my dotfiles.

## Server interface

- `GET /state` returns `{"state": "present"|"away"|"unknown", "score": <number|null>, "since": "<ISO time>"}`.
- `GET /events` is a server-sent events stream. It sends the current state on
  connect, then one event per change (`event: state`, `data: <same JSON>`), and
  a `: keepalive` comment every 15 s.

## Lock behaviour

The client writes the current state to `$XDG_RUNTIME_DIR/presence`. swayidle's
commands read that file when a timeout fires. A missing file means `unknown`.

| Idle for | present | away | unknown |
|---|---|---|---|
| 60 s | nothing | lock | nothing |
| 180 s | nothing | lock | lock |
| 210 s | nothing | displays off | displays off |
| 60 min | lock | | |
| 60 min 30 s | displays off | | |

- The `unknown` column is the behaviour without this project. It is the fallback
  whenever the server is unreachable.
- `present` has a limit because the phone can be at the desk while I am not.
- At 180 s in `away` the screen is already locked. Locking again must do no harm.
- Coming back never unlocks the screen.

After I walk off, the lock lands after roughly 90 s: 20 s of far dwell time,
a few seconds to notice the signal, and 60 s idle.

## Restarting swayidle

swayidle has no control socket, so the client talks to it through the state file
and systemd. When the state leaves `present`, the client runs
`systemctl --user --no-block --job-mode=fail try-restart swayidle.service`. That starts a new idle
countdown. Without it, walking away after 5 idle minutes at the desk would never
lock, because the 60 s and 180 s timeouts have already fired.

- Other state changes need no restart. swayidle reads the new state at its next
  timeout.
- A restart also turns the displays back on, because swayidle runs its pending
  resume commands when it exits. That is a second reason to restart only when it
  is needed.
- Use `try-restart`, not `restart`. My `idle-suspend` script stops swayidle on
  purpose, and the client must not start it again.
- `--job-mode=fail` keeps the restart from replacing a stop that is already queued,
  for example at logout.

## Client

- `--url` sets the server's base URL. It is required. `run` has no such flag.
- `--notify` is `all` or `off`, and defaults to `all`.
- Read the `/events` stream through `net/http`. Treat 45 s without any bytes as a
  dead connection, and reconnect with backoff capped around 30 s.
- On connect failure, disconnect or stream end, the state is `unknown`.
- Write the file only when the state changes. Replace it atomically, so swayidle
  never reads a partial state.

### Notifications

With `--notify all`, the client sends a desktop notification:

- on every state change, with the score, for example `away, score 45`. It says
  whether the screen now locks sooner, later or at the normal time. The exact
  times are in the swayidle configuration, which the client does not know.
- once when it loses the server, not on every retry

A notification that says `away` while I sit at the desk is a wrong reading. This
is how I find those while I tune the thresholds.

## Service

- A systemd user service tied to `graphical-session.target`, with
  `Restart=always`, on giorgio only.
- When the client stops normally, it deletes the state file, and restarts
  swayidle if the state was `present`. Otherwise a stale `present` would keep the
  screen unlocked.
- After a crash or a kill, the unit does that cleanup instead.
- During development, `go run ./cmd/francis-beacon client --url <server>` does the
  same job in a terminal.
- Home Manager installs the released binary from GitHub, pinned by version and
  hash.

## Done when

- `home-manager build` for giorgio passes.
- With the server reachable, the file follows the server state, and the lock
  times match the table.
- With the server stopped or unreachable, the file reads `unknown` within about
  45 s, and the lock happens at 180 s.
- After the client is killed while the state is `present`, the lock happens at
  180 s.
- `idle-suspend` still works: while it is active, a state change does not start
  swayidle.
