# Secure WebSocket Client Guide

**Component:** `pkg/websocket/` + `pkg/websocket/security/`
**Audience:** Agent/client developers connecting to stackyrd's secure WebSocket endpoint
**Status:** Implemented

---

## 1. Overview

stackyrd exposes a secure WebSocket endpoint for server-agent communication. The protocol layers:

| Layer | Mechanism | Purpose |
|-------|-----------|---------|
| Transport | WSS / TLS 1.3 (+ optional mTLS) | Encryption in transit, mutual auth |
| Message | Versioned signed envelope (v1 legacy / v2 secured) | Application-layer integrity & authenticity |
| Identity | Per-agent ID + public key + lifecycle | Agent trust, activation/deactivation/revocation |
| Replay | Nonce store with TTL | Reject replayed commands |
| Crypto | `CryptoProvider` interface (Ed25519 default; optional PQC slot) | Modular, algorithm-agile cryptography |

**No fallback to unencrypted WebSocket** in production (`secure_only: true`).

---

## 2. Wire Protocol

### 2.1 Message envelope (v2 secured)

Every security-sensitive message is framed as a versioned JSON envelope:

```json
{
  "v": 2,
  "id": "msg-<uuid>",
  "agent_id": "agent-<uuid>",
  "iat": 1733500000,
  "exp": 1733500300,
  "type": "command",
  "sig": "BASE64_SIGNATURE",
  "payload": { ... existing Message payload ... }
}
```

| Field | Type | Description |
|-------|------|-------------|
| `v` | int | Protocol version: `1` legacy, `2` secured |
| `id` | string | Unique message ID (nonce, replay-protected) |
| `agent_id` | string | Authenticated agent identity |
| `iat` | int64 | Issued-at (unix seconds) |
| `exp` | int64 | Expiration (unix seconds); `0` = no expiry |
| `type` | string | Logical message type (`ping`, `command`, `broadcast`, ...) |
| `sig` | string | Base64 signature over canonical bytes (excludes `sig`) |
| `payload` | any | The inner message (`{type, payload, room}`) |

### 2.2 Signature coverage

The signature covers the canonical encoding of `{v, id, agent_id, iat, exp, type, payload}` — **excluding `sig` itself**. Canonical encoding uses Go's `json.Marshal` on a fixed-field-order struct, so field order is deterministic across sign/verify round-trips.

Clients **must** produce byte-identical canonical JSON on both sides, or verification will fail.

### 2.3 v1 legacy (backward compatible)

```json
{
  "v": 1,
  "id": "msg-<uuid>",
  "type": "ping",
  "payload": { ... }
}
```

v1 messages have no security fields. Accepted **only** when `websocket.allow_legacy: true` (default `false` in production).

---

## 3. Connecting to the Server

### 3.1 Endpoint

Route: `GET {websocket.path}` → default `/api/v1/ws`  
Scheme: `wss://` (TLS 1.3)

Query parameters:

| Param | Description |
|-------|-------------|
| `client_id` | Optional client-assigned ID. Omit to get a server-generated one (`ws-<nano>-<seq>`) |
| `agent_id` | Agent identity (used when no transport-level identity is present and enrollment is enabled) |

### 3.2 Authentication

The server authenticates the client **before** the WebSocket upgrade completes, using one of:

1. **App-level mTLS** — TLS client certificate verified by the server; identity = cert Subject.
2. **Proxy-forwarded identity** — mTLS terminated by a trusted reverse proxy; server reads `X-SSL-Client-Cert` / `X-SSL-Client-Subject` headers.
3. **Query-param agent ID** — `?agent_id=<id>` when `enrollment_enabled: true` and no transport identity exists (enrollment path).

On failure the server returns `HTTP 403` and does **not** upgrade.

### 3.3 Go client example

