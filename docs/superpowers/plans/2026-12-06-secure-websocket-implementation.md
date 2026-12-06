# Secure WebSocket Server-Agent Communication Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Upgrade `pkg/websocket/` into a secure, modular, PQC-ready server-agent communication standard: WSS/TLS 1.3 + optional mTLS, agent identity lifecycle, versioned signed message envelopes, replay protection, and a `CryptoProvider` abstraction (classical Ed25519 default, optional feature-gated PQC slot).

**Architecture:** `pkg/websocket/` becomes an infrastructure `RouteRegistrar` component (auto-registered via `init()`), config-toggleable (`websocket.enabled`), mounted under `websocket.path`. Security split into focused modules under `pkg/websocket/security/`: crypto, identity, transport, message, replay, policy. Existing `Hub`/`Client`/`Message` preserved; `Message` becomes the inner payload of a versioned envelope.

**Tech Stack:** Go 1.25 stdlib (`crypto/ed25519`, `crypto/tls`, `crypto/x509`, `crypto/rand`, `crypto/subtle`), `github.com/gorilla/websocket`, `github.com/labstack/echo/v4`, existing stackyrd `config`, `logger`, `infrastructure`, `response`, `request` packages. PQC via `golang.org/x/crypto` only when available (feature-gated, never hand-rolled).

## Global Constraints

- Preserve existing `Message{Type, Payload, Room}` wire format as inner payload (backward compatible)
- Existing `Hub`/`Client`/`NewHub`/`Run`/`Broadcast`/`SendToClient`/`Stats`/`HandleWebSocket` APIs preserved where possible
- One file per component/module (ponytail rule)
- No custom cryptographic primitives; use stdlib / audited libraries only
- PQC optional and feature-driven (off by default); never claim quantum-proof
- No fallback to unencrypted WebSocket in production (`secure_only`)
- Configuration explicit and environment-driven via Viper `websocket.*`
- Security config: `allow_legacy` default `false`, `require_signature` default `true`
- Follow existing stackyrd conventions (init() auto-registration, `json:"-"` on secrets, typed config structs)

---
### Task 1: Add WebsocketConfig to config/config.go + defaults

**Files:**
- Modify: `config/config.go` — add `WebsocketConfig` struct, `Websocket` field in `Config`, `setupViperDefaults` entries
- Test: `config/config_test.go` — extend secrets test to include websocket if it has secret fields

**Interfaces:**
- Consumes: `Config` struct, `setupViperDefaults()`
- Produces: `WebsocketConfig` type, `cfg.Websocket` field, defaults `websocket.enabled=false`, `websocket.path="/api/v1/ws"`, `websocket.secure_only=true`, `websocket.allow_legacy=false`, `websocket.require_signature=true`, `websocket.crypto_provider="ed25519"`, mTLS + proxy sub-configs

- [ ] **Step 1: Add WebsocketConfig struct + Config field**

```go
type WebsocketConfig struct {
    Enabled           bool              `mapstructure:"enabled"`
    Path              string            `mapstructure:"path"`
    SecureOnly        bool              `mapstructure:"secure_only"`
    AllowLegacy       bool              `mapstructure:"allow_legacy"`
    RequireSignature  bool              `mapstructure:"require_signature"`
    ReadBufferSize    int               `mapstructure:"read_buffer_size"`
    WriteBufferSize   int               `mapstructure:"write_buffer_size"`
    MaxMessageSize    int64             `mapstructure:"max_message_size"`
    PingInterval      string            `mapstructure:"ping_interval"`
    PongWait          string            `mapstructure:"pong_wait"`
    WriteWait         string            `mapstructure:"write_wait"`
    NonceTTL          string            `mapstructure:"nonce_ttl"`
    CryptoProvider    string            `mapstructure:"crypto_provider"`
    IdentityRegistry  string            `mapstructure:"identity_registry_file"`
    EnrollmentEnabled bool              `mapstructure:"enrollment_enabled"`
    MTLS              WebsocketMTLS     `mapstructure:"mtls"`
    Proxy             WebsocketProxy    `mapstructure:"proxy"`
}

type WebsocketMTLS struct {
    Enabled     bool   `mapstructure:"enabled" json:"-"`
    CAFile      string `mapstructure:"ca_file" json:"-"`
    CertFile    string `mapstructure:"cert_file" json:"-"`
    KeyFile     string `mapstructure:"key_file" json:"-"`
    ClientCAFile string `mapstructure:"client_ca_file" json:"-"`
}

type WebsocketProxy struct {
    Enabled       bool   `mapstructure:"enabled"`
    CertHeader    string `mapstructure:"cert_header"`
    IdentityHeader string `mapstructure:"identity_header"`
}
```

