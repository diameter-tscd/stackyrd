package middleware

import (
	"net/http"
	"strconv"
	"strings"

	"stackyrd/config"
	"stackyrd/pkg/logger"

	"github.com/labstack/echo/v4"
)

func init() {
	RegisterMiddlewareWithOrder("cors", 40, func(cfg *config.Config, logger *logger.Logger) (echo.MiddlewareFunc, error) {
		mcpEndpoint := cfg.MCP.Endpoint
		if mcpEndpoint == "" {
			mcpEndpoint = "/mcp"
		}
		base := CORSAllowAll()
		return func(next echo.HandlerFunc) echo.HandlerFunc {
			corsHandler := base(next)
			return func(c echo.Context) error {
				if strings.HasPrefix(c.Request().URL.Path, mcpEndpoint) {
					return next(c)
				}
				return corsHandler(c)
			}
		}, nil
	})
}

type CORSConfig struct {
	AllowOrigins     []string
	AllowMethods     []string
	AllowHeaders     []string
	AllowCredentials bool
	MaxAge           int
}

var defaultCORSConfig = CORSConfig{
	AllowOrigins:     []string{"*"},
	AllowMethods:     []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
	AllowHeaders:     []string{"Origin", "Content-Type", "Accept", "Authorization", "X-Request-ID"},
	AllowCredentials: false,
	MaxAge:           86400,
}

func CORSAllowAll() echo.MiddlewareFunc {
	return CORS(defaultCORSConfig)
}

func CORSWithConfig(allowOrigins []string) echo.MiddlewareFunc {
	config := defaultCORSConfig
	config.AllowOrigins = allowOrigins
	return CORS(config)
}

func originAllowed(allowOrigins []string, origin string) bool {
	for _, o := range allowOrigins {
		if o == "*" || o == origin || matchSubdomain(o, origin) {
			return true
		}
	}
	return false
}

func hasWildcard(allowOrigins []string) bool {
	for _, o := range allowOrigins {
		if o == "*" {
			return true
		}
	}
	return false
}

func CORS(config CORSConfig) echo.MiddlewareFunc {
	allowMethods := strings.Join(config.AllowMethods, ", ")
	allowHeaders := strings.Join(config.AllowHeaders, ", ")
	hasWild := hasWildcard(config.AllowOrigins)
	maxAge := ""
	if config.MaxAge > 0 {
		maxAge = strconv.Itoa(config.MaxAge)
	}
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			origin := c.Request().Header.Get("Origin")

			if !originAllowed(config.AllowOrigins, origin) {
				return next(c)
			}

			if config.AllowCredentials {
				if origin == "" || hasWild {
					return next(c)
				}
				c.Response().Header().Set("Access-Control-Allow-Origin", origin)
				c.Response().Header().Set("Vary", "Origin")
				c.Response().Header().Set("Access-Control-Allow-Credentials", "true")
			} else if hasWild {
				c.Response().Header().Set("Access-Control-Allow-Origin", "*")
			} else if origin != "" {
				c.Response().Header().Set("Access-Control-Allow-Origin", origin)
				c.Response().Header().Set("Vary", "Origin")
			}

			c.Response().Header().Set("Access-Control-Allow-Methods", allowMethods)
			c.Response().Header().Set("Access-Control-Allow-Headers", allowHeaders)

			if maxAge != "" {
				c.Response().Header().Set("Access-Control-Max-Age", maxAge)
			}

			if c.Request().Method == "OPTIONS" {
				return c.NoContent(http.StatusNoContent)
			}

			return next(c)
		}
	}
}

func matchSubdomain(pattern, origin string) bool {
	idx := strings.Index(pattern, "*.")
	if idx < 0 {
		return false
	}
	suffix := pattern[idx+1:]
	return strings.HasSuffix(origin, suffix)
}