```go
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log"
	"time"

	"stackyrd/pkg/websocket"
	"stackyrd/pkg/websocket/security"
)

func main() {
	// 1. Generate / load agent identity (Ed25519)
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		log.Fatal(err)
	}

	// 2. Build crypto provider
	crypto, err := security.NewClassicalProvider()
	if err != nil {
		log.Fatal(err)
	}

	// 3. Build policy (must match server policy)
	policy := security.DefaultPolicy()
	policy.RequireSignature = true
	policy.AllowLegacy = false

	// 4. Build replay store (client-side dedupe optional)
	replay := security.NewMemoryReplayStore(5*time.Minute, 100000)

	// 5. Identity registry (client-side record of trusted agents)
	identity := security.NewMemoryIdentityProvider()
	agentID := "agent-client-1"
	pubKey := priv.Public().(ed25519.PublicKey)
	if _, err := identity.Register(agentID, pubKey); err != nil {
		log.Fatal(err)
	}
	if err := identity.Activate(agentID); err != nil {
		log.Fatal(err)
	}

	// 6. Create secure hub (client-side representation)
	hub := websocket.NewSecureHub(
		websocket.WebsocketConfig{
			Path:              "/api/v1/ws",
			AllowLegacy:       false,
			RequireSignature:  true,
			CryptoProvider:    security.AlgorithmEd25519,
			EnrollmentEnabled: true,
		},
		identity,
		replay,
		crypto,
		policy,
		logger,
	)

	// 7. Connect (Dialer handles WSS; mTLS configured in tls.Config)
	dialer := websocket.DefaultDialer
	conn, _, err := dialer.Dial("wss://localhost:8080/api/v1/ws?agent_id="+agentID, nil)
	if err != nil {
		log.Fatal("dial:", err)
	}
	defer conn.Close()

	// 8. Send a signed v2 command
	sendSignedCommand(conn, crypto, agentID, "command", map[string]any{"op": "start"})
}

// sendSignedCommand builds, signs, and transmits a v2 envelope.
func sendSignedCommand(conn *websocket.Conn, crypto security.CryptoProvider, agentID, msgType string, payload any) {
	now := time.Now().Unix()
	env := security.NewEnvelope(nonceID(), agentID, msgType, now, now+300, payload)
	if err := env.Sign(crypto); err != nil {
		log.Fatal("sign:", err)
	}
	data, err := json.Marshal(env)
	if err != nil {
		log.Fatal("marshal:", err)
	}
	if err := conn.WriteMessage(websocket.TextMessage, data); err != nil {
		log.Fatal("write:", err)
	}
}

func nonceID() string {
	// Use a cryptographically random nonce in production.
	return fmt.Sprintf("nonce-%d", time.Now().UnixNano())
}
```

> **Note:** `NewSecureHub` is the server-side hub constructor; clients use it to model the same security context (crypto provider, policy, replay store, identity registry) so outbound messages are signed and inbound messages verified identically.

---

## 4. Receiving & Verifying Messages

Inbound frames are parsed as envelopes:

```go
raw := <-conn.ReadMessage() // []byte

env, err := security.ParseEnvelope(raw)
if err != nil {
    // malformed → reject
}

// Reject legacy if server policy disallows
if env.IsLegacy() && !allowLegacy {
    reject("legacy disabled")
}

// Replay check (optional client-side)
if dup, _ := replay.Record(env.ID); dup {
    reject("replay")
}

// Verify signature
if env.Sig != "" {
    if err := env.Verify(crypto); err != nil {
        reject("bad signature")
    }
}

// Validity window
if err := env.validateWindow(); err != nil {
    reject("expired / not yet valid")
}

// Agent active check
if !identity.IsActive(env.AgentID) {
    reject("agent inactive / revoked")
}

// Deliver inner message
msg := websocket.Message{Type: env.Type, Payload: env.Payload}
```

---

## 5. Crypto Provider (Client-Side)

### 5.1 Interface

```go
type CryptoProvider interface {
	Algorithm() string            // "ed25519" | "hybrid-ed25519-mlkem768"
	Version() uint
	Sign(payload []byte) ([]byte, error)
	Verify(payload []byte, signature []byte) error
	Encapsulate(publicKey []byte) (ciphertext, sharedSecret []byte, err error)
	Decapsulate(privateKey []byte, ciphertext []byte) (sharedSecret []byte, err error)
	PublicKey() []byte
}
```

### 5.2 Classical (default, stdlib-only)

