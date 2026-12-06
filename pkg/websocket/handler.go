package websocket

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"stackyrd/config"
	"stackyrd/pkg/logger"
	"stackyrd/pkg/websocket/security"

	"github.com/gorilla/websocket"
	"github.com/labstack/echo/v4"
)

var _ = &Hub{} // suppress unused lint; imported by other packages

var wsClientSeq atomic.Int64

var upgrader = websocket.Upgrader{
	// Reject cross-origin browsers (CSWSH) while allowing non-browser clients
	// and same-origin pages.
	CheckOrigin: func(r *http.Request) bool {
		origin := r.Header.Get("Origin")
		if origin == "" {
			return true
		}
		u, err := url.Parse(origin)
		if err != nil {
			return false
		}
		return strings.EqualFold(u.Host, r.Host)
	},
}

// SecurityContext bundles the security modules used by a secure hub. When nil,
// the hub operates in legacy (unsecured) mode for backward compatibility.
type SecurityContext struct {
	Config   config.WebsocketConfig
	Identity security.IdentityProvider
	Replay   security.ReplayStore
	Crypto   security.CryptoProvider
	Policy   security.Policy
	L        *logger.Logger
}

// Client represents a WebSocket client
type Client struct {
	ID      string
	AgentID string // authenticated agent identity (empty in legacy mode)
	Conn    *websocket.Conn
	Send    chan []byte
	Hub     *Hub
}

// Hub manages WebSocket connections
type Hub struct {
	clients     map[*Client]bool
	clientsByID map[string]*Client
	broadcast   chan []byte
	register    chan *Client
	unregister  chan *Client
	sec         *SecurityContext
	mu          sync.RWMutex
}

// Message represents a WebSocket message (inner payload of the security envelope)
type Message struct {
	Type    string `json:"type"`
	Payload any    `json:"payload"`
	Room    string `json:"room,omitempty"`
}

// NewHub creates a new WebSocket hub in legacy (unsecured) mode.
func NewHub() *Hub {
	return &Hub{
		clients:     make(map[*Client]bool),
		clientsByID: make(map[string]*Client),
		broadcast:   make(chan []byte, 256),
		register:    make(chan *Client, 64),
		unregister:  make(chan *Client, 64),
	}
}

// NewSecureHub creates a WebSocket hub with the given security context.
func NewSecureHub(cfg config.WebsocketConfig, identity security.IdentityProvider, replay security.ReplayStore, crypto security.CryptoProvider, policy security.Policy, l *logger.Logger) *Hub {
	return &Hub{
		clients:     make(map[*Client]bool),
		clientsByID: make(map[string]*Client),
		broadcast:   make(chan []byte, 256),
		register:    make(chan *Client, 64),
		unregister:  make(chan *Client, 64),
		sec: &SecurityContext{
			Config:   cfg,
			Identity: identity,
			Replay:   replay,
			Crypto:   crypto,
			Policy:   policy,
			L:        l,
		},
	}
}

// Run starts the hub
func (h *Hub) Run() {
	for {
		select {
		case client := <-h.register:
			h.mu.Lock()
			if _, exists := h.clientsByID[client.ID]; exists {
				h.mu.Unlock()
				close(client.Send)
				log.Printf("Rejected duplicate client: %s", client.ID)
				continue
			}
			h.clients[client] = true
			h.clientsByID[client.ID] = client
			h.mu.Unlock()
			log.Printf("Client connected: %s", client.ID)

		case client := <-h.unregister:
			h.mu.Lock()
			if _, ok := h.clients[client]; ok {
				delete(h.clients, client)
				if h.clientsByID[client.ID] == client {
					delete(h.clientsByID, client.ID)
				}
				close(client.Send)
			}
			h.mu.Unlock()
			log.Printf("Client disconnected: %s", client.ID)

		case message := <-h.broadcast:
			h.mu.Lock()
			for client := range h.clients {
				select {
				case client.Send <- message:
				default:
					close(client.Send)
					delete(h.clients, client)
				}
			}
			h.mu.Unlock()
		}
	}
}

// Broadcast sends a message to all clients. When security is enabled the raw
// message bytes are wrapped in a signed v2 envelope before delivery.
func (h *Hub) Broadcast(message []byte) {
	h.broadcast <- h.PrepareOut(message)
}

