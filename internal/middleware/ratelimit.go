package middleware

import (
	"hash/fnv"
	"net/http"
	"strings"
	"sync"
	"time"

	"stackyrd/config"
	"stackyrd/pkg/logger"
	"stackyrd/pkg/response"

	"github.com/labstack/echo/v4"
)

func init() {
	RegisterMiddlewareWithOrder("ratelimit", 60, func(cfg *config.Config, logger *logger.Logger) (echo.MiddlewareFunc, error) {
		mcpEndpoint := cfg.MCP.Endpoint
		if mcpEndpoint == "" {
			mcpEndpoint = "/mcp"
		}
		logger.Info("Rate limit using in-memory backend")
		base := RateLimit()
		return func(next echo.HandlerFunc) echo.HandlerFunc {
			rlHandler := base(next)
			return func(c echo.Context) error {
				if strings.HasPrefix(c.Request().URL.Path, mcpEndpoint) {
					return next(c)
				}
				return rlHandler(c)
			}
		}, nil
	})
}

type shard struct {
	mu       sync.RWMutex
	visitors map[string]*visitor
}

type RateLimiter struct {
	shards [16]shard
	rate   int
	window time.Duration
}

type visitor struct {
	count    int
	lastSeen time.Time
}

func (rl *RateLimiter) shardFor(key string) *shard {
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	return &rl.shards[h.Sum32()%16]
}

var (
	rateLimiters    []*RateLimiter
	rateLimitersMu  sync.Mutex
	rateCleanupOnce sync.Once
)

func startRateLimitCleanup() {
	rateCleanupOnce.Do(func() {
		go func() {
			ticker := time.NewTicker(time.Minute)
			defer ticker.Stop()
			for range ticker.C {
				rateLimitersMu.Lock()
				for _, rl := range rateLimiters {
					rl.cleanup()
				}
				rateLimitersMu.Unlock()
			}
		}()
	})
}

func NewRateLimiter(rate int, window time.Duration) *RateLimiter {
	rl := &RateLimiter{
		rate:   rate,
		window: window,
	}
	for i := range rl.shards {
		rl.shards[i].visitors = make(map[string]*visitor)
	}

	rateLimitersMu.Lock()
	rateLimiters = append(rateLimiters, rl)
	rateLimitersMu.Unlock()
	startRateLimitCleanup()

	return rl
}

func (rl *RateLimiter) cleanup() {
	now := time.Now()
	for i := range rl.shards {
		sh := &rl.shards[i]
		sh.mu.RLock()
		expired := make([]string, 0, len(sh.visitors)>>4)
		for ip, v := range sh.visitors {
			if now.Sub(v.lastSeen) > rl.window {
				expired = append(expired, ip)
			}
		}
		sh.mu.RUnlock()
		if len(expired) > 0 {
			sh.mu.Lock()
			for _, ip := range expired {
				delete(sh.visitors, ip)
			}
			sh.mu.Unlock()
		}
	}
}

func (rl *RateLimiter) isAllowed(ip string) bool {
	sh := rl.shardFor(ip)
	sh.mu.Lock()
	defer sh.mu.Unlock()

	now := time.Now()
	v, exists := sh.visitors[ip]
	if exists && now.Sub(v.lastSeen) <= rl.window {
		if v.count >= rl.rate {
			return false
		}
		v.count++
		v.lastSeen = now
		return true
	}

	sh.visitors[ip] = &visitor{count: 1, lastSeen: now}
	return true
}

func RateLimit() echo.MiddlewareFunc {
	return RateLimitWithConfig(60, time.Minute)
}

func RateLimitWithConfig(rate int, window time.Duration) echo.MiddlewareFunc {
	limiter := NewRateLimiter(rate, window)

	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			ip := c.RealIP()

			if !limiter.isAllowed(ip) {
				return response.Error(c, http.StatusTooManyRequests, "RATE_LIMIT_EXCEEDED", "Rate limit exceeded. Please try again later.", map[string]any{
					"retry_after": time.Now().Add(window).Unix(),
				})
			}

			return next(c)
		}
	}
}

func RateLimitPerUser(rate int, window time.Duration) echo.MiddlewareFunc {
	limiter := NewRateLimiter(rate, window)

	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			userID, ok := c.Get("user_id").(string)
			if !ok || userID == "" {
				return next(c)
			}

			if !limiter.isAllowed(userID) {
				return response.Error(c, http.StatusTooManyRequests, "RATE_LIMIT_EXCEEDED", "Rate limit exceeded. Please try again later.", map[string]any{
					"retry_after": time.Now().Add(window).Unix(),
				})
			}

			return next(c)
		}
	}
}
