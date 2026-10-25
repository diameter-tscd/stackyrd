package infrastructure

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func (m *MCPServer) toolServiceProxyList() string {
	eff := m.resolveEffective()
	eff.mu.RLock()
	svcs := eff.services
	eff.mu.RUnlock()
	out := make([]map[string]any, 0, len(svcs))
	for _, s := range svcs {
		if s.State != "running" {
			continue
		}
		out = append(out, map[string]any{"name": s.Name, "wire_name": s.WireName, "endpoints": s.Endpoints})
	}
	slices.SortFunc(out, func(a, b map[string]any) int {
		return cmp.Compare(a["wire_name"].(string), b["wire_name"].(string))
	})
	return marshalJSON(map[string]any{"count": len(out), "services": out})
}

func (m *MCPServer) toolServiceProxyResource(uri string) (string, *jsonRPCErr) {
	rest := strings.TrimPrefix(uri, "stackyrd://svc/")
	if rest == "" {
		return m.toolServiceProxyList(), nil
	}
	wire, sub, _ := strings.Cut(rest, "/")
	query := ""
	if i := strings.Index(sub, "?"); i >= 0 {
		query = sub[i+1:]
		sub = sub[:i]
	}
	if i := strings.Index(wire, "?"); i >= 0 {
		query = wire[i+1:]
		wire = wire[:i]
	}
	text, isErr := m.toolServiceProxy(map[string]any{
		"service": wire, "method": "GET", "path": "/" + sub, "query": query,
	})
	if isErr {
		return "", &jsonRPCErr{Code: -32602, Message: text}
	}
	return text, nil
}

