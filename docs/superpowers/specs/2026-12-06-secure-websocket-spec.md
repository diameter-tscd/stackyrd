# Secure WebSocket Server-Agent Communication Specification

**Date:** 2026-12-06
**Component:** `pkg/websocket/`
**Status:** Draft (pending user approval)

## 1. Assessment Summary

The existing WebSocket implementation (`pkg/websocket/handler.go`) is a minimal gorilla/websocket hub with:

- No authentication or authorization — any client can connect with any `client_id`
- No message integrity — messages are plain JSON, unsigned, unverified
- No replay protection — messages can be re-sent and re-executed
- No cryptographic agility — algorithms are hardcoded / implicit
- No mTLS — transport relies on the server's TLS termination (if any) with no client cert verification
- No agent identity lifecycle — no registration, activation, deactivation, or revocation

These gaps violate the requirements for secure server-agent communication: transport security, agent identity, message integrity, replay protection, and cryptographic agility are all missing.

## 2. Target Architecture

**Integration:** `pkg/websocket/` becomes an infrastructure `RouteRegistrar` component, auto-registered via `init()`, config-toggleable (`websocket.enabled`), mounted under `websocket.path` (default `/api/v1/ws`).

**Security layers (defense in depth):**

| Layer | Mechanism | Scope |
|-------|-----------|-------|
| Transport | WSS / TLS 1.3 | Encryption in transit |
| Transport auth | mTLS (app-level `crypto/tls` or proxy-forwarded `X-SSL-Client-Cert`) | Server ↔ agent mutual auth |
| Agent identity | Unique agent IDs, enrollment, activation/deactivation/revocation registry | Per-agent trust |
| Message integrity | Versioned envelope (v1 legacy / v2 secured) + Ed25519 signatures | Application-layer auth, independent of TLS |
| Replay protection | Nonce store with TTL keyed on `message.id` | Prevents command re-execution |
| Crypto agility | `CryptoProvider` interface (Sign/Verify/Encapsulate/Decapsulate); classical default (Ed25519 stdlib); optional PQC slot (feature-gated, `golang.org/x/crypto`, never hand-rolled) | Future PQC migration |

## 3. Versioned Message Envelope

The protocol preserves existing `Message{Type, Payload, Room}` structure as the inner payload. A new versioned secure envelope wraps it:

```
{
  "v": 2,                      // protocol version: 1=legacy, 2=secured
  "id": "<uuid>",              // unique message id (nonce for replay protection)
  "agent_id": "<agent-uuid>",  // authenticated agent identity
  "iat": <unix_ts>,            // issued-at timestamp
  "exp": <unix_ts>,            // expiration timestamp
  "type": "command",           // message type (maps to existing Message.Type)
  "sig": "<base64>",           // signature over canonical bytes
  "payload": {...}             // existing Message payload (Type/Payload/Room)
}
```

- `v=1` messages (no security fields) accepted only when `websocket.allow_legacy=true` (default `false` in production)
- All sensitive operations (`command`, `broadcast` to privileged rooms, etc.) require `v=2` with a valid signature
- Signature covers canonical encoding of `{v, id, agent_id, iat, exp, type, payload}` (excludes `sig` itself)

## 4. Cryptographic Abstraction

`pkg/websocket/security/crypto.go` defines:

```go
type CryptoProvider interface {
    Algorithm() string                       // e.g. "ed25519", "hybrid-ed25519-mlkem768"
    Version() uint                           // crypto suite version
    Sign(payload []byte) ([]byte, error)
    Verify(payload []byte, signature []byte) error
    Encapsulate(publicKey []byte) (ciphertext, sharedSecret []byte, err error)
    Decapsulate(privateKey []byte, ciphertext []byte) (sharedSecret []byte, err error)
}
```

- Classical provider: Ed25519 via `crypto/ed25519` (stdlib), X25519 for encapsulation
- PQC provider: feature-gated, optional; backed by `golang.org/x/crypto` (mlkem, mldsa) where available — **never hand-rolled**
- Default provider: `ed25519`; selectable via `websocket.crypto_provider` config
- Hybrid mode: signs with both classical and PQC keys; verifies require at least one valid signature
- Unsupported/downgraded algorithm selections are rejected (fail-safe)

## 5. Agent Identity & Lifecycle

`pkg/websocket/security/identity.go`:

- Each agent has a unique `agent_id` and an associated public key
- Enrollment: initial registration issues an agent identity (cert or key pinned)
- Activation/deactivation/revocation: in-memory registry (extensible to disk/db), revoked agents cannot establish trusted sessions
- Credential rotation: new key pair associated with existing `agent_id`; old keys retained briefly for verification during rotation window
- Identity is independent of transport (works with both app-level mTLS and proxy-forwarded identity)