// SendToClient sends a message to a specific client.
func (h *Hub) SendToClient(clientID string, message []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	client, ok := h.clientsByID[clientID]
	if !ok {
		return
	}
	out := h.PrepareOut(message)
	select {
	case client.Send <- out:
	default:
		delete(h.clients, client)
		if h.clientsByID[clientID] == client {
			delete(h.clientsByID, clientID)
		}
		close(client.Send)
	}
}

// PrepareOut wraps outgoing raw message bytes in a signed v2 envelope when
// security is enabled; otherwise returns the bytes unchanged.
func (h *Hub) PrepareOut(message []byte) []byte {
	if h.sec == nil || h.sec.Crypto == nil {
		return message
	}
	// Normalize the payload to a Go value so the canonical encoding is
	// stable across sign/verify round-trips (json.RawMessage vs map[string]any
	// marshal differently).
	var payload any
	_ = json.Unmarshal(message, &payload)
	env := security.NewEnvelope(nonceID(), "", "data", time.Now().Unix(), 0, payload)
	if err := env.Sign(h.sec.Crypto); err != nil {
		log.Printf("Failed to sign outgoing message: %v", err)
		return message
	}
	out, err := json.Marshal(env)
	if err != nil {
		log.Printf("Failed to marshal outgoing envelope: %v", err)
		return message
	}
	return out
}

// ConnectedClients returns the number of connected clients
func (h *Hub) ConnectedClients() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.clients)
}

// HandleWebSocket handles WebSocket connections. Authenticates the client
// before upgrading when security is enabled.
func HandleWebSocket(hub *Hub) echo.HandlerFunc {
	return func(c echo.Context) error {
		// Authenticate before upgrading when security is enabled.
		if hub.sec != nil {
			agentID, ok := hub.authenticateClient(c.Request(), hub.sec)
			if !ok {
				return echo.NewHTTPError(http.StatusForbidden, "unauthorized websocket client")
			}
			// Stamp the authenticated agent id onto the context for the
			// upgrader path to consume.
			c.Set("ws_agent_id", agentID)
		}

		_ = http.NewResponseController(c.Response()).SetWriteDeadline(time.Time{})
		conn, err := upgrader.Upgrade(c.Response().Writer, c.Request(), nil)
		if err != nil {
			log.Printf("WebSocket upgrade error: %v", err)
			return nil
		}

		clientID := c.QueryParam("client_id")
		if clientID == "" {
			clientID = fmt.Sprintf("ws-%d-%d", time.Now().UnixNano(), wsClientSeq.Add(1))
		}

		agentID, _ := c.Get("ws_agent_id").(string)

		client := &Client{
			ID:      clientID,
			AgentID: agentID,
			Conn:    conn,
			Send:    make(chan []byte, 256),
			Hub:     hub,
		}

		hub.register <- client

		go client.writePump()
		go client.readPump()

		return nil
	}
}

// authenticateClient validates the connecting client's identity. Supports
// app-level mTLS (client cert subject) and proxy-forwarded identity. Falls
// back to the ?agent_id= query parameter when enrollment is enabled and no
// transport identity is present.
func (h *Hub) authenticateClient(r *http.Request, sec *SecurityContext) (string, bool) {
	if sec.Identity == nil {
		return "", false
	}

	identity, ok := security.ClientCertIdentity(r, sec.Config)
	if ok {
		if sec.Identity.IsActive(identity) {
			return identity, true
		}
		// Revoked/inactive client cert: reject.
		return "", false
	}

	// Fallback: query-param agent id (enrollment / non-mTLS agents).
	agentID := r.URL.Query().Get("agent_id")
	if agentID != "" && sec.Config.EnrollmentEnabled {
		if sec.Identity.IsActive(agentID) {
			return agentID, true
		}
		return "", false
	}
	return "", false
}

// readPump reads messages from the WebSocket connection
func (c *Client) readPump() {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("panic in readPump: %v", r)
		}
		c.Hub.unregister <- c
		_ = c.Conn.Close()
	}()

	c.Conn.SetReadLimit(1 << 20)
	_ = c.Conn.SetReadDeadline(time.Now().Add(60 * time.Second))
	c.Conn.SetPongHandler(func(string) error {
		return c.Conn.SetReadDeadline(time.Now().Add(60 * time.Second))
	})

	for {
		_, raw, err := c.Conn.ReadMessage()
		if err != nil {
			if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseAbnormalClosure) {
				log.Printf("WebSocket read error: %v", err)
			}
			break
		}

		msg, ok := c.UnwrapInbound(raw)
		if !ok {
			// Invalid/replay/expired message: skip without processing.
			continue
		}
		c.handleMessage(msg)
	}
}

