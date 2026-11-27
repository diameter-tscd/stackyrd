package infrastructure

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestServer() *MCPServer {
	return &MCPServer{
		startTime:   time.Now(),
		logger:      nil,
		mcpLogLevel: logLevelError,
	}
}

func TestToolEnabledTierAAlways(t *testing.T) {
	m := newTestServer()
	tierA := []string{"stackyrd_health", "stackyrd_services", "stackyrd_infra", "stackyrd_infra_detail", "stackyrd_endpoints"}
	for _, tool := range tierA {
		assert.True(t, m.toolEnabled(tool), "tier A tool should always be enabled: %s", tool)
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
		assert.False(t, m.toolEnabled(tool), "privileged tool should be disabled by default: %s", tool)
	}

	// Flags on -> enabled.
	m.toolsExec = true
	m.toolsFileManager = true
	m.toolsDB = true
	m.toolsServiceCall = true
	m.toolsSystem = true
	for _, tool := range privileged {
		assert.True(t, m.toolEnabled(tool), "privileged tool should be enabled when flag set: %s", tool)
	}
}

func TestToolEnabledMasterToggleFallback(t *testing.T) {
	m := newTestServer()
	// Legacy master toggle still enables the tool when tools.* flag unset.
	m.execEnabled = true
	assert.True(t, m.toolEnabled("stackyrd_exec"))

	m.fmEnabled = true
	assert.True(t, m.toolEnabled("stackyrd_filemanager"))

	m.dbEnabled = true
	assert.True(t, m.toolEnabled("stackyrd_db"))
}

func TestHasShellOps(t *testing.T) {
	assert.True(t, hasShellOps("ls; rm -rf /"))
	assert.True(t, hasShellOps("ls | grep foo"))
	assert.True(t, hasShellOps("ls && echo hi"))
	assert.True(t, hasShellOps("echo x > out.txt"))
	assert.True(t, hasShellOps("echo $(whoami)"))
	assert.True(t, hasShellOps("echo `whoami`"))
	assert.True(t, hasShellOps("ls\nwhoami"))
	assert.False(t, hasShellOps("ls -la"))
	assert.False(t, hasShellOps("uptime"))
}

func TestExecWorkdirAbsEscape(t *testing.T) {
	root, err := filepath.Abs(".")
	require.NoError(t, err)
	// Normal path OK.
	abs, err := execWorkdirAbs(root, "subdir")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(root, "subdir"), abs)
	// Escape via .. rejected.
	_, err = execWorkdirAbs(root, "../outside")
	require.Error(t, err)
	// Symlink escape rejected (non-existent path resolves to itself, still prefix-checked).
	_, err = execWorkdirAbs(root, "..")
	require.Error(t, err)
}

func TestFmPathDenied(t *testing.T) {
	deny := []string{".env", "config.yaml", "*.key", "secrets/", "dist/", ".git/"}
	assert.True(t, fmPathDenied(".env", "/root/.env", deny))
	assert.True(t, fmPathDenied("config.yaml", "/root/config.yaml", deny))
	assert.True(t, fmPathDenied("secrets/key.env", "/root/secrets/key.env", deny))
	assert.True(t, fmPathDenied("dist/app.js", "/root/dist/app.js", deny))
	assert.True(t, fmPathDenied(".git/config", "/root/.git/config", deny))
	assert.True(t, fmPathDenied("my.key", "/root/my.key", deny))
	assert.False(t, fmPathDenied("README.md", "/root/README.md", deny))
	assert.False(t, fmPathDenied("src/main.go", "/root/src/main.go", deny))
}

func TestFmResolveEscape(t *testing.T) {
	root := t.TempDir()
	m := &MCPServer{startTime: time.Now(), fmRoot: root}
	// Normal read OK.
	_, err := m.fmResolve("sub/file.txt")
	assert.NoError(t, err)
	// Escape rejected.
	_, err = m.fmResolve("../../etc/passwd")
	assert.Error(t, err)
	// Deny-path rejected.
	os.WriteFile(filepath.Join(root, "config.yaml"), []byte("x"), 0600)
	_, err = m.fmResolve("config.yaml")
	assert.Error(t, err)
	os.WriteFile(filepath.Join(root, ".env"), []byte("x"), 0600)
	_, err = m.fmResolve(".env")
	assert.Error(t, err)
}

