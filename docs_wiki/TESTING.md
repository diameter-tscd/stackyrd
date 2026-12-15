# Testing

Use `testify/assert` + `httptest` + `echo.New()` (test mode) directly.

```go
e := echo.New()
req := httptest.NewRequest(http.MethodPost, "/api/v1/users", body)
rec := httptest.NewRecorder()
c := e.NewContext(req, rec)
handler(c)
assert.Equal(t, http.StatusOK, rec.Code)
```

Integration tests live in `tests/`.

```
go test ./...
```
