package middleware

import (
	"math/rand/v2"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/spf13/viper"
	"stackyrd/config"
	"stackyrd/pkg/logger"
)

type MiddlewareFactory func(cfg *config.Config, logger *logger.Logger) (echo.MiddlewareFunc, error)

type middlewareEntry struct {
	factory MiddlewareFactory
	order   int
}

type MiddlewareRegistry struct {
	mu      sync.RWMutex
	entries map[string]middlewareEntry
	enabled map[string]bool
}

var (
	globalMiddlewareRegistry *MiddlewareRegistry
	registryOnce             sync.Once
)

func GetGlobalMiddlewareRegistry() *MiddlewareRegistry {
	registryOnce.Do(func() {
		globalMiddlewareRegistry = &MiddlewareRegistry{
			entries: make(map[string]middlewareEntry),
			enabled: make(map[string]bool),
		}
	})
	return globalMiddlewareRegistry
}

func RegisterMiddleware(name string, factory MiddlewareFactory) {
	RegisterMiddlewareWithOrder(name, 0, factory)
}

// RegisterMiddlewareWithOrder registers a middleware with an explicit
// execution order. Lower order runs first. Middlewares sharing the same order
// are shuffled on boot, so a file that cares about relative position must use
// a distinct number.
func RegisterMiddlewareWithOrder(name string, order int, factory MiddlewareFactory) {
	GetGlobalMiddlewareRegistry().RegisterWithOrder(name, order, factory)
}

func (r *MiddlewareRegistry) Register(name string, factory MiddlewareFactory) {
	r.RegisterWithOrder(name, 0, factory)
}

func (r *MiddlewareRegistry) RegisterWithOrder(name string, order int, factory MiddlewareFactory) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries[name] = middlewareEntry{factory: factory, order: order}
	r.enabled[name] = true
}

func (r *MiddlewareRegistry) SetEnabled(name string, enabled bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.enabled[name] = enabled
}

func (r *MiddlewareRegistry) IsEnabled(name string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if enabled, exists := r.enabled[name]; exists {
		return enabled
	}
	return true
}

func (r *MiddlewareRegistry) GetNames() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.entries))
	for name := range r.entries {
		names = append(names, name)
	}
	return names
}

func (r *MiddlewareRegistry) ApplyConfig(cfg *config.Config) {
	if cfg.Middleware == nil {
		return
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	for name := range r.entries {
		r.enabled[name] = cfg.Middleware.IsEnabled(name)
	}
}

func (r *MiddlewareRegistry) AutoDiscoverMiddlewares(cfg *config.Config, logger *logger.Logger) []echo.MiddlewareFunc {
	type item struct {
		name    string
		order   int
		factory MiddlewareFactory
	}

	var items []item
	r.mu.RLock()
	for name, entry := range r.entries {
		// Read the enabled flag directly instead of calling IsEnabled (which
		// re-acquires RLock and would self-deadlock once a writer is pending).
		if r.enabled[name] {
			items = append(items, item{name: name, order: entry.order, factory: entry.factory})
		} else {
			logger.Debug("Middleware disabled via config", "middleware", name)
		}
	}
	r.mu.RUnlock()

	sort.SliceStable(items, func(i, j int) bool { return items[i].order < items[j].order })

	// Same order = no defined relative position: shuffle that group on every
	// boot so callers never accidentally depend on map iteration order.
	for i := 0; i < len(items); {
		j := i + 1
		for j < len(items) && items[j].order == items[i].order {
			j++
		}
		if j-i > 1 {
			rand.Shuffle(j-i, func(a, b int) {
				items[i+a], items[i+b] = items[i+b], items[i+a]
			})
		}
		i = j
	}

	var middlewares []echo.MiddlewareFunc
	for _, it := range items {
		logger.Debug("Creating middleware", "name", it.name, "order", it.order)
		mw, err := it.factory(cfg, logger)
		if err != nil {
			logger.Error("Failed to create middleware", err, "name", it.name)
			continue
		}
		if mw != nil {
			middlewares = append(middlewares, mw)
			logger.Info("Auto-registered middleware", "middleware", it.name, "order", it.order)
		}
	}

	return middlewares
}

func init() {
	RegisterMiddlewareWithOrder("request_id", 20, func(cfg *config.Config, logger *logger.Logger) (echo.MiddlewareFunc, error) {
		return RequestID(), nil
	})

	RegisterMiddlewareWithOrder("logger", 30, func(cfg *config.Config, logger *logger.Logger) (echo.MiddlewareFunc, error) {
		return Logger(logger), nil
	})

	RegisterMiddlewareWithOrder("permission_check", 80, func(cfg *config.Config, logger *logger.Logger) (echo.MiddlewareFunc, error) {
		blockedMethods := viper.GetStringSlice("middleware.permission_check.blocked_methods")
		blockedPaths := viper.GetStringSlice("middleware.permission_check.blocked_paths")
		if len(blockedMethods) == 0 {
			blockedMethods = []string{http.MethodDelete}
		}
		logger.Debug("PermissionCheck configured", "blocked_methods", blockedMethods, "blocked_paths", blockedPaths)
		return PermissionCheckWithConfig(logger, blockedMethods, blockedPaths), nil
	})
}

var reqIDPool = sync.Pool{
	New: func() any { return &strings.Builder{} },
}

func RequestID() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			requestID := c.Request().Header.Get("X-Request-ID")
			// Only honor well-formed client-supplied IDs; anything else gets a
			// fresh server-generated ID so headers/logs can't be poisoned.
			if requestID != "" && !validRequestID(requestID) {
				requestID = ""
			}
			if requestID == "" {
				b := reqIDPool.Get().(*strings.Builder)
				b.Reset()
				b.WriteString("req-")
				b.WriteString(strconv.FormatInt(time.Now().UnixNano(), 10))
				// Builder.String() shares b.buf; cloning before Put prevents a
				// concurrent request reusing the builder from mutating this ID.
				requestID = strings.Clone(b.String())
				reqIDPool.Put(b)
			}
			c.Set("X-Request-ID", requestID)
			c.Response().Header().Set("X-Request-ID", requestID)
			return next(c)
		}
	}
}

