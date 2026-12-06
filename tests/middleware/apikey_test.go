package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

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
