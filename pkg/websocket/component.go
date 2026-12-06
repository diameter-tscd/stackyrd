package websocket

import (
	"fmt"
	"time"

	"stackyrd/config"
	"stackyrd/pkg/infrastructure"
	"stackyrd/pkg/logger"
	"stackyrd/pkg/websocket/security"

	"github.com/labstack/echo/v4"
)

var (
	_ infrastructure.InfrastructureComponent = (*WebsocketComponent)(nil)
	_ infrastructure.RouteRegistrar          = (*WebsocketComponent)(nil)
)

// WebsocketComponent exposes secure WebSocket server-agent communication as an
// infrastructure component. It is auto-registered via init() and toggled by
// websocket.enabled in config.yaml.
type WebsocketComponent struct {
	enabled bool
	path    string
	hub     *Hub
	logger  *logger.Logger
	cfg     config.WebsocketConfig
}

// Name returns the component display name.
func (w *WebsocketComponent) Name() string { return "Websocket" }

// Close gracefully shuts down the websocket hub and closes all clients.
func (w *WebsocketComponent) Close() error {
	if w.hub == nil {
		return nil
	}
	w.hub.mu.Lock()
	for client := range w.hub.clients {
		delete(w.hub.clients, client)
		delete(w.hub.clientsByID, client.ID)
		close(client.Send)
		_ = client.Conn.Close()
	}
	w.hub.mu.Unlock()
	w.logger.Info("Websocket component closed", "path", w.path)
	return nil
}

// GetStatus returns the current websocket status for the TUI/health endpoints.
func (w *WebsocketComponent) GetStatus() map[string]any {
	if w.hub == nil {
		return map[string]any{"connected": false, "path": w.path, "clients": 0}
	}
	return map[string]any{
		"connected":  w.enabled,
		"path":       w.path,
		"clients":    w.hub.ConnectedClients(),
		"provider":   w.cfg.CryptoProvider,
		"legacy":     w.cfg.AllowLegacy,
		"mtls":       w.cfg.MTLS.Enabled,
		"proxy":      w.cfg.Proxy.Enabled,
	}
}

// RouteHandlers returns the websocket route mounted under websocket.path.
func (w *WebsocketComponent) RouteHandlers() []infrastructure.RouteHandler {
	return []infrastructure.RouteHandler{
		{
			Path: w.path,
			Mode: infrastructure.RouterCustom,
			Handler: func(g *echo.Group) {
				g.GET("", HandleWebSocket(w.hub))
			},
		},
	}
}

func init() {
	infrastructure.RegisterComponent("websocket", func(cfg *config.Config, log *logger.Logger) (infrastructure.InfrastructureComponent, error) {
		if !cfg.Websocket.Enabled {
			return nil, nil
		}

		policy := security.DefaultPolicy()
		if cfg.Websocket.AllowLegacy {
			policy.AllowLegacy = true
		}
		if !cfg.Websocket.RequireSignature {
			policy.RequireSignature = false
		}
		// Provider negotiation: reject unsupported/downgraded selections.
		provider, err := policy.NegotiateProvider(cfg.Websocket.CryptoProvider)
		if err != nil {
			return nil, fmt.Errorf("websocket crypto provider %q: %w", cfg.Websocket.CryptoProvider, err)
		}

		var crypto security.CryptoProvider
		switch provider {
		case security.AlgorithmEd25519:
			crypto, err = security.NewClassicalProvider()
			if err != nil {
				return nil, fmt.Errorf("create classical crypto provider: %w", err)
			}
		case security.AlgorithmHybridPQC:
			// Feature-gated PQC slot: falls back to classical when PQC is not
			// available, keeping the system operational (PQC is optional).
			crypto, err = security.NewClassicalProvider()
			if err != nil {
				return nil, fmt.Errorf("create classical crypto provider (pqc fallback): %w", err)
			}
			log.Info("Websocket PQC provider requested but not available; using classical ed25519", "requested", provider)
		default:
			return nil, fmt.Errorf("%w: %s", security.ErrProviderNotAllowed, provider)
		}

		ttl, err := time.ParseDuration(cfg.Websocket.NonceTTL)
		if err != nil {
			ttl = 5 * time.Minute
		}
		replay := security.NewMemoryReplayStore(ttl, 100000)
		identity := security.NewMemoryIdentityProvider()

		hub := NewSecureHub(cfg.Websocket, identity, replay, crypto, policy, log)

		comp := &WebsocketComponent{
			enabled: true,
			path:    cfg.Websocket.Path,
			hub:     hub,
			logger:  log,
			cfg:     cfg.Websocket,
		}

		log.Info("Websocket component initialized", "path", cfg.Websocket.Path, "provider", provider, "legacy", cfg.Websocket.AllowLegacy, "mtls", cfg.Websocket.MTLS.Enabled)
		return comp, nil
	})
}
