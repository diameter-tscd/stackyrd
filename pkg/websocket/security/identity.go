package security

import (
	"errors"
	"sync"
	"time"
)

// ErrIdentityNotFound is returned when an agent id is unknown to the registry.
var ErrIdentityNotFound = errors.New("agent identity not found")

// ErrIdentityAlreadyExists is returned when registering a duplicate agent id.
var ErrIdentityAlreadyExists = errors.New("agent identity already exists")

// ErrIdentityInactive is returned when an agent is not active.
var ErrIdentityInactive = errors.New("agent identity is not active")

// ErrIdentityRevoked is returned when an agent has been revoked.
var ErrIdentityRevoked = errors.New("agent identity is revoked")

// AgentIdentity represents a registered agent's cryptographic identity.
type AgentIdentity struct {
	ID        string    `json:"id"`
	PublicKey []byte    `json:"public_key"`
	Active    bool      `json:"active"`
	Revoked   bool      `json:"revoked"`
	CreatedAt int64     `json:"created_at"`
	UpdatedAt int64     `json:"updated_at"`
}

// IdentityProvider manages agent identities: registration, activation,
// deactivation, revocation, and credential rotation. Identity is independent
// of the underlying transport (works with both app-level mTLS and
// proxy-forwarded identity).
type IdentityProvider interface {
	// Register enrolls a new agent with a unique id and public key.
	Register(id string, publicKey []byte) (*AgentIdentity, error)
	// Activate marks an agent as active (able to establish trusted sessions).
	Activate(id string) error
	// Deactivate marks an agent as inactive.
	Deactivate(id string) error
	// Revoke permanently revokes an agent; revoked agents cannot authenticate.
	Revoke(id string) error
	// IsActive reports whether the agent is active and not revoked.
	IsActive(id string) bool
	// IsRevoked reports whether the agent has been revoked.
	IsRevoked(id string) bool
	// GetPublicKey returns the agent's current public key.
	GetPublicKey(id string) ([]byte, bool)
	// RotateKey replaces the agent's public key (credential rotation without
	// reinstallation). The old key is retained briefly by callers for
	// in-flight verification during the rotation window.
	RotateKey(id string, newPublicKey []byte) error
	// List returns a snapshot of all known identities.
	List() []*AgentIdentity
}

// MemoryIdentityProvider is an in-memory IdentityProvider implementation.
// It is safe for concurrent use and suitable for single-node deployments;
// it can be backed by a database or file store by implementing the same
// interface.
type MemoryIdentityProvider struct {
	mu        sync.RWMutex
	identities map[string]*AgentIdentity
}

// NewMemoryIdentityProvider creates an empty in-memory identity registry.
func NewMemoryIdentityProvider() *MemoryIdentityProvider {
	return &MemoryIdentityProvider{
		identities: make(map[string]*AgentIdentity),
	}
}

// Register enrolls a new agent. Returns ErrIdentityAlreadyExists if id exists.
func (m *MemoryIdentityProvider) Register(id string, publicKey []byte) (*AgentIdentity, error) {
	if id == "" {
		return nil, errors.New("agent id must not be empty")
	}
	if len(publicKey) == 0 {
		return nil, errors.New("public key must not be empty")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.identities[id]; exists {
		return nil, ErrIdentityAlreadyExists
	}
	now := time.Now().Unix()
	ident := &AgentIdentity{
		ID:        id,
		PublicKey: append([]byte(nil), publicKey...),
		Active:    false,
		Revoked:   false,
		CreatedAt: now,
		UpdatedAt: now,
	}
	m.identities[id] = ident
	return ident, nil
}

// Activate marks an agent as active.
func (m *MemoryIdentityProvider) Activate(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ident, ok := m.identities[id]
	if !ok {
		return ErrIdentityNotFound
	}
	if ident.Revoked {
		return ErrIdentityRevoked
	}
	ident.Active = true
	ident.UpdatedAt = time.Now().Unix()
	return nil
}

// Deactivate marks an agent as inactive.
func (m *MemoryIdentityProvider) Deactivate(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ident, ok := m.identities[id]
	if !ok {
		return ErrIdentityNotFound
	}
	ident.Active = false
	ident.UpdatedAt = time.Now().Unix()
	return nil
}

// Revoke permanently revokes an agent.
func (m *MemoryIdentityProvider) Revoke(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ident, ok := m.identities[id]
	if !ok {
		return ErrIdentityNotFound
	}
	ident.Revoked = true
	ident.Active = false
	ident.UpdatedAt = time.Now().Unix()
	return nil
}

// IsActive reports whether the agent is active and not revoked.
func (m *MemoryIdentityProvider) IsActive(id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ident, ok := m.identities[id]
	if !ok {
		return false
	}
	return ident.Active && !ident.Revoked
}

// IsRevoked reports whether the agent has been revoked.
func (m *MemoryIdentityProvider) IsRevoked(id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ident, ok := m.identities[id]
	if !ok {
		return false
	}
	return ident.Revoked
}

// GetPublicKey returns the agent's current public key.
func (m *MemoryIdentityProvider) GetPublicKey(id string) ([]byte, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ident, ok := m.identities[id]
	if !ok {
		return nil, false
	}
	pk := make([]byte, len(ident.PublicKey))
	copy(pk, ident.PublicKey)
	return pk, true
}

// RotateKey replaces the agent's public key.
func (m *MemoryIdentityProvider) RotateKey(id string, newPublicKey []byte) error {
	if len(newPublicKey) == 0 {
		return errors.New("public key must not be empty")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	ident, ok := m.identities[id]
	if !ok {
		return ErrIdentityNotFound
	}
	if ident.Revoked {
		return ErrIdentityRevoked
	}
	ident.PublicKey = append([]byte(nil), newPublicKey...)
	ident.UpdatedAt = time.Now().Unix()
	return nil
}

// List returns a snapshot of all known identities.
func (m *MemoryIdentityProvider) List() []*AgentIdentity {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*AgentIdentity, 0, len(m.identities))
	for _, ident := range m.identities {
		cp := *ident
		cp.PublicKey = append([]byte(nil), ident.PublicKey...)
		out = append(out, &cp)
	}
	return out
}
