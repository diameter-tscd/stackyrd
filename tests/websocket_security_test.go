package main_test

import (
	"crypto/tls"
	"io"
	"testing"
	"time"

	"stackyrd/config"
	"stackyrd/pkg/logger"
	"stackyrd/pkg/websocket/security"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testLogger returns a no-op logger for tests.
func testLogger() *logger.Logger {
	return logger.New(false, io.Discard)
}

func TestWebSocketSecurity_ClassicalSignVerify(t *testing.T) {
	provider, err := security.NewClassicalProvider()
	require.NoError(t, err)
	assert.Equal(t, security.AlgorithmEd25519, provider.Algorithm())
	assert.Equal(t, uint(1), provider.Version())

	payload := []byte("secure command payload")
	sig, err := provider.Sign(payload)
	require.NoError(t, err)
	assert.NotEmpty(t, sig)

	require.NoError(t, provider.Verify(payload, sig))

	// Tampered payload must fail verification.
	tampered := append([]byte(nil), payload...)
	tampered[0] ^= 0xff
	assert.Error(t, provider.Verify(tampered, sig))

	// Bogus signature must fail.
	assert.Error(t, provider.Verify(payload, []byte("not-a-signature")))
}

func TestWebSocketSecurity_EnvelopeSignVerify(t *testing.T) {
	provider, err := security.NewClassicalProvider()
	require.NoError(t, err)

	now := time.Now().Unix()
	env := security.NewEnvelope("nonce-1", "agent-a", "command", now, now+300, map[string]any{"op": "start"})
	require.NoError(t, env.Sign(provider))
	assert.NotEmpty(t, env.Sig)

	require.NoError(t, env.Verify(provider))

	// Tampered payload invalidates signature.
	env.Payload = map[string]any{"op": "stop"}
	assert.Error(t, env.Verify(provider))

	// Expired envelope.
	old := security.NewEnvelope("nonce-2", "agent-a", "command", now-600, now-300, nil)
	require.NoError(t, old.Sign(provider))
	assert.Error(t, old.Verify(provider))

	// Not-yet-valid envelope.
	future := security.NewEnvelope("nonce-3", "agent-a", "command", now+600, now+900, nil)
	require.NoError(t, future.Sign(provider))
	assert.Error(t, future.Verify(provider))
}

func TestWebSocketSecurity_EnvelopeParseLegacy(t *testing.T) {
	raw := []byte(`{"v":1,"id":"nonce-legacy","type":"ping","payload":"pong"}`)
	env, err := security.ParseEnvelope(raw)
	require.NoError(t, err)
	assert.True(t, env.IsLegacy())
	assert.False(t, env.IsSecure())
	assert.Equal(t, "ping", env.Type)
}

func TestWebSocketSecurity_IdentityLifecycle(t *testing.T) {
	registry := security.NewMemoryIdentityProvider()
	pubKey := []byte("agent-public-key-bytes")

	ident, err := registry.Register("agent-a", pubKey)
	require.NoError(t, err)
	assert.Equal(t, "agent-a", ident.ID)
	assert.False(t, ident.Active)
	assert.False(t, ident.Revoked)

	_, err = registry.Register("agent-a", pubKey)
	assert.ErrorIs(t, err, security.ErrIdentityAlreadyExists)

	assert.False(t, registry.IsActive("agent-a"))

	require.NoError(t, registry.Activate("agent-a"))
	assert.True(t, registry.IsActive("agent-a"))

	got, ok := registry.GetPublicKey("agent-a")
	require.True(t, ok)
	assert.Equal(t, pubKey, got)

	require.NoError(t, registry.Deactivate("agent-a"))
	assert.False(t, registry.IsActive("agent-a"))

	require.NoError(t, registry.Activate("agent-a"))
	require.NoError(t, registry.Revoke("agent-a"))
	assert.True(t, registry.IsRevoked("agent-a"))
	assert.False(t, registry.IsActive("agent-a"))

	assert.ErrorIs(t, registry.RotateKey("agent-a", []byte("new-key")), security.ErrIdentityRevoked)

	assert.False(t, registry.IsActive("unknown"))
	_, ok = registry.GetPublicKey("unknown")
	assert.False(t, ok)
}

func TestWebSocketSecurity_ReplayProtection(t *testing.T) {
	store := security.NewMemoryReplayStore(time.Minute, 1000)

	dup, err := store.Record("nonce-1")
	require.NoError(t, err)
	assert.False(t, dup)

	dup, err = store.Record("nonce-1")
	require.NoError(t, err)
	assert.True(t, dup)

	dup, err = store.Record("nonce-2")
	require.NoError(t, err)
	assert.False(t, dup)

	assert.Equal(t, 2, store.Size())
}

func TestWebSocketSecurity_ReplayExpiration(t *testing.T) {
	store := security.NewMemoryReplayStore(time.Nanosecond, 1000)

	dup, err := store.Record("nonce-short")
	require.NoError(t, err)
	assert.False(t, dup)

	time.Sleep(10 * time.Millisecond)

	dup, err = store.Record("nonce-short")
	require.NoError(t, err)
	assert.False(t, dup)
}

func TestWebSocketSecurity_PolicyNegotiation(t *testing.T) {
	policy := security.DefaultPolicy()
	assert.True(t, policy.SignatureRequired())
	assert.False(t, policy.AllowLegacy)
	assert.True(t, policy.IsVersionAllowed(security.ProtocolVersionSecure))
	assert.True(t, policy.IsVersionAllowed(security.ProtocolVersionLegacy))

	provider, err := policy.NegotiateProvider(security.AlgorithmEd25519)
	require.NoError(t, err)
	assert.Equal(t, security.AlgorithmEd25519, provider)

	_, err = policy.NegotiateProvider("not-a-real-algorithm")
	assert.ErrorIs(t, err, security.ErrProviderNotAllowed)

	assert.ErrorIs(t, policy.RequireSecureVersion(security.ProtocolVersionLegacy), security.ErrDowngradeNotAllowed)
	assert.NoError(t, policy.RequireSecureVersion(security.ProtocolVersionSecure))

	provider, err = policy.NegotiateProvider("")
	require.NoError(t, err)
	assert.Equal(t, security.AlgorithmEd25519, provider)
}

func TestWebSocketSecurity_PolicyAllowLegacy(t *testing.T) {
	policy := security.DefaultPolicy()
	policy.AllowLegacy = true
	assert.NoError(t, policy.RequireSecureVersion(security.ProtocolVersionLegacy))
	assert.NoError(t, policy.RequireSecureVersion(security.ProtocolVersionSecure))
}

func TestWebSocketSecurity_TLSConfig(t *testing.T) {
	cfg := config.WebsocketConfig{
		MTLS: config.WebsocketMTLS{
			Enabled:        true,
			CAFile:         "testdata/nonexistent-ca.pem",
			CertFile:       "testdata/nonexistent-cert.pem",
			KeyFile:        "testdata/nonexistent-key.pem",
			ClientCAFile:   "testdata/nonexistent-client-ca.pem",
		},
	}
	_, err := security.BuildTLSConfig(cfg)
	assert.Error(t, err) // missing cert files → error

	cfg2 := config.WebsocketConfig{}
	tlsCfg, err := security.BuildTLSConfig(cfg2)
	require.NoError(t, err)
	assert.True(t, tlsCfg.MinVersion == tls.VersionTLS13, "expected TLS 1.3 min version")
	assert.Nil(t, tlsCfg.ClientCAs)
	assert.Equal(t, tls.NoClientCert, tlsCfg.ClientAuth)
}
