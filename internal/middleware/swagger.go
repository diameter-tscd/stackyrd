package middleware

import (
	"strings"

	"stackyrd/config"
	"stackyrd/pkg/logger"
	"stackyrd/pkg/response"

	echoSwagger "github.com/swaggo/echo-swagger"

	"github.com/labstack/echo/v4"
	_ "stackyrd/docs"
)

func init() {
	RegisterMiddlewareWithOrder("swagger", 120, func(cfg *config.Config, logger *logger.Logger) (echo.MiddlewareFunc, error) {
		return nil, nil
	})
}

type SwaggerConfig struct {
	Enabled   bool
	BasePath  string
	BasicAuth config.SwaggerBasicAuth
}

var defaultSwaggerConfig = SwaggerConfig{
	Enabled:   true,
	BasePath:  "/swagger",
	BasicAuth: config.SwaggerBasicAuth{},
}

// basicAuth wraps a handler so it only proceeds when the Authorization header
// carries valid HTTP Basic credentials. An empty username disables auth.
func basicAuth(next echo.HandlerFunc, username, password string) echo.HandlerFunc {
	if username == "" {
		return next
	}
	return func(c echo.Context) error {
		auth := c.Request().Header.Get("Authorization")
		if auth == "" {
			return response.Unauthorized(c, "Invalid or missing swagger credentials")
		}
		if !strings.HasPrefix(auth, "Basic ") {
			return response.Unauthorized(c, "Invalid or missing swagger credentials")
		}
		provided := auth[6:]
		if provided != username+":"+password {
			return response.Unauthorized(c, "Invalid or missing swagger credentials")
		}
		return next(c)
	}
}

func Swagger() echo.HandlerFunc {
	return SwaggerWithConfig(defaultSwaggerConfig)
}

func SwaggerWithConfig(config SwaggerConfig) echo.HandlerFunc {
	if !config.Enabled {
		return func(c echo.Context) error {
			return nil
		}
	}

	handler := echoSwagger.WrapHandler
	if config.BasicAuth.Username != "" {
		handler = basicAuth(handler, config.BasicAuth.Username, config.BasicAuth.Password)
	}
	return handler
}

func RegisterSwaggerRoutes(e *echo.Echo, config SwaggerConfig) {
	if !config.Enabled {
		return
	}

	handler := SwaggerWithConfig(config)
	e.GET(config.BasePath+"/*", handler)
	e.GET(config.BasePath, func(c echo.Context) error {
		return c.Redirect(301, config.BasePath+"/index.html")
	})
}
