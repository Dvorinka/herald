# Self-hosted voice bridge (reference)

This directory is a minimal reference HTTP voice gateway for herald's
generic `http` voice sender. It translates herald's dial request
(`POST /calls`) into an Asterisk ARI channel origination and posts signed
call-status callbacks (`X-Herald-Signature`, HMAC-SHA256) back to herald's
`/feedback/voice/http/{sender_id}` endpoint.

Herald's built-in `twilio`, `telnyx` and `plivo` providers need no bridge.
Use this pattern when you want calls carried by your own Asterisk or
FreeSWITCH/SIP infrastructure on the LAN.

## Compose overlay

`docker-compose.voice.yml` at the repository root adds a `voice-bridge`
service under the `voice` profile and allowlists its hostname for herald:

```sh
HERALD_WEBHOOK_PRIVATE_ALLOWLIST=voice-bridge \
  docker compose -f docker-compose.yml -f docker-compose.voice.yml \
  --profile voice up --build
```

Create an `http` voice sender with:

- `from_number`: an E.164 caller id your SIP trunk accepts
- `config.endpoint`: `http://voice-bridge:8090/calls`
- `config.auth_style`: `bearer` with `credentials.api_key` equal to
  `BRIDGE_AUTH_TOKEN`
- `credentials.callback_secret`: the same value as
  `BRIDGE_CALLBACK_SECRET` (herald verifies callbacks fail-closed)

Herald validates the endpoint through `netguard`; a private hostname or IP
must be listed in `HERALD_WEBHOOK_PRIVATE_ALLOWLIST` (comma-separated
hostnames/IPs/CIDRs, for example `voice-bridge,10.0.0.0/8`). The bundled
overlay sets `voice-bridge` by default. The same allowlist applies to
worker dials and recording fetches.

## Environment

| Variable | Default | Purpose |
|---|---|---|
| `BRIDGE_LISTEN` | `:8090` | HTTP listen address |
| `ARI_URL` | (required) | Asterisk ARI base, e.g. `http://asterisk:8088` |
| `ARI_USERNAME` / `ARI_PASSWORD` | empty | ARI credentials |
| `ARI_ENDPOINT_PREFIX` | `PJSIP` | Channel technology prefix (`PJSIP`, `SIP`) |
| `BRIDGE_APP` | `herald-voice` | Stasis application that runs the call |
| `BRIDGE_AUTH_TOKEN` | empty | Optional Bearer token required on `/calls` |
| `BRIDGE_CALLBACK_SECRET` | empty | HMAC secret for callback signatures |

## Asterisk example (`/etc/asterisk`)

`http.conf`:

```ini
[general]
enabled = yes
bindaddr = 0.0.0.0
bindport = 8088
```

`ari.conf`:

```ini
[general]
enabled = yes
pretty = yes
allowed_origins = *

[herald]
type = user
read_only = no
password = change-me
```

`extensions.conf` (Stasis handler for the `herald-voice` app):

```ini
[default]
exten => _+X.,1,NoOp(Herald voice to ${EXTEN})
 same => n,Answer()
 same => n,Stasis(herald-voice)
 same => n,Hangup()
```

Run the Stasis application (or AGI/ARI handler) that reads the channel
variables `HERALD_TTS`, `HERALD_VOICE`, `HERALD_LANG`, `HERALD_AUDIO` and
`HERALD_RECORD` to play TTS (`Say`/`Playback` or `externalMedia`) and
record when requested.

## FreeSWITCH equivalent

FreeSWITCH deployments can keep the same HTTP contract on `/calls` and
originate through `mod_commands` (`bgapi originate`) or ESL instead of ARI;
the dial request and callback payload shapes are the contract with herald.
Set `status_callback_url` handling to post the same JSON fields with the
same `X-Herald-Signature` header.

## Notes

- The bridge holds no herald credentials beyond the optional bearer token
  and callback secret.
- It records no call content itself; recording bytes stay in your SIP
  platform. To proxy recordings through herald, have the platform expose an
  authenticated audio URL and send it as `recording_url` in the callback.
- This is a reference integration, not a hardened SIP B2BUA. Terminate TLS
  and restrict network access at your edge.
