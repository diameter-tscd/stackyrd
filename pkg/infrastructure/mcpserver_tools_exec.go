package infrastructure

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

func (m *MCPServer) toolExec(args map[string]any) (string, bool) {
	eff := m.resolveEffective()
	eff.mu.RLock()
	enabled := eff.ToolsExec || eff.ExecEnabled
	timeout := eff.execTimeout
	maxOut := eff.execMaxOutput
	allowed := eff.execAllowed
	allowAll := eff.execAllowAll
	allowShellOps := eff.execAllowShellOps
	workdirRoot := eff.execWorkdir
	denyCmds := eff.execDenyCommands
	eff.mu.RUnlock()
	if !enabled {
		return `{"error":"exec disabled — set mcp.tools.exec=true (or legacy mcp.exec_enabled=true) in config.yaml"}`, true
	}
	cmdStr := strings.TrimSpace(argString(args, "command"))
	if cmdStr == "" {
		return `{"error":"param 'command' is required"}`, true
	}
	// Reject shell operators unless explicitly opted in.
	if !allowShellOps && HasShellOps(cmdStr) {
		return `{"error":"shell operators not allowed (; | & > < \n $() backticks); set mcp.exec_allow_shell_ops=true to enable shell syntax"}`, true
	}
	// Deny-list (always enforced, every token — with shell ops enabled any word
	// can be invoked as a command) + allowlist (first word of each shell segment).
	for _, seg := range splitShellSegments(cmdStr) {
		toks := strings.Fields(seg)
		if len(toks) == 0 {
			continue
		}
		for _, tok := range toks {
			if _, ok := denyCmds[strings.Trim(tok, "\"'")]; ok {
				return marshalJSON(map[string]any{"error": "command denied: " + tok}), true
			}
		}
		if len(allowed) > 0 {
			if _, ok := allowed[toks[0]]; !ok {
				return marshalJSON(map[string]any{"error": "command not allowed: " + toks[0], "hint": "add to mcp.exec_allowed_commands or set mcp.exec_allow_all=true"}), true
			}
		} else if !allowAll {
			return marshalJSON(map[string]any{"error": "command not allowed: allowlist empty; set mcp.exec_allow_all=true or mcp.exec_allowed_commands"}), true
		}
	}
	stdinStr := argString(args, "stdin")
	if stdinStr == "" {
		stdinStr = argString(args, "input")
	}
	// Per-call timeout, clamped to [1s, 60s].
	timeout = ClampExecTimeout(args, timeout)
	if timeout <= 0 {
		timeout = time.Second
	}
	if timeout > 60*time.Second {
		timeout = 60 * time.Second
	}
	// Workdir constrained to execWorkdir.
	workdir := strings.TrimSpace(argString(args, "workdir"))
	if workdir == "" {
		workdir = workdirRoot
	}
	absWorkdir, err := ExecWorkdirAbs(workdirRoot, workdir)
	if err != nil {
		return marshalJSON(map[string]any{"error": err.Error()}), true
	}
	var cmdName string
	var cmdArgs []string
	if runtime.GOOS == "windows" && allowShellOps {
		cmdName = "cmd"
		cmdArgs = append([]string{"/C", cmdStr}, shellArgsFrom(args)...)
	} else if allowShellOps {
		cmdName = "sh"
		cmdArgs = append([]string{"-c", cmdStr}, shellArgsFrom(args)...)
	} else {
		fields := strings.Fields(cmdStr)
		if len(fields) == 0 {
			return `{"error":"param 'command' is required"}`, true
		}
		cmdName = fields[0]
		cmdArgs = fields[1:]
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, cmdName, cmdArgs...)
	cmd.Dir = absWorkdir
	if stdinStr != "" {
		cmd.Stdin = strings.NewReader(stdinStr)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	start := time.Now()
	err = cmd.Run()
	elapsed := time.Since(start).Round(time.Millisecond)
	outStr := stdout.String()
	errStr := stderr.String()
	limited := false
	totalLen := stdout.Len() + stderr.Len()
	if maxOut > 0 && totalLen > maxOut {
		combined := outStr + errStr
		if len(combined) > maxOut {
			combined = combined[:maxOut]
		}
		outStr = combined
		errStr = ""
		limited = true
	}
	exitCode := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else if ctx.Err() == context.DeadlineExceeded {
			exitCode = 124
		} else {
			exitCode = -1
		}
	}
	result := map[string]any{
		"command":     cmdStr,
		"args":        shellArgsFrom(args),
		"stdin":       stdinStr,
		"workdir":     absWorkdir,
		"shell":       allowShellOps,
		"exit_code":   exitCode,
		"stdout":      outStr,
		"stderr":      errStr,
		"duration":    elapsed.String(),
		"duration_ms": elapsed.Milliseconds(),
		"truncated":   limited,
		"timeout":     timeout.String(),
	}
	if err != nil && errStr == "" && outStr == "" {
		result["error"] = err.Error()
	}
	if limited {
		result["max_output"] = maxOut
	}
	return marshalJSON(result), exitCode != 0
}

// splitShellSegments splits a command string on shell operator characters so
// every segment's binary can be checked against the deny/allow lists.
func splitShellSegments(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		return r == ';' || r == '|' || r == '&' || r == '<' || r == '>' ||
			r == '\n' || r == '\r' || r == '`' || r == '$' || r == '('
	})
}

func HasShellOps(s string) bool {
	return strings.ContainsAny(s, ";|&><\n\r`") || strings.Contains(s, "$(")
}

func shellArgsFrom(args map[string]any) []string {
	var out []string
	if v, ok := args["args"]; ok {
		switch arr := v.(type) {
		case []any:
			for _, e := range arr {
				if s, ok := e.(string); ok {
					out = append(out, s)
				}
			}
		case []string:
			out = arr
		}
	}
	return out
}

func ClampExecTimeout(args map[string]any, def time.Duration) time.Duration {
	if v, ok := args["timeout"]; ok {
		var t int
		switch n := v.(type) {
		case float64:
			t = int(n)
		case int:
			t = n
		case int64:
			t = int(n)
		}
		if t > 0 {
			def = time.Duration(t) * time.Second
		}
	}
	return def
}

// execWorkdirAbs resolves `rel` under `root`, rejecting escapes (incl. symlinks).
func ExecWorkdirAbs(root, rel string) (string, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		root = "."
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	rel = filepath.Clean(rel)
	if filepath.IsAbs(rel) {
		rel = strings.TrimPrefix(rel, "/")
	}
	joined := filepath.Join(absRoot, rel)
	absJoined, err := filepath.Abs(joined)
	if err != nil {
		return "", err
	}
	if absJoined != absRoot && !strings.HasPrefix(absJoined, absRoot+string(os.PathSeparator)) {
		return "", fmt.Errorf("workdir escapes exec workdir: %s", rel)
	}
	// Reject symlink escape.
	real, err := filepath.EvalSymlinks(absJoined)
	if err != nil {
		real = absJoined
	}
	if real != absRoot && !strings.HasPrefix(real, absRoot+string(os.PathSeparator)) {
		return "", fmt.Errorf("workdir symlink escapes exec workdir: %s", rel)
	}
	return absJoined, nil
}
