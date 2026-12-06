package security

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"stackyrd/config"
)

// ErrMTLSConfig is returned when mTLS certificate files cannot be loaded.
var ErrMTLSConfig = errors.New("mTLS configuration error")

// ErrNoClientIdentity is returned when no client identity can be determined.
var ErrNoClientIdentity = errors.New("no client identity")

// BuildTLSConfig constructs a TLS 1.3 server config with modern cipher suites.
// When mtls.enabled is true, it loads the server cert/key and client CA pool
// and requires and verifies client certificates.
func BuildTLSConfig(cfg config.WebsocketConfig) (*tls.Config, error) {
	tlsConfig := &tls.Config{
		MinVersion:               tls.VersionTLS13,
		CurvePreferences:         []tls.CurveID{tls.X25519, tls.CurveP256},
		PreferServerCipherSuites: true,
	}
	tlsConfig.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) {
		return tlsConfig, nil
	}

	if cfg.MTLS.Enabled {
		cert, err := tls.LoadX509KeyPair(cfg.MTLS.CertFile, cfg.MTLS.KeyFile)
		if err != nil {
			return nil, fmt.Errorf("%w: load server cert/key: %v", ErrMTLSConfig, err)
		}
		tlsConfig.Certificates = []tls.Certificate{cert}

		caPool := x509.NewCertPool()
		caPEM, err := os.ReadFile(cfg.MTLS.ClientCAFile)
		if err != nil {
			return nil, fmt.Errorf("%w: read client CA %s: %v", ErrMTLSConfig, cfg.MTLS.ClientCAFile, err)
		}
		if !caPool.AppendCertsFromPEM(caPEM) {
			return nil, fmt.Errorf("%w: failed to parse client CA pool from %s", ErrMTLSConfig, cfg.MTLS.ClientCAFile)
		}
		tlsConfig.ClientCAs = caPool
		tlsConfig.ClientAuth = tls.RequireAndVerifyClientCert
	}

	return tlsConfig, nil
}

// LoadTLSCertPEM loads and parses a PEM certificate from a file path, returning
// the first certificate block. Used to validate client cert expiry at reload.
func LoadTLSCertPEM(path string) (*x509.Certificate, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read cert %s: %w", path, err)
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, fmt.Errorf("no PEM block found in %s", path)
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse cert %s: %w", path, err)
	}
	return cert, nil
}

// ClientCertIdentity extracts the authenticated client identity from the
// request. It supports two mutually exclusive modes:
//   - app-level mTLS: the TLS handshake already verified the client cert;
//     the identity is taken from the certificate Subject.
//   - proxy mode: mTLS is terminated by a trusted reverse proxy which forwards
//     the client certificate in CertHeader and the subject in IdentityHeader.
//     Stackyrd validates the headers originate from the proxy (caller must
//     ensure the proxy is trusted / requests are not directly reachable).
func ClientCertIdentity(r *http.Request, cfg config.WebsocketConfig) (string, bool) {
	if cfg.Proxy.Enabled {
		certHeader := cfg.Proxy.CertHeader
		if certHeader == "" {
			certHeader = "X-SSL-Client-Cert"
		}
		identityHeader := cfg.Proxy.IdentityHeader
		if identityHeader == "" {
			identityHeader = "X-SSL-Client-Subject"
		}
		if certPEM := r.Header.Get(certHeader); certPEM != "" {
			block, _ := pem.Decode([]byte(certPEM))
			if block != nil {
				if cert, err := x509.ParseCertificate(block.Bytes); err == nil {
					return cert.Subject.String(), true
				}
			}
		}
		if subject := r.Header.Get(identityHeader); subject != "" {
			return subject, true
		}
		return "", false
	}

	// App-level mTLS: TLS terminated here; client cert already verified.
	if tlsState := r.TLS; tlsState != nil {
		if len(tlsState.PeerCertificates) > 0 {
			return tlsState.PeerCertificates[0].Subject.String(), true
		}
	}
	return "", false
}

// ValidateCertExpiry checks that a certificate is not expired and is currently
// valid. Returns an error if the cert is not yet valid or has expired.
func ValidateCertExpiry(cert *x509.Certificate) error {
	now := time.Now()
	if now.Before(cert.NotBefore) {
		return fmt.Errorf("certificate not yet valid (notBefore=%s)", cert.NotBefore)
	}
	if now.After(cert.NotAfter) {
		return fmt.Errorf("certificate expired (notAfter=%s)", cert.NotAfter)
	}
	return nil
}

// normalizeSubject trims whitespace and lowercases the subject for comparison.
func normalizeSubject(s string) string {
	return strings.TrimSpace(strings.ToLower(s))
}
