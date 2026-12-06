package middleware

import (
	"crypto/subtle"

	"stackyrd/config"
	"stackyrd/pkg/logger"
	"stackyrd/pkg/response"

	echoSwagger "github.com/swaggo/echo-swagger"
	"golang.org/x/crypto/bcrypt"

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
// carries valid HTTP Basic credentials. passwordHash is an htpasswd-style
// bcrypt hash that takes precedence over the plaintext password. A 401 carries
// WWW-Authenticate so the browser shows its native login prompt.
func basicAuth(next echo.HandlerFunc, username, password, passwordHash string) echo.HandlerFunc {
	if username == "" && password == "" && passwordHash == "" {
		return next
	}
	return func(c echo.Context) error {
		user, pass, ok := c.Request().BasicAuth()
		if !ok {
			return swaggerUnauthorized(c)
		}
		if username != "" && subtle.ConstantTimeCompare([]byte(user), []byte(username)) != 1 {
			return swaggerUnauthorized(c)
		}

		valid := false
		if passwordHash != "" {
			valid = bcrypt.CompareHashAndPassword([]byte(passwordHash), []byte(pass)) == nil
		} else {
			valid = subtle.ConstantTimeCompare([]byte(pass), []byte(password)) == 1
		}
		if !valid {
			return swaggerUnauthorized(c)
		}
		return next(c)
	}
}

func swaggerUnauthorized(c echo.Context) error {
	c.Response().Header().Set("WWW-Authenticate", `Basic realm="Swagger", charset="UTF-8"`)
	return response.Unauthorized(c, "Invalid or missing swagger credentials")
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
	if config.BasicAuth.Username != "" || config.BasicAuth.Password != "" || config.BasicAuth.PasswordHash != "" {
		handler = basicAuth(handler, config.BasicAuth.Username, config.BasicAuth.Password, config.BasicAuth.PasswordHash)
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