// UnwrapInbound parses raw wire bytes into a Message, validating the security
// envelope when enabled. Returns false if the message should be rejected.
func (c *Client) UnwrapInbound(raw []byte) (Message, bool) {
	if c.Hub.sec == nil {
		var msg Message
		if err := json.Unmarshal(raw, &msg); err != nil {
			log.Printf("JSON unmarshal error: %v", err)
			return Message{}, false
		}
		return msg, true
	}

	sec := c.Hub.sec
	env, err := security.ParseEnvelope(raw)
	if err != nil {
		log.Printf("Invalid envelope: %v", err)
		return Message{}, false
	}

	if env.IsLegacy() {
		if !sec.Policy.AllowLegacy {
			log.Printf("Rejected legacy v1 message (legacy disabled)")
			return Message{}, false
		}
		// Backward compatible: legacy envelope fields map directly to Message.
		return Message{Type: env.Type, Payload: env.Payload}, true
	}

	// v2 secured message.
	if sec.Policy.RequireSignature && env.Sig == "" {
		log.Printf("Rejected unsigned v2 message")
		return Message{}, false
	}

	// Replay protection: reject duplicate message ids.
	if sec.Replay != nil {
		if dup, err := sec.Replay.Record(env.ID); err != nil || dup {
			if err != nil {
				log.Printf("Replay store error: %v", err)
			}
			log.Printf("Rejected replayed message id: %s", env.ID)
			return Message{}, false
		}
	}

	// Validate signature when required or present.
	if env.Sig != "" {
		if sec.Crypto == nil {
			log.Printf("Rejected signed message with no crypto provider")
			return Message{}, false
		}
		if err := env.Verify(sec.Crypto); err != nil {
			log.Printf("Rejected message with invalid signature: %v", err)
			return Message{}, false
		}
	}

	// Agent must be active.
	if env.AgentID != "" && sec.Identity != nil && !sec.Identity.IsActive(env.AgentID) {
		log.Printf("Rejected message from inactive/revoked agent: %s", env.AgentID)
		return Message{}, false
	}

	// The envelope's Type is the logical message type and Payload is the
	// message content; this preserves the existing Message{Type, Payload, Room}
	// structure as the inner payload.
	return Message{Type: env.Type, Payload: env.Payload}, true
}

// writePump writes messages to the WebSocket connection
func (c *Client) writePump() {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("panic in writePump: %v", r)
		}
		c.Hub.unregister <- c
		_ = c.Conn.Close()
	}()

	for message := range c.Send {
		_ = c.Conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if err := c.Conn.WriteMessage(websocket.TextMessage, message); err != nil {
			log.Printf("WebSocket write error: %v", err)
			break
		}
	}
}

// handleMessage handles incoming messages
func (c *Client) handleMessage(msg Message) {
	switch msg.Type {
	case "ping":
		response := Message{
			Type:    "pong",
			Payload: "pong",
		}
		data, err := json.Marshal(response)
		if err != nil {
			return
		}
		c.Hub.SendToClient(c.ID, data)

	case "broadcast":
		data, _ := json.Marshal(msg)
		c.Hub.Broadcast(data)

	default:
		log.Printf("Unknown message type: %s", msg.Type)
	}
}

// BroadcastMessage broadcasts a message to all connected clients
func BroadcastMessage(hub *Hub, messageType string, payload any) {
	msg := Message{
		Type:    messageType,
		Payload: payload,
	}
	data, err := json.Marshal(msg)
	if err != nil {
		log.Printf("JSON marshal error: %v", err)
		return
	}
	hub.Broadcast(data)
}

// Stats returns hub statistics
func (h *Hub) Stats() map[string]any {
	return map[string]any{
		"connected_clients": h.ConnectedClients(),
	}
}

// CryptoProvider returns the hub's crypto provider (useful for tests).
func (h *Hub) CryptoProvider() security.CryptoProvider {
	if h.sec == nil {
		return nil
	}
	return h.sec.Crypto
}

// nonceID generates a unique message nonce id.
func nonceID() string {
	return fmt.Sprintf("nonce-%d-%d", time.Now().UnixNano(), wsClientSeq.Add(1))
}
