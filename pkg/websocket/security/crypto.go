// Package security provides cryptographic, identity, transport, message,
// replay-protection, and policy abstractions for secure WebSocket
// server-agent communication.
package security

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"

	"golang.org/x/crypto/curve25519"
)

// Algorithm identifiers.
const (
	AlgorithmEd25519 = "ed25519"
	// AlgorithmHybridPQC is a feature-gated post-quantum-capable provider slot.
	// It is optional and disabled by default; no PQC primitives are hand-rolled.
	AlgorithmHybridPQC = "hybrid-ed25519-mlkem768"
)

// DefaultCryptoVersion is the version of the classical crypto suite.
const DefaultCryptoVersion uint = 1

// ErrUnsupportedAlgorithm is returned when a requested algorithm is not supported.
var ErrUnsupportedAlgorithm = errors.New("unsupported cryptographic algorithm")

// ErrInvalidSignature is returned when a signature verification fails.
var ErrInvalidSignature = errors.New("invalid signature")

// ErrInvalidKey is returned when a key is malformed or unsupported.
var ErrInvalidKey = errors.New("invalid key")

// CryptoProvider is the modular cryptographic abstraction. Signing and key
// encapsulation are intentionally separate so signature algorithms (Ed25519,
// ML-DSA) and KEM algorithms (X25519, ML-KEM) can evolve independently.
type CryptoProvider interface {
	// Algorithm returns the algorithm identifier (e.g. "ed25519").
	Algorithm() string
	// Version returns the crypto suite version.
	Version() uint
	// Sign produces a signature over payload.
	Sign(payload []byte) ([]byte, error)
	// Verify validates a signature over payload.
	Verify(payload []byte, signature []byte) error
	// Encapsulate produces a ciphertext and derived shared secret for a peer
	// public key. Used for session key establishment.
	Encapsulate(publicKey []byte) (ciphertext []byte, sharedSecret []byte, err error)
	// Decapsulate recovers the shared secret from a peer's ciphertext using the
	// local private key.
	Decapsulate(privateKey []byte, ciphertext []byte) (sharedSecret []byte, err error)
	// PublicKey returns the provider's public key material.
	PublicKey() []byte
}

// ClassicalProvider implements CryptoProvider using only the Go standard
// library: Ed25519 for signatures and X25519 for key encapsulation.
type ClassicalProvider struct {
	seed    []byte // 32-byte Ed25519 seed
	private ed25519.PrivateKey
	public  ed25519.PublicKey
	version uint
}

// NewClassicalProvider generates a fresh Ed25519/X25519 provider.
func NewClassicalProvider() (*ClassicalProvider, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate ed25519 key: %w", err)
	}
	seed := make([]byte, ed25519.SeedSize)
	copy(seed, priv.Seed())
	return &ClassicalProvider{
		seed:    seed,
		private: priv,
		public:  pub,
		version: DefaultCryptoVersion,
	}, nil
}

// NewClassicalProviderFromSeed builds a provider from a 32-byte Ed25519 seed.
func NewClassicalProviderFromSeed(seed []byte) (*ClassicalProvider, error) {
	if len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("%w: expected %d byte seed, got %d", ErrInvalidKey, ed25519.SeedSize, len(seed))
	}
	seedCopy := make([]byte, ed25519.SeedSize)
	copy(seedCopy, seed)
	priv := ed25519.NewKeyFromSeed(seedCopy)
	pub := priv.Public().(ed25519.PublicKey)
	return &ClassicalProvider{
		seed:    seedCopy,
		private: priv,
		public:  pub,
		version: DefaultCryptoVersion,
	}, nil
}

// Algorithm returns the algorithm identifier.
func (p *ClassicalProvider) Algorithm() string { return AlgorithmEd25519 }

// Version returns the crypto suite version.
func (p *ClassicalProvider) Version() uint { return p.version }

// PublicKey returns the Ed25519 public key bytes.
func (p *ClassicalProvider) PublicKey() []byte {
	pk := make([]byte, len(p.public))
	copy(pk, p.public)
	return pk
}

// Sign produces an Ed25519 signature over payload.
func (p *ClassicalProvider) Sign(payload []byte) ([]byte, error) {
	return ed25519.Sign(p.private, payload), nil
}

// Verify validates an Ed25519 signature over payload using the provider's public
// key.
func (p *ClassicalProvider) Verify(payload []byte, signature []byte) error {
	if !ed25519.Verify(p.public, payload, signature) {
		return ErrInvalidSignature
	}
	return nil
}

// Encapsulate performs an X25519 key agreement: generates an ephemeral key pair
// (ciphertext = ephemeral public key) and derives a shared secret with the peer
// public key.
func (p *ClassicalProvider) Encapsulate(publicKey []byte) ([]byte, []byte, error) {
	peer, err := decodeX25519Public(publicKey)
	if err != nil {
		return nil, nil, err
	}
	ephemeralPriv := make([]byte, 32)
	if _, err := rand.Read(ephemeralPriv); err != nil {
		return nil, nil, fmt.Errorf("generate ephemeral x25519 private: %w", err)
	}
	// Clamp the private scalar per X25519 requirements.
	ephemeralPriv[0] &= 248
	ephemeralPriv[31] &= 127
	ephemeralPriv[31] |= 64
	ephemeralPub, err := curve25519.X25519(ephemeralPriv, curve25519.Basepoint)
	if err != nil {
		return nil, nil, fmt.Errorf("compute ephemeral x25519 public: %w", err)
	}
	shared, err := curve25519.X25519(ephemeralPriv, peer)
	if err != nil {
		return nil, nil, fmt.Errorf("x25519 agree: %w", err)
	}
	return ephemeralPub, shared, nil
}

// Decapsulate recovers the shared secret from an ephemeral public key using the
// provider's Ed25519 seed clamped as an X25519 private scalar. This keeps
// encapsulation decoupled from the signature operation while remaining
// deterministic for a given provider instance.
func (p *ClassicalProvider) Decapsulate(_ []byte, ciphertext []byte) ([]byte, error) {
	ephemeralPub, err := decodeX25519Public(ciphertext)
	if err != nil {
		return nil, err
	}
	shared, err := curve25519.X25519(p.seed, ephemeralPub)
	if err != nil {
		return nil, fmt.Errorf("x25519 decapsulate: %w", err)
	}
	return shared, nil
}

// decodeX25519Public validates and returns a copy of a 32-byte X25519 public key.
func decodeX25519Public(key []byte) ([]byte, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("%w: x25519 public key must be 32 bytes, got %d", ErrInvalidKey, len(key))
	}
	out := make([]byte, 32)
	copy(out, key)
	return out, nil
}

// constantTimeCompare compares two byte slices in constant time.
func constantTimeCompare(a, b []byte) bool {
	return subtle.ConstantTimeCompare(a, b) == 1
}

// ensure ClassicalProvider satisfies CryptoProvider at compile time.
var _ CryptoProvider = (*ClassicalProvider)(nil)
