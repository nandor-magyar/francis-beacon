# Presence service on refinery

A small service on the k3s node `refinery` that reports whether my phone is near
the desk. A client on my desktop `giorgio` subscribes to it and changes the
screen lock timeout.

Everything is one binary, `cmd/francis-beacon`. refinery runs `server` in a
container on k3s, and giorgio runs `client` natively. A computer with its own
Bluetooth adapter needs neither: `run` does both jobs in one process and opens no
port. The sensor and the state rules are the same code in every mode.

The Flux manifests live in a separate GitOps repo, `rf-gitops`. This repo is
public, so Bluetooth and LAN addresses stay out of it.

## States

The question is whether the phone is here, yes or no. Here means one of the two
places where I keep it at the desk: on the desk, or in my pocket while I sit
there. Anything worse than that counts as away.

- `present`: the score stayed at or below the near threshold for the near dwell
  time.
- `away`: the phone was `present`, and then the score stayed at or above the far
  threshold for the far dwell time.
- `unknown`: the service can't tell. This covers startup, an adapter fault, a
  phone that was never reached, and a phone that stopped answering while it was
  near (Bluetooth off, airplane mode, shutdown).

Rules:

- `away` follows only from `present`.
- `away` turns into `unknown` after 10 minutes. By then the screen is locked. The
  limit keeps a wrong `away` from shortening the lock timeout for long.
- Between the two thresholds the state does not change.
- The phone closes the link every 60 s and accepts a new one, so a closed link
  changes nothing by itself.
- When a new link fails, the last smoothed score decides. If it was far, it keeps
  counting as far. Otherwise the state becomes `unknown` and the score `null`.
- In `away`, a phone that can't be reached changes nothing.

## Interface (fixed)

The client depends on this interface. The service listens on port 8787 on the
host network.

`GET /state` returns JSON:

```json
{"state": "present", "score": -6, "since": "2026-12-21T14:03:11Z"}
```

`score` is the latest smoothed score, or `null` if there is none. `since` is the
time of the last state change.

`GET /events` is a server-sent events stream:

- On connect, send the current state as one event.
- Send an event on every state change.
- Send a comment line (`: keepalive`) every 15 s, so the client can detect a dead
  connection.
- Event format: `event: state` and `data: <same JSON as /state>`.

`GET /healthz` returns 200 while the sensor loop is running.

## What was measured

A probe ran on refinery on 2026-12-25, without stored pairing keys.

- The phone accepts a link and answers echoes when refinery has no keys. So the
  service needs no bluetoothd, dbus or key storage. The phone may still have
  remembered an earlier pairing. A phone that was never paired is untested.
- `score = tx_power - rssi`. Classic Bluetooth power control keeps RSSI near 0
  while the phone is close, so RSSI alone does not separate the places.

| Place | Score |
|---|---|
| Phone on the desk | -6 to 15 |
| Phone in my pocket, seated at the desk | 16 to 30 |
| About 3 m away, in the same open space | mostly 34 to 42 |
| Next room | 41 to 53 |

- After connecting, the score takes up to 15 s to settle.
- The phone closes every link after 60 s. A new link took 1 to 4.5 s.
- In the next room the phone once did not answer for 2 min 17 s, then came back by
  itself. The cause is unknown.
- With Bluetooth off, the phone closes the link and then does not answer. Paging
  fails with "host is down" after about 5 s. That is the same as a phone out of
  range, so only the last score separates the two.
- No link ended with a connection timeout in these tests.

Other facts:

- BlueZ is not installed on the refinery host, and the host does not run
  `bluetooth.service`. The container owns the adapter, `hci0`. Keep it that way.
- Bluetooth sockets only work in the host network namespace.
- My watch does not advertise while it is connected to the phone, so it can't be
  used.
- Passive LE scanning never resolved an advertisement to the phone, even with its
  IRK stored. Passive scanning does not work for this phone.

## Sensor