// validRequestID restricts client-supplied request IDs to a safe charset and
// length, preventing header injection and unbounded log entries.
func validRequestID(s string) bool {
	if len(s) == 0 || len(s) > 128 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z') && !(r >= 'A' && r <= 'Z') && !(r >= '0' && r <= '9') && r != '-' && r != '_' && r != '.' {
			return false
		}
	}
	return true
}

func Logger(l *logger.Logger) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			start := time.Now()
			ll := l.WithContext(c.Request().Context())

			err := next(c)

			latency := time.Since(start)
			status := c.Response().Status
			method := c.Request().Method
			path := c.Request().URL.Path
			requestID, _ := c.Get("X-Request-ID").(string)
			if requestID == "" {
				requestID = c.Response().Header().Get("X-Request-ID")
			}
			correlationID := c.Request().Header.Get("X-Correlation-ID")
			if correlationID == "" {
				correlationID = requestID
			}

			fields := []any{
				"request_id", requestID,
				"correlation_id", correlationID,
				"status", status,
				"method", method,
				"path", path,
				"latency", latency.String(),
			}

			if status >= 500 {
				ll.Error("request failed", nil, fields...)
			} else if status >= 400 {
				ll.Warn("request", fields...)
			} else {
				ll.Info("request", fields...)
			}

			return err
		}
	}
}

func PermissionCheck(l *logger.Logger) echo.MiddlewareFunc {
	return PermissionCheckWithConfig(l, []string{http.MethodDelete}, nil)
}

func PermissionCheckWithConfig(l *logger.Logger, blockedMethods []string, blockedPaths []string) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			method := c.Request().Method
			path := c.Request().URL.Path

			for _, m := range blockedMethods {
				if method != m {
					continue
				}

				if len(blockedPaths) == 0 {
					l.Warn("Blocked request due to permission policy", "method", method, "path", path, "ip", c.RealIP())
					return c.JSON(http.StatusForbidden, map[string]string{
						"error": "Permission Denied: " + method + " actions are restricted.",
					})
				}

				for _, p := range blockedPaths {
					if matchPath(path, p) {
						l.Warn("Blocked request due to permission policy", "method", method, "path", path, "ip", c.RealIP())
						return c.JSON(http.StatusForbidden, map[string]string{
							"error": "Permission Denied: " + method + " on " + p + " is restricted.",
						})
					}
				}
			}

			return next(c)
		}
	}
}

func matchPath(path, pattern string) bool {
	if pattern == "" || pattern == "*" {
		return true
	}
	if prefix, ok := strings.CutSuffix(pattern, "*"); ok {
		return len(path) >= len(prefix) && path[:len(prefix)] == prefix
	}
	return path == pattern
}