Add `Websocket WebsocketConfig \`mapstructure:"websocket"\`` to `Config`.

- [ ] **Step 2: Add viper defaults in setupViperDefaults**

```go
viper.SetDefault("websocket.enabled", false)
viper.SetDefault("websocket.path", "/api/v1/ws")
viper.SetDefault("websocket.secure_only", true)
viper.SetDefault("websocket.allow_legacy", false)
viper.SetDefault("websocket.require_signature", true)
viper.SetDefault("websocket.read_buffer_size", 65536)
viper.SetDefault("websocket.write_buffer_size", 65536)
viper.SetDefault("websocket.max_message_size", 1048576)
viper.SetDefault("websocket.ping_interval", "30s")
viper.SetDefault("websocket.pong_wait", "60s")
viper.SetDefault("websocket.write_wait", "10s")
viper.SetDefault("websocket.nonce_ttl", "5m")
viper.SetDefault("websocket.crypto_provider", "ed25519")
viper.SetDefault("websocket.identity_registry_file", "certs/agents.json")
viper.SetDefault("websocket.enrollment_enabled", true)
viper.SetDefault("websocket.mtls.enabled", false)
viper.SetDefault("websocket.proxy.enabled", false)
viper.SetDefault("websocket.proxy.cert_header", "X-SSL-Client-Cert")
viper.SetDefault("websocket.proxy.identity_header", "X-SSL-Client-Subject")
```

- [ ] **Step 3: Run go build ./... to verify config compiles**

### Task 2: Create pkg/websocket/security/crypto.go (CryptoProvider + classical)

**Files:**
- Create: `pkg/websocket/security/crypto.go`

**Interfaces:**
- Consumes: none
- Produces: `CryptoProvider` interface, `ClassicalProvider` (Ed25519 sign/verify + X25519 encapsulate/decapsulate), `NewClassicalProvider()`, `HybridProvider` (optional feature-gated slot)

- [ ] **Step 1: Define CryptoProvider interface**

```go
type CryptoProvider interface {
    Algorithm() string
    Version() uint
    Sign(payload []byte) ([]byte, error)
    Verify(payload []byte, signature []byte) error
    Encapsulate(publicKey []byte) (ciphertext, sharedSecret []byte, err error)
    Decapsulate(privateKey []byte, ciphertext []byte) (sharedSecret []byte, err error)
    PublicKey() []byte
}
```

- [ ] **Step 2: Implement ClassicalProvider (Ed25519 / X25519, stdlib only)**

- [ ] **Step 3: HybridProvider skeleton (feature-gated, delegates to classical + optional PQC slot)**

- [ ] **Step 4: go build ./pkg/websocket/security/...**

### Task 3: Create pkg/websocket/security/identity.go (agent lifecycle)

**Files:**
- Create: `pkg/websocket/security/identity.go`

**Interfaces:**
- Consumes: none
- Produces: `AgentIdentity` struct, `IdentityProvider` interface (`Register`, `Activate`, `Deactivate`, `Revoke`, `IsActive`, `IsRevoked`, `GetPublicKey`, `RotateKey`), `MemoryIdentityProvider`, `NewMemoryIdentityProvider()`

- [ ] **Step 1: Define AgentIdentity + IdentityProvider interface**

- [ ] **Step 2: Implement MemoryIdentityProvider with registration, activation, deactivation, revocation, key rotation**

- [ ] **Step 3: go build ./pkg/websocket/security/...**

### Task 4: Create pkg/websocket/security/transport.go (TLS/mTLS)

**Files:**
- Create: `pkg/websocket/security/transport.go`

**Interfaces:**
- Consumes: `config.WebsocketConfig`
- Produces: `TLSConfigBuilder`, `BuildTLSConfig(cfg) (*tls.Config, error)`, `ClientCertFromRequest(r) (identity string, ok bool)`, proxy header extraction

- [ ] **Step 1: TLS 1.3 config builder with modern cipher suites, GetConfigForClient, min version TLS 1.3**

- [ ] **Step 2: mTLS client cert verification (RequireAndVerifyClientCert + client CA pool)**

- [ ] **Step 3: Proxy-forwarded identity extraction (X-SSL-Client-Cert / X-SSL-Client-Subject)**

- [ ] **Step 4: go build ./pkg/websocket/security/...**

### Task 5: Create pkg/websocket/security/message.go (versioned envelope)

**Files:**
- Create: `pkg/websocket/security/message.go`

