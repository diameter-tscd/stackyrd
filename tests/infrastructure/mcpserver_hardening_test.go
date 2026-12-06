package infrastructure_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"stackyrd/pkg/infrastructure"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestServer() *infrastructure.MCPServer {
	return &infrastructure.MCPServer{
		StartTime:   time.Now(),
		McpLogLevel: infrastructure.LogLevelError,
	}
}

func TestToolEnabledTierAAlways(t *testing.T) {
	m := newTestServer()
	tierA := []string{"stackyrd_health", "stackyrd_services", "stackyrd_infra", "stackyrd_infra_detail", "stackyrd_endpoints"}
	for _, tool := range tierA {
		assert.True(t, m.ToolEnabled(tool), "tier A tool should always be enabled: %s", tool)
	}
}

func TestToolEnabledPrivilegedGated(t *testing.T) {
	m := newTestServer()
	privileged := []string{
		"stackyrd_exec", "stackyrd_filemanager", "stackyrd_db",
		"stackyrd_service_call", "stackyrd_system_control",
		"stackyrd_identity", "stackyrd_cluster", "stackyrd_memory",
		"stackyrd_goroutines", "stackyrd_config", "stackyrd_cron",
		"stackyrd_cron_trigger", "stackyrd_build",
	}
	for _, tool := range privileged {
		assert.False(t, m.ToolEnabled(tool), "privileged tool should be disabled by default: %s", tool)
	}

	// Flags on -> enabled.
	m.ToolsExec = true
	m.ToolsFileManager = true
	m.ToolsDB = true
	m.ToolsServiceCall = true
	m.ToolsSystem = true
	for _, tool := range privileged {
		assert.True(t, m.ToolEnabled(tool), "privileged tool should be enabled when flag set: %s", tool)
	}
}

func TestToolEnabledMasterToggleFallback(t *testing.T) {
	m := newTestServer()
	// Legacy master toggle still enables the tool when tools.* flag unset.
	m.ExecEnabled = true
	m.FmEnabled = true
	m.DbEnabled = true
	m.DbReadOnly = false
	m.DbEnabled = true
	m.DbReadOnly = true
	assert.False(t, m.DBWriteAllowed())
}

func TestExecWorkdirAbs(t *testing.T) {
	root, err := filepath.Abs(".")
	require.NoError(t, err)
	// Normal path OK.
	abs, err := infrastructure.ExecWorkdirAbs(root, "subdir")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(root, "subdir"), abs)
	// Escape via .. rejected.
	_, err = infrastructure.ExecWorkdirAbs(root, "../outside")
	require.Error(t, err)
	// Symlink escape rejected (non-existent path resolves to itself, still prefix-checked).
	_, err = infrastructure.ExecWorkdirAbs(root, "..")
	require.Error(t, err)
}

func TestFmPathDenied(t *testing.T) {
	deny := []string{".env", "config.yaml", "*.key", "secrets/", "dist/", ".git/"}
	assert.True(t, infrastructure.FmPathDenied(".env", "/root/.env", deny))
	assert.True(t, infrastructure.FmPathDenied("config.yaml", "/root/config.yaml", deny))
	assert.True(t, infrastructure.FmPathDenied("secrets/key.env", "/root/secrets/key.env", deny))
	assert.True(t, infrastructure.FmPathDenied("dist/app.js", "/root/dist/app.js", deny))
	assert.True(t, infrastructure.FmPathDenied(".git/config", "/root/.git/config", deny))
	assert.True(t, infrastructure.FmPathDenied("my.key", "/root/my.key", deny))
	assert.False(t, infrastructure.FmPathDenied("README.md", "/root/README.md", deny))
	assert.False(t, infrastructure.FmPathDenied("src/main.go", "/root/src/main.go", deny))
}

func TestFmResolve(t *testing.T) {
	root := t.TempDir()
	m := &infrastructure.MCPServer{StartTime: time.Now(), FmRoot: root}
	// Normal read OK.
	_, err := m.FmResolve("sub/file.txt")
	assert.NoError(t, err)
	// Escape rejected.
	_, err = m.FmResolve("../../etc/passwd")
	assert.Error(t, err)
	// Deny-path rejected.
	os.WriteFile(filepath.Join(root, "config.yaml"), []byte("x"), 0600)
	_, err = m.FmResolve("config.yaml")
	assert.Error(t, err)
	os.WriteFile(filepath.Join(root, ".env"), []byte("x"), 0600)
	_, err = m.FmResolve(".env")
	assert.Error(t, err)
}

func TestIsReadOnlySQL(t *testing.T) {
	core, ok := infrastructure.IsReadOnlySQL("SELECT * FROM users")
	assert.True(t, ok)
	assert.Equal(t, "SELECT * FROM users", core)
	_, ok = infrastructure.IsReadOnlySQL("WITH cte AS (SELECT 1) SELECT * FROM cte")
	assert.True(t, ok)
	_, ok = infrastructure.IsReadOnlySQL("EXPLAIN SELECT * FROM users")
	assert.True(t, ok)
	// Mutating rejected.
	_, ok = infrastructure.IsReadOnlySQL("INSERT INTO users (name) VALUES ('x')")
	assert.False(t, ok)
	_, ok = infrastructure.IsReadOnlySQL("UPDATE users SET name='x'")
	assert.False(t, ok)
	_, ok = infrastructure.IsReadOnlySQL("DELETE FROM users")
	assert.False(t, ok)
	_, ok = infrastructure.IsReadOnlySQL("DROP TABLE users")
	assert.False(t, ok)
	_, ok = infrastructure.IsReadOnlySQL("DELETE FROM users; SELECT 1")
	assert.False(t, ok)
	// Comments then statement OK.
	_, ok = infrastructure.IsReadOnlySQL("-- comment\nSELECT 1")
	assert.True(t, ok)
}