func TestIsReadOnlySQL(t *testing.T) {
	core, ok := isReadOnlySQL("SELECT * FROM users")
	assert.True(t, ok)
	assert.Equal(t, "SELECT * FROM users", core)
	_, ok = isReadOnlySQL("WITH cte AS (SELECT 1) SELECT * FROM cte")
	assert.True(t, ok)
	_, ok = isReadOnlySQL("EXPLAIN SELECT * FROM users")
	assert.True(t, ok)
	// Mutating rejected.
	_, ok = isReadOnlySQL("INSERT INTO users (name) VALUES ('x')")
	assert.False(t, ok)
	_, ok = isReadOnlySQL("UPDATE users SET name='x'")
	assert.False(t, ok)
	_, ok = isReadOnlySQL("DELETE FROM users")
	assert.False(t, ok)
	_, ok = isReadOnlySQL("DROP TABLE users")
	assert.False(t, ok)
	_, ok = isReadOnlySQL("DELETE FROM users; SELECT 1")
	assert.False(t, ok)
	// Comments then statement OK.
	_, ok = isReadOnlySQL("-- comment\nSELECT 1")
	assert.True(t, ok)
}

func TestDBWriteAllowedReadOnlyDefault(t *testing.T) {
	m := newTestServer()
	assert.False(t, m.dbWriteAllowed())
	m.dbReadOnly = false
	m.dbEnabled = true
	assert.True(t, m.dbWriteAllowed())
	m.dbReadOnly = true
	assert.False(t, m.dbWriteAllowed())
}

func TestRedactArgs(t *testing.T) {
	long := strings.Repeat("a", 200)
	out := redactArgs(map[string]any{
		"command": long,
		"sql":     long,
		"content": long,
		"body":    long,
		"path":    "/safe/path",
		"limit":   10,
		"short":   "hi",
	})
	truncated := long[:auditRedactLen] + "...<redacted>"
	assert.Equal(t, truncated, out["command"])
	assert.Equal(t, truncated, out["sql"])
	assert.Equal(t, truncated, out["content"])
	assert.Equal(t, truncated, out["body"])
	assert.Equal(t, "/safe/path", out["path"])
	assert.Equal(t, 10, out["limit"])
	assert.Equal(t, "hi", out["short"])
	assert.Nil(t, redactArgs(nil))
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
	out := redactConfig(cfg).(map[string]any)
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
	out := redactPath(home + "/Documents/project/src/main.go")
	assert.NotContains(t, out, home)
	assert.Contains(t, out, "[redacted]")
	out = redactPath("/Users/tzadkiel/Documents/stack/file.txt")
	assert.Contains(t, out, "[redacted]/")
	out = redactPath("/safe/relative/path")
	assert.Equal(t, "/safe/relative/path", out)
}

func TestSortedMethods(t *testing.T) {
	assert.Equal(t, []string{"GET", "POST"}, sortedMethods(map[string]struct{}{"POST": {}, "GET": {}}))
	assert.Empty(t, sortedMethods(nil))
}

func TestClampExecTimeout(t *testing.T) {
	assert.Equal(t, 10*time.Second, clampExecTimeout(nil, 10*time.Second))
	assert.Equal(t, 5*time.Second, clampExecTimeout(map[string]any{"timeout": 5}, 10*time.Second))
	assert.Equal(t, 999*time.Second, clampExecTimeout(map[string]any{"timeout": 999}, 10*time.Second))
}

func TestParseMCPLogLevel(t *testing.T) {
	assert.Equal(t, logLevelDebug, parseMCPLogLevel("debug"))
	assert.Equal(t, logLevelDebug, parseMCPLogLevel("verbose"))
	assert.Equal(t, logLevelInfo, parseMCPLogLevel("info"))
	assert.Equal(t, logLevelWarn, parseMCPLogLevel("warn"))
	assert.Equal(t, logLevelWarn, parseMCPLogLevel("warning"))
	assert.Equal(t, logLevelError, parseMCPLogLevel("error"))
	assert.Equal(t, logLevelError, parseMCPLogLevel(""))
	assert.Equal(t, logLevelError, parseMCPLogLevel("bogus"))
	assert.Equal(t, logLevelError, parseMCPLogLevel("  ERROR  "))
}

func TestShouldLog(t *testing.T) {
	m := newTestServer()
	// default threshold is error(3): only error logs pass.
	assert.False(t, m.shouldLog(logLevelDebug))
	assert.False(t, m.shouldLog(logLevelInfo))
	assert.False(t, m.shouldLog(logLevelWarn))
	assert.True(t, m.shouldLog(logLevelError))

	// info(1): info, warn, error pass; debug suppressed.
	m.mcpLogLevel = logLevelInfo
	assert.False(t, m.shouldLog(logLevelDebug))
	assert.True(t, m.shouldLog(logLevelInfo))
	assert.True(t, m.shouldLog(logLevelWarn))
	assert.True(t, m.shouldLog(logLevelError))

	// debug(0): everything passes.
	m.mcpLogLevel = logLevelDebug
	assert.True(t, m.shouldLog(logLevelDebug))
	assert.True(t, m.shouldLog(logLevelInfo))
	assert.True(t, m.shouldLog(logLevelWarn))
	assert.True(t, m.shouldLog(logLevelError))
}