**Interfaces:**
- Consumes: `CryptoProvider`
- Produces: `Envelope` struct (`V, ID, AgentID, IAT, Exp, Type, Sig, Payload`), `NewEnvelope(...)`, `Sign(envelope, provider) ([]byte, error)`, `Verify(envelope, signature, provider) error`, `CanonicalBytes(envelope)`, `ParseEnvelope(data) (*Envelope, error)`

- [ ] **Step 1: Define Envelope struct + JSON tags (v, id, agent_id, iat, exp, type, sig, payload)**

- [ ] **Step 2: CanonicalBytes (deterministic encoding for signing), Sign, Verify**

- [ ] **Step 3: ParseEnvelope + validation (exp not expired, iat reasonable, required fields)**

- [ ] **Step 4: go build ./pkg/websocket/security/...**

### Task 6: Create pkg/websocket/security/replay.go (nonce store)

**Files:**
- Create: `pkg/websocket/security/replay.go`

**Interfaces:**
- Consumes: none
- Produces: `ReplayStore` interface (`Seen(id) (bool, error)`, `Record(id)` error), `MemoryReplayStore`, `NewMemoryReplayStore(ttl)`, background eviction

- [ ] **Step 1: Define ReplayStore interface**

- [ ] **Step 2: Implement MemoryReplayStore with TTL eviction + bounded map**

- [ ] **Step 3: go build ./pkg/websocket/security/...**

### Task 7: Create pkg/websocket/security/policy.go (algorithm negotiation)

**Files:**
- Create: `pkg/websocket/security/policy.go`

**Interfaces:**
- Consumes: none
- Produces: `Policy` struct (`AllowedProviders`, `AllowedVersions`, `RequireSignature`, `AllowLegacy`), `NegotiateProvider(requested string) (string, error)`, `IsVersionAllowed(v int) bool`, `RejectDowngrade(requested, negotiated)`

- [ ] **Step 1: Define Policy + supported versions/providers lists**

- [ ] **Step 2: NegotiateProvider + downgrade rejection logic**

- [ ] **Step 3: go build ./pkg/websocket/security/...**

### Task 8: Enhance pkg/websocket/handler.go with security + RouteRegistrar component

**Files:**
- Modify: `pkg/websocket/handler.go` — integrate security modules into Hub/Client/HandleWebSocket
- Create: `pkg/websocket/component.go` — RouteRegistrar infra component + init() registration

**Interfaces:**
- Consumes: all security modules, config.WebsocketConfig
- Produces: secure Hub (per-client agent_id, envelope wrap/unwrap), signed message handling, middleware-style auth in readPump, RouteRegistrar component

- [ ] **Step 1: Add security fields to Client (agentID, cryptoProvider, replayStore, policy)**

- [ ] **Step 2: Wrap outgoing messages in v2 envelope, sign; unwrap/verify incoming v2; accept v1 only if allow_legacy**

- [ ] **Step 3: Authenticate on connect (mTLS cert or query param agent_id + identity registry lookup); reject unauthorized**

- [ ] **Step 4: Replay check on message.id; reject duplicates/expired**

- [ ] **Step 5: Create component.go: WebsocketComponent implementing InfrastructureComponent + RouteRegistrar, init() RegisterComponent("websocket", ...)**

- [ ] **Step 6: go build ./...**

### Task 9: Add config.yaml websocket example section

**Files:**
- Modify: `config.yaml` — add commented `websocket:` example block

- [ ] **Step 1: Add websocket config example to config.yaml**

### Task 10: Write tests/websocket_security_test.go

**Files:**
- Create: `tests/websocket_security_test.go`

**Interfaces:**
- Consumes: pkg/websocket security modules
- Produces: table-driven + single-path security tests

- [ ] **Step 1: TLS config validation test (TLS 1.3 min, cipher suites)**

- [ ] **Step 2: mTLS success/failure test (valid/invalid client cert)**

- [ ] **Step 3: Agent enrollment/activation/deactivation/revocation test**

- [ ] **Step 4: Message sign/verify + tampering test**

- [ ] **Step 5: Replay protection test (duplicate id rejected)**

- [ ] **Step 6: Expired command rejection test**

- [ ] **Step 7: Unauthorized command execution test (no signature / unknown agent)**

- [ ] **Step 8: Downgrade rejection test (v1 when allow_legacy=false)**

- [ ] **Step 9: go test ./tests/... -run WebSocketSecurity**

### Task 11: Run go build, go vet, go test to verify

**Files:**
- Run: `go build ./...`, `go vet ./...`, `go test ./...`

- [ ] **Step 1: go build ./...**

- [ ] **Step 2: go vet ./...**

- [ ] **Step 3: go test ./...**

- [ ] **Step 4: Commit (if requested by user)**
