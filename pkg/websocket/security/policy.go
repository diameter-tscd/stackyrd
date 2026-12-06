package security

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ErrDowngradeNotAllowed is returned when a protocol or algorithm downgrade is
// requested but not permitted by policy.
var ErrDowngradeNotAllowed = errors.New("protocol or algorithm downgrade not allowed")

// ErrProviderNotAllowed is returned when a requested crypto provider is not in
// the policy's allowed set.
var ErrProviderNotAllowed = errors.New("crypto provider not allowed")

// DefaultAllowedProviders is the ordered list of providers the server will
// negotiate, most preferred first. PQC is feature-gated and not included by
// default.
var DefaultAllowedProviders = []string{AlgorithmEd25519}

// DefaultAllowedVersions are the protocol versions the server accepts.
var DefaultAllowedVersions = []int{ProtocolVersionSecure, ProtocolVersionLegacy}

// Policy governs algorithm and protocol version negotiation. It prevents
// insecure downgrades: unsupported providers and legacy versions (when
// disallowed) are rejected.
type Policy struct {
	// AllowedProviders are the crypto providers the server accepts.
	AllowedProviders []string
	// AllowedVersions are the protocol versions the server accepts.
	AllowedVersions []int
	// RequireSignature mandates that v2 messages carry a valid signature.
	RequireSignature bool
	// AllowLegacy permits v1 (unsigned, no security fields) messages.
	AllowLegacy bool
}

// DefaultPolicy returns a secure default policy: signed v2 messages required,
// legacy disabled, only the classical Ed25519 provider allowed.
func DefaultPolicy() Policy {
	return Policy{
		AllowedProviders:  DefaultAllowedProviders,
		AllowedVersions:   DefaultAllowedVersions,
		RequireSignature:  true,
		AllowLegacy:       false,
	}
}

// NegotiateProvider validates the client-requested provider against policy and
// returns it if allowed. Rejects unsupported or downgraded selections.
func (p Policy) NegotiateProvider(requested string) (string, error) {
	if requested == "" {
		requested = AlgorithmEd25519
	}
	if !slices.Contains(p.AllowedProviders, requested) {
		return "", fmt.Errorf("%w: %s", ErrProviderNotAllowed, requested)
	}
	return requested, nil
}

// IsVersionAllowed reports whether a protocol version is permitted by policy.
func (p Policy) IsVersionAllowed(v int) bool {
	return slices.Contains(p.AllowedVersions, v)
}

// RequireSecureVersion rejects v1 messages unless legacy is explicitly allowed.
func (p Policy) RequireSecureVersion(v int) error {
	if v == ProtocolVersionLegacy && !p.AllowLegacy {
		return fmt.Errorf("%w: legacy v1 -> secure v2", ErrDowngradeNotAllowed)
	}
	return nil
}

// SignatureRequired reports whether a signature is mandatory.
func (p Policy) SignatureRequired() bool { return p.RequireSignature }

// IsProviderSupported reports whether an algorithm identifier is recognized.
func IsProviderSupported(algo string) bool {
	switch strings.ToLower(algo) {
	case AlgorithmEd25519, AlgorithmHybridPQC:
		return true
	default:
		return false
	}
}
