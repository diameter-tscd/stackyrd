package websocket_test

import (
	"encoding/json"
	"io"
	"testing"
	"time"

	"stackyrd/config"
	"stackyrd/pkg/logger"
	"stackyrd/pkg/websocket"
	"stackyrd/pkg/websocket/security"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestHub(t *testing.T) (*websocket.Hub, security.IdentityProvider) {
	provider, err := security.NewClassicalProvider()
	require.NoError(t, err)

	registry := security.NewMemoryIdentityProvider()
	ident, err := registry.Register("agent-a", []byte("pub-key-a"))
	require.NoError(t, err)
	assert.NotNil(t, ident)
	require.NoError(t, registry.Activate("agent-a"))

	replay := security.NewMemoryReplayStore(time.Minute, 1000)
	policy := security.DefaultPolicy()

	hub := websocket.NewSecureHub(config.WebsocketConfig{
		AllowLegacy:       false,
		RequireSignature:  true,
		CryptoProvider:    security.AlgorithmEd25519,
		EnrollmentEnabled: true,
	}, registry, replay, provider, policy, testSecLogger())

	return hub, registry
}

func testSecLogger() *logger.Logger {
	return logger.New(false, io.Discard)
}

func TestHubSecurePrepareOut(t *testing.T) {
	hub, _ := newTestHub(t)

	out := hub.PrepareOut([]byte(`{"type":"pong","payload":"pong"}`))
	assert.NotEqual(t, []byte(`{"type":"pong","payload":"pong"}`), out)

	var env security.Envelope
	require.NoError(t, json.Unmarshal(out, &env))
	assert.True(t, env.IsSecure())
	assert.NotEmpty(t, env.ID)
	assert.NotEmpty(t, env.Sig)
	require.NoError(t, env.Verify(hub.CryptoProvider()))

	// Legacy mode hub sends bytes unchanged.
	legacyHub := websocket.NewHub()
	out2 := legacyHub.PrepareOut([]byte("raw"))
	assert.Equal(t, []byte("raw"), out2)
}

func TestHubSecureUnwrapInbound(t *testing.T) {
	hub, registry := newTestHub(t)
	client := &websocket.Client{Hub: hub}

	// Legacy v1 rejected when allow_legacy=false.
	legacy := []byte(`{"v":1,"id":"nonce-x","type":"ping","payload":"pong"}`)
	_, ok := client.UnwrapInbound(legacy)
	assert.False(t, ok)

	// Valid v2 envelope unwraps.
	now := time.Now().Unix()
	inner := security.NewEnvelope("nonce-y", "agent-a", "command", now, now+300, map[string]any{"op": "start"})
	require.NoError(t, inner.Sign(hub.CryptoProvider()))
	wire, err := json.Marshal(inner)
	require.NoError(t, err)

	msg, ok := client.UnwrapInbound(wire)
	require.True(t, ok)
	assert.Equal(t, "command", msg.Type)

	// Replay of same nonce rejected.
	_, ok = client.UnwrapInbound(wire)
	assert.False(t, ok)

	// Inactive agent rejected.
	require.NoError(t, registry.Deactivate("agent-a"))
	assert.False(t, registry.IsActive("agent-a"))
	inner2 := security.NewEnvelope("nonce-z", "agent-a", "command", now, now+300, nil)
	require.NoError(t, inner2.Sign(hub.CryptoProvider()))
	wire2, err := json.Marshal(inner2)
	require.NoError(t, err)
	_, ok = client.UnwrapInbound(wire2)
	assert.False(t, ok)
}

func TestHubSecureUnwrapUnsignedV2(t *testing.T) {
	hub, _ := newTestHub(t)
	client := &websocket.Client{Hub: hub}

	// v2 without signature rejected when require_signature=true.
	unsigned := []byte(`{"v":2,"id":"nonce-unsigned","agent_id":"agent-a","iat":1,"exp":9999999999,"type":"ping","payload":"pong"}`)
	_, ok := client.UnwrapInbound(unsigned)
	assert.False(t, ok)
}