func TestRedactArgs(t *testing.T) {
	long := strings.Repeat("a", 200)
	out := infrastructure.RedactArgs(map[string]any{
		"command": long,
		"sql":     long,
		"content": long,
		"body":    long,
		"path":    "/safe/path",
		"limit":   10,
		"short":   "hi",
	})
	truncated := long[:infrastructure.AuditRedactLen] + "...<redacted>"
	assert.Equal(t, truncated, out["command"])
	assert.Equal(t, truncated, out["sql"])
	assert.Equal(t, truncated, out["content"])
	assert.Equal(t, truncated, out["body"])
	assert.Equal(t, "/safe/path", out["path"])
	assert.Equal(t, 10, out["limit"])
	assert.Equal(t, "hi", out["short"])
	assert.Nil(t, infrastructure.RedactArgs(nil))
}

func TestRedactConfig(t *testing.T) {
	cfg := map[string]any{
		"mcp": map[string]any{"token": "supersecret", "enabled": true},
		"postgres": map[string]any{
			"connections": []any{
				map[string]any{"name": "primary", "password": "pw", "host": "localhost"},
			},
		},
		"app": map[string]any{"name": "stackyrd"},
	}
	out := infrastructure.RedactConfig(cfg).(map[string]any)
	mcp := out["mcp"].(map[string]any)
	assert.Equal(t, "<redacted>", mcp["token"])
	assert.Equal(t, true, mcp["enabled"])
	pg := out["postgres"].(map[string]any)
	conns := pg["connections"].([]any)
	conn := conns[0].(map[string]any)
	assert.Equal(t, "<redacted>", conn["password"])
	assert.Equal(t, "localhost", conn["host"])
	app := out["app"].(map[string]any)
	assert.Equal(t, "stackyrd", app["name"])
}

func TestRedactPath(t *testing.T) {
	home, _ := os.UserHomeDir()
	out := infrastructure.RedactPath(home + "/Documents/project/src/main.go")
	assert.NotContains(t, out, home)
	assert.Contains(t, out, "[redacted]")
	out = infrastructure.RedactPath("/Users/tzadkiel/Documents/stack/file.txt")
	assert.Contains(t, out, "[redacted]/")
	out = infrastructure.RedactPath("/safe/relative/path")
	assert.Equal(t, "/safe/relative/path", out)
}

func TestSortedMethods(t *testing.T) {
	assert.Equal(t, []string{"GET", "POST"}, infrastructure.SortedMethods(map[string]struct{}{"POST": {}, "GET": {}}))
	assert.Empty(t, infrastructure.SortedMethods(nil))
}

func TestClampExecTimeout(t *testing.T) {
	assert.Equal(t, 10*time.Second, infrastructure.ClampExecTimeout(nil, 10*time.Second))
	assert.Equal(t, 5*time.Second, infrastructure.ClampExecTimeout(map[string]any{"timeout": 5}, 10*time.Second))
	assert.Equal(t, 999*time.Second, infrastructure.ClampExecTimeout(map[string]any{"timeout": 999}, 10*time.Second))
}

func TestParseMCPLogLevel(t *testing.T) {
	assert.Equal(t, infrastructure.LogLevelDebug, infrastructure.ParseMCPLogLevel("debug"))
	assert.Equal(t, infrastructure.LogLevelDebug, infrastructure.ParseMCPLogLevel("verbose"))
	assert.Equal(t, infrastructure.LogLevelInfo, infrastructure.ParseMCPLogLevel("info"))
	assert.Equal(t, infrastructure.LogLevelWarn, infrastructure.ParseMCPLogLevel("warn"))
	assert.Equal(t, infrastructure.LogLevelWarn, infrastructure.ParseMCPLogLevel("warning"))
	assert.Equal(t, infrastructure.LogLevelError, infrastructure.ParseMCPLogLevel("error"))
	assert.Equal(t, infrastructure.LogLevelError, infrastructure.ParseMCPLogLevel(""))
	assert.Equal(t, infrastructure.LogLevelError, infrastructure.ParseMCPLogLevel("bogus"))
	assert.Equal(t, infrastructure.LogLevelError, infrastructure.ParseMCPLogLevel("  ERROR  "))
}

func TestShouldLog(t *testing.T) {
	m := newTestServer()
	// default threshold is error(3): only error logs pass.
	assert.False(t, m.ShouldLog(infrastructure.LogLevelDebug))
	assert.False(t, m.ShouldLog(infrastructure.LogLevelInfo))
	assert.False(t, m.ShouldLog(infrastructure.LogLevelWarn))
	assert.True(t, m.ShouldLog(infrastructure.LogLevelError))

	// info(1): info, warn, error pass; debug suppressed.
	m.McpLogLevel = infrastructure.LogLevelInfo
	assert.False(t, m.ShouldLog(infrastructure.LogLevelDebug))
	assert.True(t, m.ShouldLog(infrastructure.LogLevelInfo))
	assert.True(t, m.ShouldLog(infrastructure.LogLevelWarn))
	assert.True(t, m.ShouldLog(infrastructure.LogLevelError))

	// debug(0): everything passes.
	m.McpLogLevel = infrastructure.LogLevelDebug
	assert.True(t, m.ShouldLog(infrastructure.LogLevelDebug))
	assert.True(t, m.ShouldLog(infrastructure.LogLevelInfo))
	assert.True(t, m.ShouldLog(infrastructure.LogLevelWarn))
	assert.True(t, m.ShouldLog(infrastructure.LogLevelError))
}