## 6. Transport Security

`pkg/websocket/security/transport.go`:

- TLS 1.3 preferred, modern cipher suites, `GetConfigForClient` for SNI/mTLS
- App-level mTLS: `clientAuth = tls.RequireAndVerifyClientCert`, client CA pool
- Proxy mode: terminate mTLS at reverse proxy; stackyrd reads `X-SSL-Client-Cert` / `X-SSL-Client-Subject` headers (validated against trusted proxy)
- Certificate expiration validation at handshake and on reload
- No fallback to unencrypted WebSocket in production (`websocket.secure_only=true`)

## 7. Replay Protection

`pkg/websocket/security/replay.go`:

- Nonce store keyed on `message.id` with TTL (default 5 minutes)
- First-seen check: reject messages whose `id` was already processed within the TTL
- Expired nonces evicted automatically; bounded map to prevent memory exhaustion

## 8. Algorithm Negotiation & Policy

`pkg/websocket/security/policy.go`:

- Supported protocol versions: `1` (legacy), `2` (secured)
- Supported crypto algorithms: `ed25519` (default), `hybrid-ed25519-mlkem768` (feature-gated)
- Downgrade protection: server rejects `v=1` when `allow_legacy=false`; rejects unsupported providers
- Compatibility rules documented; migration path: enable `allow_legacy` temporarily, then disable once all agents upgraded to v2

## 9. Configuration (`config.yaml`)

```yaml
websocket:
  enabled: true
  path: "/api/v1/ws"
  secure_only: true
  allow_legacy: false
  require_signature: true
  read_buffer_size: 65536
  write_buffer_size: 65536
  max_message_size: 1048576
  ping_interval: "30s"
  pong_wait: "60s"
  write_wait: "10s"
  nonce_ttl: "5m"
  crypto_provider: "ed25519"     # ed25519 | hybrid-ed25519-mlkem768
  identity_registry_file: "certs/agents.json"
  enrollment_enabled: true
  mtls:
    enabled: false
    ca_file: "certs/ca.pem"
    cert_file: "certs/server.pem"
    key_file: "certs/server-key.pem"
    client_ca_file: "certs/client-ca.pem"
  proxy:
    enabled: false
    cert_header: "X-SSL-Client-Cert"
    identity_header: "X-SSL-Client-Subject"
```

## 10. Compatibility & Migration

- Existing `v=1` clients continue to work while `allow_legacy=true`
- New `v=2` clients use signed envelopes
- Migration: (1) deploy with `allow_legacy=true`, `require_signature=false`; (2) roll out agent updates; (3) flip `allow_legacy=false`, `require_signature=true`
- Breaking changes: none to the wire format for v1; v2 is additive. Security defaults change (legacy disabled by default in production) — documented as a controlled migration.

## 11. Testing

Automated security tests covering:

- TLS 1.3 configuration validation
- mTLS success/failure (valid/invalid/expired/revoked client certs)
- Proxy-forwarded identity validation
- Agent enrollment, activation, deactivation, revocation
- Invalid/expired message signatures
- Payload tampering detection
- Replay attack rejection (duplicate message ID)
- Expired command rejection
- Unauthorized command execution (unknown agent, no signature)
- Unsupported/downgraded cryptographic algorithm rejection
- Protocol version incompatibility (v1 vs v2)
- Negative tests for all failure scenarios (fail-safe behavior)

## 12. PQC Readiness

- PQC is **optional and feature-driven**, off by default
- Enabled via `crypto_provider: "hybrid-ed25519-mlkem768"`
- No claim of quantum-proof status; described as "post-quantum-ready"
- ML-KEM-768 (FIPS 203) / ML-DSA-65 (FIPS 204) via `golang.org/x/crypto` only when available
- Hybrid mode: classical + PQC, both verified
- PQC migration roadmap: once full ecosystem supports PQC, flip default provider

## 13. Deliverables Mapping

| Deliverable | Location |
|-------------|----------|
| Security assessment | This document (§1) |
| Proposed architecture | §2, package structure below |
| Updated WebSocket protocol spec | §3 |
| Crypto abstraction + provider interfaces | `pkg/websocket/security/crypto.go` |
| Server-side implementation | `pkg/websocket/` + config + server registration |
| Agent-side example | `docs/superpowers/specs/agent-example.md` (reference) |
| Security configuration examples | §9 (`config.yaml`) |
| Automated security tests | `tests/websocket_security_test.go` |
| Backward compatibility + migration docs | §10 |
| PQC migration roadmap | §12 |