- Use the kernel's Bluetooth sockets from Go through `golang.org/x/sys/unix`. An
  L2CAP echo keeps the link up. The management channel powers the adapter, reads
  connection info, and reports why a link ended. Nothing runs bluetoothd, dbus
  or an audio stack.
- Every 2 s, send one echo and read RSSI and TX power. When the link ends, wait
  0.5 s and page the phone again.
- Never touch pairing keys. A laptop shares its adapter with bluetoothd.
- Leave the adapter's power alone, and report `unknown` while Bluetooth is off.
  With `--manage-adapter`, turn it on, and off again at exit. Only refinery uses
  that, because nothing else there manages the adapter.
- Without a reading or a failed page for 30 s, the state becomes `unknown`.
- Smooth with the median of the last 3 readings.
- Put the sensor behind a small interface that yields a score or "no reading". A
  BLE beacon tag on the phone case may replace the phone link later, with a
  passive scan for a fixed address that scores RSSI.
- Phone battery matters. If one echo every 2 s costs noticeable battery, lower
  the rate.
- `server` logs every raw reading: timestamp, RSSI, TX power, score, link up or
  down, and the reason when a link ends. `run` does not, to keep the journal of a
  laptop small.

### Privileges

`run`, `server` and `measure` need `NET_ADMIN` and `NET_RAW`. Without them they
stop at startup and print a `setcap` command to copy. Files in the Nix store
can't hold capabilities, so there the command copies the binary to
`/usr/local/bin` first.

### Thresholds for other hardware

The default thresholds fit my phone and refinery's adapter. `measure` finds them
for others. It measures two usual spots, one place elsewhere in the room and one
place away, for 30 s each, and prints `NEAR_SCORE` and `FAR_SCORE`. The place in
the room counts as away if its scores differ enough from the usual spots.

## Configuration

Environment variables, with defaults from the measurements:

| Variable | Default | Meaning |
|---|---|---|
| `PHONE_ADDRESS` | none, required | Bluetooth address of the phone |
| `NEAR_SCORE` | 32 | at or below is near |
| `FAR_SCORE` | 35 | at or above is far |
| `NEAR_DWELL` | 5s | time near before `present` |
| `FAR_DWELL` | 20s | time far before `away` |
| `AWAY_EXPIRY` | 10m | time before `away` becomes `unknown` |

## Build and release

- A version tag builds the binary once per artifact in GitHub Actions: the
  container image, and a static linux/amd64 binary attached to the GitHub release.
- `ko` builds the image and pushes it to `ghcr.io/nandor-magyar/francis-beacon`.
  The package is public, so refinery needs no pull secret.

## Deployment

- Manifests go in `apps/refinery/first-party/francis-beacon` in `rf-gitops`, with
  their own namespace. Follow the conventions of that repo.
- One replica, `strategy: Recreate`, pinned to `refinery`, `hostNetwork: true`,
  with the arguments `server --manage-adapter`.
- The container runs as root, drops all capabilities and adds `NET_ADMIN` and
  `NET_RAW`. Added capabilities do not take effect for a non-root user.
- `/healthz` is the liveness probe.
- Port 8787 is open to the private network, without authentication. No cluster
  network policy or host firewall filters it. The service listens on IPv4 only,
  so the router's NAT keeps it off the internet.

## Walk test

I carry the phone and get one explicit instruction at a time. A recorder on
giorgio reads `/state` every 2 s. The steps, with the expected state:

1. Phone on the desk: `present`.
2. Phone in my pocket, seated, for 2 minutes: `present`.
3. Next room, for 2 minutes: `away`.
4. Back at the desk: `present`.
5. Bluetooth off, at the desk: `unknown`.
6. Bluetooth on again: `present`.

With the default thresholds, a replay of the probe's recordings gives these
states.

## Done when

- The pod runs on refinery, `/state` answers from giorgio, and `/events` streams
  changes.
- The walk test gives the expected state at every step.
