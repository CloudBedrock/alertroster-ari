# alertroster-ari

A voice **escalation** engine for [Asterisk](https://www.asterisk.org/), built on
the Asterisk REST Interface (ARI). POST an alert and it phones a roster of people
in turn, plays a message, and keeps escalating until **someone presses a digit to
acknowledge** — optionally blasting the same alert out a paging/PA endpoint at the
same time.

Think self-hosted, telephony-native "who's on call" paging: no cloud, no per-seat
SaaS — just your Asterisk box and the phones you already have.

It is the open-source telephony connector behind
[AlertRoster](https://github.com/CloudBedrock), but it depends on nothing
AlertRoster-specific. Any system that can `POST` JSON can drive it: a monitoring
alert, a cron job, a webhook, a shell script.

## How it works

```
POST /alert ──► call roster[0] ──answered?──► play alert, wait for ack digit
                    │                              │
                 no answer / no ack            pressed "1" ──► acknowledged, stop
                    ▼                              
                call roster[1] ──► … ──► roster[n] ──► exhausted
     (in parallel, optional: blast the alert out a paging/PA endpoint)
```

Each leg is a live ARI-controlled call: dynamic origination, answer detection,
prompt playback with replays, and single-digit DTMF acknowledgment — with
per-call ring and ack timeouts driving the escalation.

## Requirements

- Asterisk 16+ with ARI enabled (tested on Asterisk 22).
- Endpoints to call (SIP phones, ATAs, a paging server) reachable from Asterisk.
- Go 1.24+ to build (or use the Docker image).

## Enable ARI in Asterisk

`http.conf`:

```ini
[general]
enabled = yes
bindaddr = 127.0.0.1
bindport = 8088
```

`ari.conf`:

```ini
[general]
enabled = yes

[alertroster]
type = user
password = <a-strong-secret>
```

Reload: `asterisk -rx 'module reload res_ari.so'` and confirm with
`asterisk -rx 'ari show status'`.

## Configure and run

```bash
cp config.example.yaml config.yaml
# edit ari.password (or export ALERTROSTER_ARI_PASSWORD), set your roster
go build ./cmd/alertroster-ari
./alertroster-ari -config config.yaml
```

Or with Docker:

```bash
docker build -t alertroster-ari .
docker run --network host \
  -e ALERTROSTER_ARI_PASSWORD=... \
  -v "$PWD/config.yaml:/etc/alertroster-ari/config.yaml:ro" \
  alertroster-ari
```

`--network host` is the simplest way for the container to reach ARI on
`127.0.0.1:8088`.

## Trigger an alert

```bash
# Use the configured default roster and sound:
curl -XPOST http://127.0.0.1:8440/alert

# Or override per-call:
curl -XPOST http://127.0.0.1:8440/alert -H 'content-type: application/json' -d '{
  "sound": "custom/outage",
  "roster": [
    {"name": "Alice", "endpoint": "PJSIP/alice"},
    {"name": "Bob",   "endpoint": "PJSIP/bob"}
  ]
}'
```

The call returns immediately (`202 Accepted`); the escalation proceeds in the
background and its outcome is logged (JSON) — who was called, who acknowledged,
and how long it took.

`GET /healthz` returns `ok`.

## Configuration reference

See [`config.example.yaml`](config.example.yaml). Key fields:

| Field | Meaning |
|---|---|
| `ari.*` | ARI connection (URL, websocket, app name, credentials) |
| `http.listen` | address for the trigger API |
| `alert.sound` | Asterisk sound name played to each member |
| `alert.ack_digit` | DTMF digit that acknowledges and stops escalation |
| `alert.repeats` | times to replay the prompt while awaiting the ack |
| `alert.ring_timeout` | how long to wait for a member to answer |
| `alert.ack_timeout` | how long to wait for the ack after answer |
| `alert.broadcast` | optional paging/PA endpoint blasted in parallel |
| `roster` | default escalation order |

Secrets may be supplied via `ALERTROSTER_ARI_USERNAME` / `ALERTROSTER_ARI_PASSWORD`
instead of the file.

## Status

Early but functional: sequential escalation, DTMF acknowledgment, parallel
broadcast. Roadmap ideas: text-to-speech messages, acknowledgment webhooks,
per-member repeat/backoff, scheduled on-call rotations. Issues and PRs welcome.

## License

[MIT](LICENSE) © CloudBedrock
