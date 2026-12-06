package middleware

import (
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"strings"

	"stackyrd/config"
	"stackyrd/pkg/logger"
	"stackyrd/pkg/response"

	"github.com/labstack/echo/v4"
)

func init() {
	RegisterMiddlewareWithOrder("apikey", 70, func(cfg *config.Config, log *logger.Logger) (echo.MiddlewareFunc, error) {
		if cfg.Auth.Type != "apikey" {
			return nil, nil
		}

		exempt := []string{"/health", "/livez", "/readyz"}
		if endpoint := strings.TrimSpace(cfg.MCP.Endpoint); endpoint != "" && endpoint != "/" {
			exempt = append(exempt, endpoint)
		}
		if cfg.Swagger.Enabled {
			if base := strings.TrimSpace(cfg.Swagger.BasePath); base != "" && base != "/" {
				exempt = append(exempt, base)
			}
		}
		return APIKeyAuth(cfg.Auth.Secret, exempt...), nil
	})
}

// APIKeyAuth enforces auth.type=apikey. A missing secret fails closed: every
// non-exempt request is rejected instead of silently disabling authentication.
func APIKeyAuth(secret string, exemptPaths ...string) echo.MiddlewareFunc {
	expected := sha256.Sum256([]byte(secret))
	exempt := make(map[string]struct{}, len(exemptPaths))
	for _, p := range exemptPaths {
		p = strings.TrimSpace(p)
		if p != "" {
			exempt[p] = struct{}{}
		}
	}

	isExempt := func(path string) bool {
		for p := range exempt {
			if path == p || strings.HasPrefix(path, p+"/") {
				return true
			}
		}
		return false
	}

	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			// CORS preflight requests never carry credentials.
			if c.Request().Method == http.MethodOptions {
				return next(c)
			}
			if isExempt(c.Request().URL.Path) {
				return next(c)
			}
			if len(secret) == 0 {
				return response.Error(c, http.StatusServiceUnavailable, "AUTH_MISCONFIGURED", "API key authentication is enabled but auth.secret is empty", nil)
			}

			provided := extractAPIKey(c)
			providedHash := sha256.Sum256([]byte(provided))
			if provided == "" || subtle.ConstantTimeCompare(providedHash[:], expected[:]) != 1 {
				c.Response().Header().Set("WWW-Authenticate", `Bearer realm="stackyrd"`)
				return response.Unauthorized(c, "Invalid or missing API key")
			}
			return next(c)
		}
	}
}

func extractAPIKey(c echo.Context) string {
	if auth := strings.TrimSpace(c.Request().Header.Get("Authorization")); auth != "" {
		if key, ok := cutBearer(auth); ok {
			return key
		}
	}
	return strings.TrimSpace(c.Request().Header.Get("X-Api-Key"))
}

// cutBearer accepts any casing of the Bearer scheme (RFC 7235 schemes are
// case-insensitive).
func cutBearer(auth string) (string, bool) {
	const scheme = "bearer "
	if len(auth) < len(scheme) || !strings.EqualFold(auth[:len(scheme)], scheme) {
		return "", false
	}
	return strings.TrimSpace(auth[len(scheme):]), true
}
