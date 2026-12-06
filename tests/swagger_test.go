package main_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"stackyrd/config"
	"stackyrd/internal/middleware"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"golang.org/x/crypto/bcrypt"
)

func TestSwaggerBasicAuth(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("s3cret"), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}

	handler := middleware.SwaggerWithConfig(middleware.SwaggerConfig{
		Enabled:   true,
		BasePath:  "/swagger",
		BasicAuth: config.SwaggerBasicAuth{PasswordHash: string(hash)},
	})

	e := echo.New()
	e.GET("/swagger/*", handler)

	cases := []struct {
		name       string
		user, pass string
		wantStatus int
	}{
		{name: "missing credentials", wantStatus: http.StatusUnauthorized},
		{name: "wrong password", user: "anyone", pass: "wrong", wantStatus: http.StatusUnauthorized},
		{name: "correct password", user: "anyone", pass: "s3cret", wantStatus: http.StatusOK},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/swagger/index.html", nil)
			if tc.user != "" || tc.pass != "" {
				req.SetBasicAuth(tc.user, tc.pass)
			}
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)

			assert.Equal(t, tc.wantStatus, rec.Code)
			if tc.wantStatus == http.StatusUnauthorized {
				assert.Contains(t, rec.Header().Get("WWW-Authenticate"), "Basic")
			}
		})
	}
}

func TestSwaggerBasicAuthChecksUsernameWhenSet(t *testing.T) {
	handler := middleware.SwaggerWithConfig(middleware.SwaggerConfig{
		Enabled:   true,
		BasePath:  "/swagger",
		BasicAuth: config.SwaggerBasicAuth{Username: "admin", Password: "s3cret"},
	})

	e := echo.New()
	e.GET("/swagger/*", handler)

	req := httptest.NewRequest(http.MethodGet, "/swagger/index.html", nil)
	req.SetBasicAuth("nobody", "s3cret")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)

	req = httptest.NewRequest(http.MethodGet, "/swagger/index.html", nil)
	req.SetBasicAuth("admin", "s3cret")
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
}
