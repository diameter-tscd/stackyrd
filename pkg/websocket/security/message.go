package security

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// ErrInvalidEnvelope is returned when a message envelope is malformed.
var ErrInvalidEnvelope = errors.New("invalid message envelope")

// ErrEnvelopeExpired is returned when a message's validity window has passed.
var ErrEnvelopeExpired = errors.New("message envelope expired")

// ErrEnvelopeNotYetValid is returned when a message's issued-at is in the future.
var ErrEnvelopeNotYetValid = errors.New("message envelope not yet valid")

// ErrLegacyDisabled is returned when a v1 (legacy) message is received but
// legacy messages are not allowed.
var ErrLegacyDisabled = errors.New("legacy protocol version disabled")

// ErrSignatureRequired is returned when a signed message is required but none
// is present or valid.
var ErrSignatureRequired = errors.New("signature required")

// Protocol versions.
const (
	ProtocolVersionLegacy = 1 // v1: no security fields (backward compatible)
	ProtocolVersionSecure = 2 // v2: signed, timestamped, expiry-bounded envelope
)

// Envelope is the versioned security envelope wrapping a WebSocket message.
// The existing Message{Type, Payload, Room} is carried inside Payload so the
// wire format for legacy clients is preserved.
type Envelope struct {
	V       int         `json:"v"`
	ID      string      `json:"id"`
	AgentID string      `json:"agent_id"`
	IAT     int64       `json:"iat"`
	Exp     int64       `json:"exp"`
	Type    string      `json:"type"`
	Sig     string      `json:"sig,omitempty"`
	Payload interface{} `json:"payload"`
}

// signedPayload is the canonical, fixed-field-order form covered by a
// signature. Encoding order is deterministic because Go marshals struct fields
// in declaration order.
type signedPayload struct {
	V       int         `json:"v"`
	ID      string      `json:"id"`
	AgentID string      `json:"agent_id"`
	IAT     int64       `json:"iat"`
	Exp     int64       `json:"exp"`
	Type    string      `json:"type"`
	Payload interface{} `json:"payload"`
}

// NewEnvelope constructs a v2 secure envelope. The caller sets IAT/Exp; a zero
// Exp means the message does not expire (not recommended for sensitive ops).
func NewEnvelope(id, agentID, msgType string, iat, exp int64, payload interface{}) *Envelope {
	return &Envelope{
		V:       ProtocolVersionSecure,
		ID:      id,
		AgentID: agentID,
		IAT:     iat,
		Exp:     exp,
		Type:    msgType,
		Payload: payload,
	}
}

// CanonicalBytes returns the deterministic byte form of the envelope covered by
// a signature (excludes the Sig field itself).
func (e *Envelope) CanonicalBytes() ([]byte, error) {
	sp := signedPayload{
		V:       e.V,
		ID:      e.ID,
		AgentID: e.AgentID,
		IAT:     e.IAT,
		Exp:     e.Exp,
		Type:    e.Type,
		Payload: e.Payload,
	}
	return json.Marshal(sp)
}

// Sign produces a signature over the envelope using the provider and stores it
// in e.Sig (base64 is not applied here; callers encode when framing).
func (e *Envelope) Sign(provider CryptoProvider) error {
	if provider == nil {
		return errors.New("crypto provider is nil")
	}
	canonical, err := e.CanonicalBytes()
	if err != nil {
		return fmt.Errorf("marshal canonical: %w", err)
	}
	sig, err := provider.Sign(canonical)
	if err != nil {
		return fmt.Errorf("sign: %w", err)
	}
	e.Sig = encodeBase64(sig)
	return nil
}

// Verify validates the envelope's signature against the provider and checks the
// validity window. A zero/empty Sig fails when requireSignature is true.
func (e *Envelope) Verify(provider CryptoProvider) error {
	if provider == nil {
		return errors.New("crypto provider is nil")
	}
	if e.Sig == "" {
		return ErrSignatureRequired
	}
	sig, err := decodeBase64(e.Sig)
	if err != nil {
		return fmt.Errorf("decode signature: %w", err)
	}
	canonical, err := e.CanonicalBytes()
	if err != nil {
		return fmt.Errorf("marshal canonical: %w", err)
	}
	if err := provider.Verify(canonical, sig); err != nil {
		return fmt.Errorf("verify signature: %w", err)
	}
	return e.validateWindow()
}

// validateWindow checks IAT/Exp against the current time.
func (e *Envelope) validateWindow() error {
	now := time.Now().Unix()
	if e.IAT > now {
		return ErrEnvelopeNotYetValid
	}
	if e.Exp != 0 && now > e.Exp {
		return ErrEnvelopeExpired
	}
	return nil
}

// ParseEnvelope decodes a JSON envelope from raw message bytes. v1 envelopes
// (no security fields) are returned as-is with V=1; v2 envelopes are fully
// populated.
func ParseEnvelope(data []byte) (*Envelope, error) {
	var e Envelope
	if err := json.Unmarshal(data, &e); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidEnvelope, err)
	}
	if e.ID == "" {
		return nil, fmt.Errorf("%w: missing message id", ErrInvalidEnvelope)
	}
	if e.AgentID == "" && e.V == ProtocolVersionSecure {
		return nil, fmt.Errorf("%w: missing agent_id", ErrInvalidEnvelope)
	}
	return &e, nil
}

// IsSecure reports whether the envelope is a v2 secured message.
func (e *Envelope) IsSecure() bool { return e.V == ProtocolVersionSecure }

// IsLegacy reports whether the envelope is a v1 legacy message.
func (e *Envelope) IsLegacy() bool { return e.V == ProtocolVersionLegacy }

// encodeBase64 encodes bytes to base64 (standard encoding, no padding).
func encodeBase64(b []byte) string {
	return base64.StdEncoding.EncodeToString(b)
}

// decodeBase64 decodes a standard base64 string (with or without padding).
func decodeBase64(s string) ([]byte, error) {
	if len(s) == 0 {
		return nil, errors.New("empty signature")
	}
	return base64.StdEncoding.DecodeString(s)
}
