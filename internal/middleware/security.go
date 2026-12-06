package middleware

import (
	"fmt"
	"strings"

	"stackyrd/config"
	"stackyrd/pkg/logger"

	"github.com/labstack/echo/v4"
)

func init() {
	RegisterMiddlewareWithOrder("security", 50, func(cfg *config.Config, logger *logger.Logger) (echo.MiddlewareFunc, error) {
		sc := defaultSecurityConfig
		if cfg.Swagger.Enabled {
			sc.SwaggerBasePath = strings.TrimSpace(cfg.Swagger.BasePath)
		}
		return SecurityWithConfig(sc), nil
	})
}

type SecurityConfig struct {
	ContentSecurityPolicy         string
	XContentTypeOptions           string
	XFrameOptions                 string
	XXSSProtection                string
	ReferrerPolicy                string
	PermissionsPolicy             string
	StrictTransportSecurity       string
	StrictTransportSecurityMaxAge int
	// SwaggerBasePath, when non-empty, relaxes the CSP for paths under it so
	// Swagger UI's inline <style>/<script> blocks are allowed.
	SwaggerBasePath string
}

// swaggerCSP allows the inline styles and scripts that Swagger UI's index.html
// ships with, scoped only to the Swagger base path.
const swaggerCSP = "default-src 'self'; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self' webpack:"

func pathUnder(path, base string) bool {
	return path == base || strings.HasPrefix(path, base+"/")
}

var defaultSecurityConfig = SecurityConfig{
	ContentSecurityPolicy:         "default-src 'self'",
	XContentTypeOptions:           "nosniff",
	XFrameOptions:                 "DENY",
	XXSSProtection:                "1; mode=block",
	ReferrerPolicy:                "strict-origin-when-cross-origin",
	PermissionsPolicy:             "camera=(), microphone=(), geolocation=()",
	StrictTransportSecurity:       "max-age=%d; includeSubDomains",
	StrictTransportSecurityMaxAge: 31536000,
}

func Security() echo.MiddlewareFunc {
	return SecurityWithConfig(defaultSecurityConfig)
}

func SecurityWithConfig(config SecurityConfig) echo.MiddlewareFunc {
	// Precompute HSTS header once at init; the value is immutable per config.
	if config.StrictTransportSecurity != "" && strings.Contains(config.StrictTransportSecurity, "%d") {
		config.StrictTransportSecurity = fmt.Sprintf(config.StrictTransportSecurity, config.StrictTransportSecurityMaxAge)
	}

	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			csp := config.ContentSecurityPolicy
			if config.SwaggerBasePath != "" && pathUnder(c.Request().URL.Path, config.SwaggerBasePath) {
				csp = swaggerCSP
			}
			c.Response().Header().Set("Content-Security-Policy", csp)
			c.Response().Header().Set("X-Content-Type-Options", config.XContentTypeOptions)
			c.Response().Header().Set("X-Frame-Options", config.XFrameOptions)
			c.Response().Header().Set("X-XSS-Protection", config.XXSSProtection)
			c.Response().Header().Set("Referrer-Policy", config.ReferrerPolicy)
			c.Response().Header().Set("Permissions-Policy", config.PermissionsPolicy)
			if config.StrictTransportSecurity != "" {
				c.Response().Header().Set("Strict-Transport-Security", config.StrictTransportSecurity)
			}

			return next(c)
		}
	}
}

func SecurityPermissive() echo.MiddlewareFunc {
	return SecurityWithConfig(SecurityConfig{
		ContentSecurityPolicy:         "default-src 'self' 'unsafe-inline' 'unsafe-eval'",
		XContentTypeOptions:           "nosniff",
		XFrameOptions:                 "SAMEORIGIN",
		XXSSProtection:                "0",
		ReferrerPolicy:                "no-referrer",
		PermissionsPolicy:             "",
		StrictTransportSecurity:       "",
		StrictTransportSecurityMaxAge: 0,
	})
}
