package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"stackyrd/config"
	"stackyrd/internal/middleware"

	"github.com/labstack/echo/v4"
)

func TestAPIKeyAuth(t *testing.T) {
	e := echo.New()
	e.Use(middleware.APIKeyAuth("secret-key", "/health"))
	e.GET("/x", func(c echo.Context) error { return c.String(http.StatusOK, "ok") })
	e.GET("/health", func(c echo.Context) error { return c.String(http.StatusOK, "ok") })
	e.OPTIONS("/x", func(c echo.Context) error { return c.NoContent(http.StatusNoContent) })

	cases := []struct {
		name       string
		method     string
		path       string
		auth       string
		apiKey     string
		wantStatus int
	}{
		{name: "missing key", method: http.MethodGet, path: "/x", wantStatus: http.StatusUnauthorized},
		{name: "wrong key", method: http.MethodGet, path: "/x", auth: "Bearer nope", wantStatus: http.StatusUnauthorized},
		{name: "bearer key", method: http.MethodGet, path: "/x", auth: "Bearer secret-key", wantStatus: http.StatusOK},
		{name: "lowercase bearer", method: http.MethodGet, path: "/x", auth: "bearer secret-key", wantStatus: http.StatusOK},
		{name: "x-api-key", method: http.MethodGet, path: "/x", apiKey: "secret-key", wantStatus: http.StatusOK},
		{name: "exempt health", method: http.MethodGet, path: "/health", wantStatus: http.StatusOK},
		{name: "cors preflight", method: http.MethodOptions, path: "/x", wantStatus: http.StatusNoContent},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			if tc.auth != "" {
				req.Header.Set("Authorization", tc.auth)
			}
			if tc.apiKey != "" {
				req.Header.Set("X-Api-Key", tc.apiKey)
			}
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tc.wantStatus)
			}
		})
	}
}

func TestAPIKeyAuthExemptsSwaggerWhenEnabled(t *testing.T) {
	entry, ok := middleware.GetGlobalMiddlewareRegistry().Entries["apikey"]
	if !ok {
		t.Fatal("apikey middleware not registered")
	}

	cases := []struct {
		name       string
		swagger    config.SwaggerConfig
		path       string
		wantStatus int
	}{
		{name: "enabled index", swagger: config.SwaggerConfig{Enabled: true, BasePath: "/swagger"}, path: "/swagger/index.html", wantStatus: http.StatusOK},
		{name: "enabled doc", swagger: config.SwaggerConfig{Enabled: true, BasePath: "/swagger"}, path: "/swagger/doc.json", wantStatus: http.StatusOK},
		{name: "disabled blocked", swagger: config.SwaggerConfig{Enabled: false, BasePath: "/swagger"}, path: "/swagger/index.html", wantStatus: http.StatusUnauthorized},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{
				Auth:    config.AuthConfig{Type: "apikey", Secret: "secret-key"},
				Swagger: tc.swagger,
			}
			mw, err := entry.Factory(cfg, nil)
			if err != nil {
				t.Fatalf("factory: %v", err)
			}

			e := echo.New()
			e.Use(mw)
			e.GET("/swagger/*", func(c echo.Context) error { return c.String(http.StatusOK, "ok") })

			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tc.wantStatus)
			}
		})
	}
}

func TestAPIKeyAuthFailsClosedWithoutSecret(t *testing.T) {
	e := echo.New()
	e.Use(middleware.APIKeyAuth(""))
	e.GET("/x", func(c echo.Context) error { return c.String(http.StatusOK, "ok") })

	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusServiceUnavailable)
	}
}
