# WebSockets

Hub-based real-time communication with an optional secure server-agent mode (signed envelopes, mTLS, replay protection).

## Hub Basics

```go
hub := websocket.NewHub()
go hub.Run()

e.GET("/ws", func(c echo.Context) error {
    websocket.HandleWebSocket(hub)(c.Response().Writer, c.Request())
    return nil
})
```

## Broadcast

```go
websocket.BroadcastMessage(hub, "event", map[string]any{"msg": "hi"})
```

## Direct

```go
hub.SendToClient(clientID, data)
hub.ConnectedClients()  // count
```

Clients auto-register on connect and unregister on close.

## Secure Mode

Enable with `websocket.enabled: true`. The `websocket` infrastructure component mounts the route at `websocket.path` (default `/api/v1/ws`) and wraps the hub with layered security:

| Layer | Mechanism | Config |
|-------|-----------|--------|
| Transport | WSS / TLS 1.3 (minimum) | server TLS termination |
| Transport auth | App-level mTLS or proxy-forwarded identity | `websocket.mtls.*`, `websocket.proxy.*` |
| Agent identity | Enrollment + activation/deactivation/revocation registry | `websocket.enrollment_enabled` |
| Message integrity | Versioned envelopes, Ed25519 signatures | `websocket.require_signature` |
| Replay protection | Nonce store keyed on message id with TTL | `websocket.nonce_ttl` |
| Crypto agility | Provider negotiation, downgrade rejection | `websocket.crypto_provider` |

### Message Envelope

The original `Message{Type, Payload, Room}` stays as the inner payload. Secure messages (protocol version 2) wrap it:

```json
{
  "v": 2,
  "id": "<uuid>",
  "agent_id": "<agent-uuid>",
  "iat": 1765500000,
  "exp": 1765500300,
  "type": "command",
  "sig": "<base64>",
  "payload": { "type": "command", "payload": {...}, "room": "" }
}
```

- The signature covers the canonical encoding of `{v, id, agent_id, iat, exp, type, payload}` (excluding `sig`).
- Version 1 (unsigned) envelopes are accepted only when `websocket.allow_legacy: true`.
- Messages outside their `iat`/`exp` window are rejected.
- A message id already seen within `nonce_ttl` is rejected as a replay.

### Crypto Providers

`websocket.crypto_provider` selects the suite:

| Value | Behavior |
|-------|----------|
| `ed25519` | Classical Ed25519 signing (default, stdlib) |
| `hybrid-ed25519-mlkem768` | Post-quantum-ready hybrid suite; currently falls back to classical Ed25519 until the feature-gated PQC implementation is available |

Unsupported or downgraded selections fail at boot — the component refuses to start rather than silently weakening security.

### Agent Identity

Agents are identified by `agent_id` plus a pinned public key. Identity resolution order at connect time:

1. Proxy-forwarded subject header (`websocket.proxy.identity_header`) when `websocket.proxy.enabled: true`
2. Client certificate CN from the mTLS handshake when `websocket.mtls.enabled: true`
3. `?agent_id=` query parameter, only when `websocket.enrollment_enabled: true`

The in-memory identity registry supports enrollment, activation, deactivation, and revocation (`pkg/websocket/security/identity.go`); revoked agents cannot establish trusted sessions.

### mTLS and Reverse Proxies

- App-level mTLS: provide `cert_file`, `key_file`, and `client_ca_file`; the server requires and verifies client certificates.
- Proxy mode: terminate TLS/mTLS at a reverse proxy and forward the client identity; the server reads `cert_header`/`identity_header` instead of doing the handshake itself. Do not enable proxy mode unless the headers can only be set by a trusted proxy.

### Example Configuration

```yaml
websocket:
  enabled: true
  path: "/api/v1/ws"
  allow_legacy: false
  require_signature: true
  nonce_ttl: "5m"
  crypto_provider: "ed25519"
  enrollment_enabled: true
  mtls:
    enabled: false
    cert_file: "certs/server.pem"
    key_file: "certs/server-key.pem"
    client_ca_file: "certs/client-ca.pem"
  proxy:
    enabled: false
    cert_header: "X-SSL-Client-Cert"
    identity_header: "X-SSL-Client-Subject"
```

### Migration from Unsigned Clients

1. Deploy with `allow_legacy: true` and `require_signature: false` so existing v1 clients keep working.
2. Upgrade agents to send signed v2 envelopes.
3. Flip `allow_legacy: false` and `require_signature: true` to enforce security.