```go
provider, err := security.NewClassicalProvider()   // Ed25519 + X25519
// or from an existing 32-byte seed:
provider, err := security.NewClassicalProviderFromSeed(seed32)
```

- Sign/Verify: Ed25519
- Encapsulate/Decapsulate: X25519 key agreement

### 5.3 PQC (optional, feature-gated, off by default)

```go
// Requested via config: crypto_provider: "hybrid-ed25519-mlkem768"
provider, err := policy.NegotiateProvider("hybrid-ed25519-mlkem768")
```

The current implementation falls back to classical Ed25519 when the PQC slot is not populated — PQC is **optional**, never hand-rolled, and the system is **not** claimed quantum-proof. Use `security.IsProviderSupported(algo)` to check availability before negotiating.

### 5.4 Algorithm negotiation & downgrade protection

```go
policy := security.DefaultPolicy()   // ed25519 only, legacy disabled, signature required

provider, err := policy.NegotiateProvider(clientRequested)
// ErrProviderNotAllowed if clientRequested not in AllowedProviders

if err := policy.RequireSecureVersion(env.V); err != nil {
    // ErrDowngradeNotAllowed: v1 rejected when legacy disabled
}
```

Never accept a provider or version the server's policy does not explicitly allow.

---

## 6. Agent Identity & Lifecycle

### 6.1 Interface

```go
type IdentityProvider interface {
	Register(id string, publicKey []byte) (*AgentIdentity, error)
	Activate(id string) error
	Deactivate(id string) error
	Revoke(id string) error
	IsActive(id string) bool
	IsRevoked(id string) bool
	GetPublicKey(id string) ([]byte, bool)
	RotateKey(id string, newPublicKey []byte) error
	List() []*AgentIdentity
}
```

### 6.2 Lifecycle states

```
registered → active ──┬─→ deactivated ──→ active (reactivate)
                       │
                       └─→ revoked (terminal; cannot reactivate)
```

- **Revoked** agents cannot establish trusted sessions; `IsActive` returns `false`.
- `RotateKey` replaces an active agent's public key (credential rotation without reinstall). Old keys are retained by callers during the rotation window for in-flight verification.
- `ErrIdentityRevoked` is returned for any mutation on a revoked agent.

### 6.3 Enrollment

Initial agent registration issues an identity (cert or key pinned). When `enrollment_enabled: true` and no transport identity (mTLS/proxy) is present, the client presents `?agent_id=` on connect; the server checks the registry.

---

## 7. Replay Protection

Nonces are tracked with a TTL (default 5 minutes) and a bounded store (default 100,000).

```go
replay := security.NewMemoryReplayStore(5*time.Minute, 100000)

// Before processing a message:
dup, err := replay.Record(env.ID)
if err != nil || dup {
    reject("replay or store error")
}
```

- First sighting → recorded, `dup=false`.
- Duplicate within TTL → `dup=true` (reject).
- Expired nonces evicted automatically; oldest evicted when `maxSize` reached.

Clients **should** dedupe inbound message IDs to defend against replay even if TLS already provides transport integrity.

---

## 8. Configuration (`config.yaml`)

```yaml
websocket:
  enabled: false                  # master toggle (enable on client-facing servers)
  path: "/api/v1/ws"
  secure_only: true               # never fall back to unencrypted ws
  allow_legacy: false             # accept unsigned v1 (backward compat)
  require_signature: true         # require v2 signed envelopes
  read_buffer_size: 65536
  write_buffer_size: 65536
  max_message_size: 1048576
  ping_interval: "30s"
  pong_wait: "60s"
  write_wait: "10s"
  nonce_ttl: "5m"                 # replay-protection nonce TTL
  crypto_provider: "ed25519"      # ed25519 (default) | hybrid-ed25519-mlkem768 (feature-gated PQC)
  identity_registry_file: "certs/agents.json"
  enrollment_enabled: true        # allow ?agent_id= enrollment
  mtls:
    enabled: false                # app-level mTLS
    ca_file: "certs/ca.pem"
    cert_file: "certs/server.pem"
    key_file: "certs/server-key.pem"
    client_ca_file: "certs/client-ca.pem"
  proxy:
    enabled: false                # mTLS terminated by reverse proxy
    cert_header: "X-SSL-Client-Cert"
    identity_header: "X-SSL-Client-Subject"
```