func (m *MCPServer) toolServiceProxy(args map[string]any) (string, bool) {
	eff := m.resolveEffective()
	name := strings.TrimSpace(argString(args, "service"))
	if name == "" {
		return `{"error":"param 'service' is required (wire_name or Name)"}`, true
	}
	method := strings.ToUpper(strings.TrimSpace(argString(args, "method")))
	if method == "" {
		method = "GET"
	}
	switch method {
	case "GET", "POST", "PUT", "PATCH", "DELETE":
	default:
		return marshalJSON(map[string]any{"error": "method not allowed: " + method, "allowed": []string{"GET", "POST", "PUT", "PATCH", "DELETE"}}), true
	}
	sub := strings.TrimSpace(argString(args, "path"))
	if sub == "" {
		sub = "/"
	}
	query := strings.TrimSpace(argString(args, "query"))
	query = strings.TrimPrefix(query, "?")
	bodyStr := argString(args, "body")
	if len(sub) > 2048 || len(query) > 2048 {
		return `{"error":"path/query too long (max 2048)"}`, true
	}
	if strings.Contains(sub, "\\") || strings.Contains(sub, "\n") || strings.Contains(sub, "\r") ||
		strings.Contains(query, "\n") || strings.Contains(query, "\r") ||
		strings.Contains(strings.ToLower(sub), "://") {
		return `{"error":"invalid path/query"}`, true
	}
	if !strings.HasPrefix(sub, "/") {
		sub = "/" + sub
	}
	clean := "/" + strings.Trim(filepath.Clean(sub), "/")
	if clean != "/" {
		for _, seg := range strings.Split(strings.Trim(clean, "/"), "/") {
			if seg == ".." || seg == "." || seg == "" {
				return `{"error":"invalid path: traversal not allowed"}`, true
			}
		}
	} else {
		clean = sub
		if strings.Contains(clean, "..") {
			return `{"error":"invalid path: traversal not allowed"}`, true
		}
	}

	eff.mu.RLock()
	svcs := eff.services
	port := eff.serverPort
	eff.mu.RUnlock()
	var matched *ServiceMeta
	lower := strings.ToLower(name)
	for i := range svcs {
		if strings.EqualFold(svcs[i].WireName, name) || strings.EqualFold(svcs[i].Name, name) {
			matched = &svcs[i]
			break
		}
	}
	if matched == nil {
		for i := range svcs {
			if strings.Contains(strings.ToLower(svcs[i].WireName), lower) || strings.Contains(strings.ToLower(svcs[i].Name), lower) {
				matched = &svcs[i]
				break
			}
		}
	}
	if matched == nil {
		return marshalJSON(map[string]any{"error": "service not found: " + name, "hint": "use stackyrd_services"}), true
	}
	if matched.State != "running" {
		return marshalJSON(map[string]any{"error": "service not running: " + matched.WireName, "state": matched.State}), true
	}
	base := ""
	if len(matched.Endpoints) > 0 {
		eps := append([]string(nil), matched.Endpoints...)
		slices.Sort(eps)
		base = eps[0]
	}
	if !strings.HasPrefix(base, "/") {
		base = "/" + base
	}
	fullPath := "/api/v1" + strings.TrimSuffix(base, "/") + clean
	fullPath = strings.ReplaceAll(fullPath, "//", "/")
	if port == "" {
		port = "8452"
	}
	key := method + "|" + matched.WireName + "|" + fullPath + "|" + query
	if method == "GET" {
		eff.proxyMu.Lock()
		if e, ok := eff.proxyCache[key]; ok && time.Now().Before(e.expiry) {
			eff.proxyMu.Unlock()
			return e.body, false
		}
		eff.proxyMu.Unlock()
	}

	var v any
	if method == "GET" {
		type proxyResult struct {
			text  string
			isErr bool
		}
		v, _, _ = eff.sfGroup.Do("proxy:"+key, func() (any, error) {
			eff.proxyMu.Lock()
			if e, ok := eff.proxyCache[key]; ok && time.Now().Before(e.expiry) {
				eff.proxyMu.Unlock()
				return proxyResult{text: e.body, isErr: false}, nil
			}
			eff.proxyMu.Unlock()
			text, isErr := eff.doServiceProxyRequest(port, matched.WireName, method, fullPath, query, "")
			if !isErr {
				eff.proxyMu.Lock()
				if eff.proxyCache == nil {
					eff.proxyCache = make(map[string]proxyEntry)
				}
				eff.proxyCache[key] = proxyEntry{body: text, expiry: time.Now().Add(2 * time.Second)}
				eff.proxyMu.Unlock()
			}
			return proxyResult{text: text, isErr: isErr}, nil
		})
		if r, ok := v.(proxyResult); ok {
			return r.text, r.isErr
		}
		return `{"error":"proxy failed"}`, true
	}
	text, isErr := eff.doServiceProxyRequest(port, matched.WireName, method, fullPath, query, bodyStr)
	return text, isErr
}

func (m *MCPServer) doServiceProxyRequest(port, wire, method, fullPath, query, bodyStr string) (string, bool) {
	target := "http://127.0.0.1:" + port + fullPath
	if query != "" {
		target += "?" + query
	}
	if len(bodyStr) > 1<<20 {
		return `{"error":"body exceeds 1MiB cap"}`, true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var reqBody io.Reader
	if bodyStr != "" && (method == "POST" || method == "PUT" || method == "PATCH") {
		reqBody = strings.NewReader(bodyStr)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reqBody)
	if err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "service": wire}), true
	}
	req.Header.Set("Accept", "application/json")
	if reqBody != nil {
		trimmed := bytes.TrimSpace([]byte(bodyStr))
		if len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') {
			req.Header.Set("Content-Type", "application/json")
		} else {
			req.Header.Set("Content-Type", "text/plain")
		}
	}
	if m.token != "" {
		req.Header.Set("Authorization", "Bearer "+m.token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "service": wire, "path": fullPath}), true
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "service": wire}), true
	}
	var parsed any
	var bodyOut any = string(raw)
	if json.Unmarshal(raw, &parsed) == nil {
		bodyOut = parsed
	} else if len(raw) > 64<<10 {
		bodyOut = string(raw[:64<<10])
	}
	return marshalJSON(map[string]any{
		"service": wire, "method": method, "path": fullPath, "query": query,
		"status": resp.StatusCode, "body": bodyOut, "instance_id": m.getIdentity().InstanceID,
	}), resp.StatusCode >= 400
}
