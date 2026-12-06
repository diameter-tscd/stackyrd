package infrastructure

import (
	"strings"
	"time"
)

func (m *MCPServer) dbLimits() (timeout time.Duration, maxRows int) {
	eff := m.resolveEffective()
	eff.mu.RLock()
	timeout, maxRows = eff.dbTimeout, eff.dbMaxRows
	eff.mu.RUnlock()
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	if timeout > 60*time.Second {
		timeout = 60 * time.Second
	}
	if maxRows <= 0 {
		maxRows = 100
	}
	if maxRows > 500 {
		maxRows = 500
	}
	return timeout, maxRows
}

func (m *MCPServer) DBWriteAllowed() bool {
	eff := m.resolveEffective()
	eff.mu.RLock()
	defer eff.mu.RUnlock()
	return eff.DbEnabled && !eff.DbReadOnly
}

func argInt(args map[string]any, key string, def int) int {
	if v, ok := args[key]; ok {
		switch n := v.(type) {
		case float64:
			return int(n)
		case int:
			return n
		case int64:
			return int(n)
		}
	}
	return def
}

func (m *MCPServer) toolDB(args map[string]any) (string, bool) {
	action := strings.ToLower(strings.TrimSpace(argString(args, "action")))
	switch action {
	case "", "status", "list":
		return m.dbStatus(), false
	default:
		return marshalJSON(map[string]any{"error": "unknown db action: " + action, "allowed": []string{"status"}}), true
	}
}

func (m *MCPServer) dbStatus() string {
	eff := m.resolveEffective()
	eff.mu.RLock()
	writeEnabled := eff.DbEnabled
	eff.mu.RUnlock()
	return marshalJSON(map[string]any{"writes_enabled": writeEnabled})
}

// isReadOnlySQL reports whether q is a single read-only statement.
func IsReadOnlySQL(q string) (string, bool) {
	s := strings.TrimSpace(q)
	for s != "" {
		if strings.HasPrefix(s, "--") {
			if i := strings.Index(s, "\n"); i >= 0 {
				s = strings.TrimSpace(s[i+1:])
				continue
			}
			return "", false
		}
		if strings.HasPrefix(s, "/*") {
			if i := strings.Index(s, "*/"); i >= 0 {
				s = strings.TrimSpace(s[i+2:])
				continue
			}
			return "", false
		}
		break
	}
	core := strings.TrimSpace(strings.TrimSuffix(s, ";"))
	if core == "" || strings.Contains(core, ";") {
		return "", false
	}
	first := strings.ToUpper(core)
	if i := strings.IndexFunc(first, func(r rune) bool { return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '(' }); i >= 0 {
		first = first[:i]
	}
	switch first {
	case "SELECT", "WITH", "EXPLAIN":
		return core, true
	default:
		return "", false
	}
}
