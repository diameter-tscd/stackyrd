package infrastructure

import (
	"bytes"
	"context"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

func (m *MCPServer) toolExec(args map[string]any) (string, bool) {
	eff := m.resolveEffective()
	eff.mu.RLock()
	enabled := eff.execEnabled
	timeout := eff.execTimeout
	maxOut := eff.execMaxOutput
	allowed := eff.execAllowed
	eff.mu.RUnlock()
	if !enabled {
		return `{"error":"exec disabled — set mcp.exec_enabled=true in config.yaml"}`, true
	}
	cmdStr := strings.TrimSpace(argString(args, "command"))
	if cmdStr == "" {
		return `{"error":"param 'command' is required"}`, true
	}
	if len(allowed) > 0 {
		first := cmdStr
		if idx := strings.IndexFunc(first, func(r rune) bool { return r == ' ' || r == ';' || r == '|' || r == '&' }); idx >= 0 {
			first = strings.TrimSpace(first[:idx])
		}
		if idx := strings.LastIndex(first, "/"); idx >= 0 {
			first = first[idx+1:]
		}
		if _, ok := allowed[first]; !ok {
			if _, ok := allowed[cmdStr]; !ok {
				return marshalJSON(map[string]any{"error": "command not allowed: " + first, "allowed": allowed, "hint": "allowed checks first token of shell expression"}), true
			}
		}
	}
	stdinStr := argString(args, "stdin")
	if stdinStr == "" {
		stdinStr = argString(args, "input")
	}
	var shellArgs []string
	if v, ok := args["args"]; ok {
		switch arr := v.(type) {
		case []any:
			for _, e := range arr {
				if s, ok := e.(string); ok {
					shellArgs = append(shellArgs, s)
				}
			}
		case []string:
			shellArgs = arr
		}
	}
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
		if t > 0 && t <= 60 {
			timeout = time.Duration(t) * time.Second
		}
	}
	workdir := strings.TrimSpace(argString(args, "workdir"))
	if workdir == "" {
		workdir = "."
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		allArgs := append([]string{"/C", cmdStr}, shellArgs...)
		cmd = exec.CommandContext(ctx, "cmd", allArgs...)
	} else {
		allArgs := append([]string{"-c", cmdStr}, shellArgs...)
		cmd = exec.CommandContext(ctx, "sh", allArgs...)
	}
	cmd.Dir = workdir
	if stdinStr != "" {
		cmd.Stdin = strings.NewReader(stdinStr)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	start := time.Now()
	err := cmd.Run()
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
		"args":        shellArgs,
		"stdin":       stdinStr,
		"workdir":     workdir,
		"shell":       true,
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
