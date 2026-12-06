package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"stackyrd/config"
	"stackyrd/internal/middleware"
	"stackyrd/pkg/logger"

	"github.com/labstack/echo/v4"
)

func TestMiddlewareOrdering(t *testing.T) {
	registry := &middleware.MiddlewareRegistry{
		Entries: make(map[string]middleware.MiddlewareEntry),
		Enabled: make(map[string]bool),
	}

	var order []string
	register := func(name string, n int) {
		registry.RegisterWithOrder(name, n, func(_ *config.Config, _ *logger.Logger) (echo.MiddlewareFunc, error) {
			return func(next echo.HandlerFunc) echo.HandlerFunc {
				return func(c echo.Context) error {
					order = append(order, name)
					return next(c)
				}
			}, nil
		})
	}

	register("third", 30)
	register("first", 10)
	register("second", 20)

	l := logger.NewQuiet(false, nil)
	mws := registry.AutoDiscoverMiddlewares(&config.Config{}, l)
	if len(mws) != 3 {
		t.Fatalf("got %d middlewares, want 3", len(mws))
	}

	e := echo.New()
	e.Use(mws...)
	e.GET("/", func(c echo.Context) error { return c.NoContent(http.StatusOK) })
	e.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))

	if got := strings.Join(order, ","); got != "first,second,third" {
		t.Fatalf("execution order = %q, want first,second,third", got)
	}
}

func TestMiddlewareEqualOrderIsRandomized(t *testing.T) {
	var order []string
	newRegistry := func() *middleware.MiddlewareRegistry {
		r := &middleware.MiddlewareRegistry{
			Entries: make(map[string]middleware.MiddlewareEntry),
			Enabled: make(map[string]bool),
		}
		for _, name := range []string{"alpha", "beta"} {
			name := name
			r.RegisterWithOrder(name, 50, func(_ *config.Config, _ *logger.Logger) (echo.MiddlewareFunc, error) {
				return func(next echo.HandlerFunc) echo.HandlerFunc {
					return func(c echo.Context) error {
						order = append(order, name)
						return next(c)
					}
				}, nil
			})
		}
		return r
	}

	seen := make(map[string]bool)
	for i := 0; i < 50; i++ {
		order = order[:0]
		e := echo.New()
		e.Use(newRegistry().AutoDiscoverMiddlewares(&config.Config{}, logger.NewQuiet(false, nil))...)
		e.GET("/", func(c echo.Context) error { return c.NoContent(http.StatusOK) })
		e.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
		seen[strings.Join(order, ",")] = true
	}

	if len(seen) != 2 {
		t.Fatalf("same-order middlewares were not shuffled: %v", seen)
	}
}