Client-relevant keys: `path`, `allow_legacy`, `require_signature`, `crypto_provider`, `enrollment_enabled`.

---

## 9. Error Reference

| Error | Meaning | Client action |
|-------|---------|---------------|
| `ErrInvalidEnvelope` | Malformed JSON / missing fields | Reject frame |
| `ErrEnvelopeExpired` | `now > exp` | Reject, do not execute |
| `ErrEnvelopeNotYetValid` | `iat > now` | Reject (clock skew?) |
| `ErrLegacyDisabled` | v1 received, `allow_legacy=false` | Reject / ask client to upgrade |
| `ErrSignatureRequired` | v2 without `sig` | Reject |
| `ErrInvalidSignature` | Signature verification failed | Reject (tampering) |
| `ErrDowngradeNotAllowed` | v1 or disallowed provider/version | Reject, require upgrade |
| `ErrProviderNotAllowed` | Requested crypto provider not in policy | Negotiate another provider |
| `ErrIdentityAlreadyExists` | Duplicate agent registration | Use existing agent_id |
| `ErrIdentityRevoked` | Agent revoked | Re-establish trust / re-enroll |
| `ErrIdentityNotFound` | Unknown agent_id | Register / enroll first |

---

## 10. Compatibility & Migration

- **v1 clients** continue to work while `allow_legacy: true` (default `false` in production).
- **v2 clients** use signed envelopes; required when `require_signature: true`.
- **Migration path:**
  1. Deploy server with `allow_legacy: true`, `require_signature: false`.
  2. Roll out agent updates that sign v2 envelopes.
  3. Flip `allow_legacy: false`, `require_signature: true`.
- No breaking change to the v1 wire format; v2 is additive. Security defaults tighten by default — treat as a controlled migration.

---

## 11. Security Checklist for Clients

- [ ] Connect over `wss://` only (no `ws://` fallback).
- [ ] Present a valid client certificate when app-level mTLS is enabled.
- [ ] Use a unique `agent_id` per agent; never share credentials across agents.
- [ ] Sign every v2 message; reject unsigned v2 when `require_signature`.
- [ ] Track message IDs (replay protection) with a TTL store.
- [ ] Validate `exp`/`iat` before acting on a command.
- [ ] Reject v1 unless legacy is explicitly required and enabled on both sides.
- [ ] Negotiate only providers/versions the server policy allows; reject downgrades.
- [ ] Rotate agent keys via `RotateKey` rather than reinstalling.
- [ ] Revoke compromised agents immediately; revoked agents cannot authenticate.

---

## 12. Files Reference

| File | Responsibility |
|------|----------------|
| `pkg/websocket/handler.go` | Hub, Client, Message, HandleWebSocket, secure wrap/unwrap |
| `pkg/websocket/component.go` | RouteRegistrar infrastructure component + `init()` registration |
| `pkg/websocket/security/crypto.go` | `CryptoProvider`, classical Ed25519/X25519 provider |
| `pkg/websocket/security/message.go` | `Envelope`, sign/verify, canonical bytes, parse |
| `pkg/websocket/security/identity.go` | `IdentityProvider`, `MemoryIdentityProvider`, agent lifecycle |
| `pkg/websocket/security/transport.go` | TLS 1.3 config, mTLS, proxy-forwarded identity, cert expiry |
| `pkg/websocket/security/replay.go` | `ReplayStore`, `MemoryReplayStore`, nonce TTL |
| `pkg/websocket/security/policy.go` | `Policy`, algorithm/version negotiation, downgrade rejection |
| `config/config.go` | `WebsocketConfig` + Viper defaults |
| `config.yaml` | Example `websocket:` config block |

---

*Post-quantum readiness: PQC support is optional and feature-driven (off by default). The system is described as post-quantum-ready, not quantum-proof. ML-KEM-768 (FIPS 203) / ML-DSA-65 (FIPS 204) via `golang.org/x/crypto` only when available; no hand-rolled primitives.*
