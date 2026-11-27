package infrastructure

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"stackyrd/config"
	"stackyrd/pkg/logger"

	"github.com/labstack/echo/v4"
	"golang.org/x/sync/singleflight"
)

const mcpProtocolVersion = "2026-07-28"

var supportedMCPVersions = []string{"2026-07-28", "2025-11-25", "2025-03-26"}

type InstanceIdentity struct {
	InstanceID string    `json:"instance_id"`
	PodName    string    `json:"pod_name"`
	PodIP      string    `json:"pod_ip"`
	Namespace  string    `json:"namespace"`
	NodeName   string    `json:"node_name"`
	Hostname   string    `json:"hostname"`
	PID        int       `json:"pid"`
	StartedAt  time.Time `json:"started_at"`
}

func envOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func resolveIdentity(startedAt time.Time) InstanceIdentity {
	hostname, _ := os.Hostname()
	if hostname == "" {
		hostname = "unknown"
	}
	pid := os.Getpid()
	podName := envOrDefault("POD_NAME", hostname)
	podIP := envOrDefault("POD_IP", "")
	ns := envOrDefault("POD_NAMESPACE", "default")
	node := envOrDefault("NODE_NAME", "")
	instanceID := strings.TrimSpace(os.Getenv("INSTANCE_ID"))
	if instanceID == "" {
		if podName != hostname && podName != "" {
			instanceID = podName
		} else {
			b := make([]byte, 4)
			_, _ = rand.Read(b)
			instanceID = hex.EncodeToString(b) + "-" + hostname + "-" + strconv.Itoa(pid)
		}
	}
	return InstanceIdentity{
		InstanceID: instanceID,
		PodName:    podName,
		PodIP:      podIP,
		Namespace:  ns,
		NodeName:   node,
		Hostname:   hostname,
		PID:        pid,
		StartedAt:  startedAt,
	}
}

func (m *MCPServer) getIdentity() InstanceIdentity {
	if m != nil && m.identity.InstanceID != "" {
		return m.identity
	}
	mcpSingletonMu.RLock()
	if mcpSingleton != nil && mcpSingleton.identity.InstanceID != "" {
		id := mcpSingleton.identity
		mcpSingletonMu.RUnlock()
		return id
	}
	mcpSingletonMu.RUnlock()
	now := time.Now()
	if m != nil && !m.startTime.IsZero() {
		now = m.startTime
	}
	return resolveIdentity(now)
}

// resolveEffective returns the live MCP instance. The HTTP handler is bound
// to the singleton, but a few tool paths may receive a zero-value receiver;
// fall back to the global singleton in that case instead of duplicating the
// lookup in every tool.
func (m *MCPServer) resolveEffective() *MCPServer {
	if m != nil && !m.startTime.IsZero() {
		return m
	}
	mcpSingletonMu.RLock()
	s := mcpSingleton
	mcpSingletonMu.RUnlock()
	if s != nil {
		return s
	}
	return m
}

var memoryThresholds = []map[string]any{
	{"level": "low", "label": "Healthy", "min": 0, "max": 50, "color": "#22c55e", "bg": "rgba(34,197,94,0.15)"},
	{"level": "moderate", "label": "Moderate", "min": 50, "max": 75, "color": "#eab308", "bg": "rgba(234,179,8,0.15)"},
	{"level": "high", "label": "High", "min": 75, "max": 90, "color": "#f97316", "bg": "rgba(249,115,22,0.15)"},
	{"level": "critical", "label": "Critical", "min": 90, "max": 100, "color": "#ef4444", "bg": "rgba(239,68,68,0.15)"},
}

var (
	resourceDefsCache []map[string]any
	resourceDefsOnce  sync.Once
	sseBufPool        = sync.Pool{New: func() any { return new(bytes.Buffer) }}
	goroutineBufPool  = sync.Pool{New: func() any {
		b := make([]byte, 256<<10)
		return &b
	}}
)

type ServiceMeta struct {
	Name      string   `json:"name"`
	State     string   `json:"state"`
	WireName  string   `json:"wire_name"`
	Endpoints []string `json:"endpoints"`
}

type ToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

type ipState struct {
	count        int
	windowStart  time.Time
	blockedUntil time.Time
}

type proxyEntry struct {
	body   string
	expiry time.Time
}

type MCPServer struct {
	enabled           bool
	endpoint          string
	token             string
	allowedOrigins    []string
	logger            *logger.Logger
	rateLimitEnabled  bool
	rateLimitMax      int
	rateLimitWindow   time.Duration
	rateLimitCooldown time.Duration
	rateLimitExclude  map[string]struct{}
	ipStates          map[string]*ipState
	ipMu              sync.Mutex
	mu                sync.RWMutex
	initManager       *InfraInitManager
	services          []ServiceMeta
	startTime         time.Time
	appName           string
	appVersion        string
	appEnv            string
	serverPort        string
	identity          InstanceIdentity

	toolDefsCache []ToolDef

	dashboardCache   string
	dashboardExpiry  time.Time
	resourcesCache   string
	resourcesExpiry  time.Time
	memoryCache      string
	memoryExpiry     time.Time
	cachedHostname   string
	cachedCPUModel   string
	cachedHostExpiry time.Time
	cachedCPUExpiry  time.Time

	configCache  string
	configExpiry time.Time

	sfGroup         singleflight.Group
	goroutineCache  string
	goroutineExpiry time.Time
	goroutineKey    string

	proxyMu    sync.Mutex
	proxyCache map[string]proxyEntry

	execEnabled   bool
	execTimeout   time.Duration
	execMaxOutput int
	execAllowed   map[string]struct{}
	buildInfo     map[string]any

	fmEnabled       bool
	fmRoot          string
	fmMaxUpload     int64
	fmThumbMaxBytes int64
	fmThumbSize     int

	dbEnabled bool
	dbTimeout time.Duration
	dbMaxRows int

	// Privileged tool opt-in gates (mcp.tools.*), with master-toggle fallback.
	toolsExec          bool
	toolsFileManager   bool
	toolsDB            bool
	toolsServiceCall   bool
	toolsSystem        bool
	execAllowAll       bool
	execAllowShellOps  bool
	execWorkdir        string
	execDenyCommands   map[string]struct{}
	fileManagerDeny    []string
	fileManagerReadOnly bool
	dbReadOnly         bool
	serviceCallPaths   []string
	serviceCallMethods map[string]struct{}
	auditLogEnabled    bool
	auditLogPath       string
	mcpLogLevel        int // threshold; 0=debug,1=info,2=warn,3=error (higher = quieter)
}

const (
	logLevelDebug = iota
	logLevelInfo
	logLevelWarn
	logLevelError
)

var (
	mcpSingleton   *MCPServer
	mcpSingletonMu sync.RWMutex
)

func (m *MCPServer) Name() string { return "MCP" }
func (m *MCPServer) Close() error { return nil }
func (m *MCPServer) GetStatus() map[string]any {
	toolNames := make([]string, 0, len(m.toolDefs()))
	for _, t := range m.toolDefs() {
		toolNames = append(toolNames, t.Name)
	}
	st := m.startTime
	if st.IsZero() {
		st = time.Now()
	}
	uptime := time.Since(st).Round(time.Second)
	m.ipMu.Lock()
	now := time.Now()
	for ip, s := range m.ipStates {
		if !s.blockedUntil.IsZero() && now.After(s.blockedUntil) && time.Since(s.windowStart) > m.rateLimitWindow+m.rateLimitCooldown {
			delete(m.ipStates, ip)
			continue
		}
		if s.blockedUntil.IsZero() && time.Since(s.windowStart) > m.rateLimitWindow*2 && s.count == 0 {
			delete(m.ipStates, ip)
		}
	}
	tracked := len(m.ipStates)
	blocked := 0
	for _, s := range m.ipStates {
		if !s.blockedUntil.IsZero() && now.Before(s.blockedUntil) {
			blocked++
		}
	}
	m.ipMu.Unlock()
	excludeList := make([]string, 0, len(m.rateLimitExclude))
	for k := range m.rateLimitExclude {
		excludeList = append(excludeList, k)
	}
	slices.Sort(excludeList)
	return map[string]any{
		"enabled":                    m.enabled,
		"endpoint":                   m.endpoint,
		"connected":                  true,
		"protocol_version":           mcpProtocolVersion,
		"supported_versions":         supportedMCPVersions,
		"tools":                      toolNames,
		"tools_count":                len(toolNames),
		"allowed_origins":            m.allowedOrigins,
		"auth_required":              m.token != "",
		"token_set":                  m.token != "",
		"uptime":                     uptime.String(),
		"uptime_seconds":             int64(uptime.Seconds()),
		"started_at":                 st.Format(time.RFC3339),
		"rate_limit_enabled":         m.rateLimitEnabled,
		"rate_limit_ip":              m.rateLimitMax,
		"rate_limit_time":            int(m.rateLimitWindow.Seconds()),
		"rate_limit_cooldowntime":    int(m.rateLimitCooldown.Seconds()),
		"rate_limit_excludeip":       excludeList,
		"rate_limit_tracked_ips":     tracked,
		"rate_limit_blocked_ips":     blocked,
		"exec_enabled":               m.execEnabled,
		"exec_timeout_seconds":       int(m.execTimeout.Seconds()),
		"exec_max_output":            m.execMaxOutput,
		"filemanager_enabled":        m.fmEnabled,
		"filemanager_max_upload":     m.fmMaxUpload,
		"filemanager_thumbnail_max":  m.fmThumbMaxBytes,
		"filemanager_thumbnail_size": m.fmThumbSize,
		"db_enabled":                 m.dbEnabled,
		"db_timeout_seconds":         int(m.dbTimeout.Seconds()),
	}
}

func (m *MCPServer) RouteHandlers() []RouteHandler {
	return []RouteHandler{{
		Path: m.endpoint,
		Mode: RouterDefault,
		Handler: func(g *echo.Group) {
			g.POST("", m.Handler())
			g.OPTIONS("", m.Handler())
			g.GET("", func(c echo.Context) error {
				if isSSE(c) {
					c.Response().Header().Set("Content-Type", "text/event-stream")
					c.Response().Header().Set("Cache-Control", "no-cache")
					c.Response().Header().Set("Connection", "keep-alive")
					c.Response().WriteHeader(http.StatusMethodNotAllowed)
					_, _ = c.Response().Write([]byte("event: error\ndata: {\"error\":\"GET not supported on MCP endpoint\"}\n\n"))
					return nil
				}
				return c.JSON(http.StatusMethodNotAllowed, jsonRPCResp{JSONRPC: "2.0", Error: &jsonRPCErr{Code: -32601, Message: "Method not allowed: GET not supported on MCP endpoint"}})
			})
			g.DELETE("", func(c echo.Context) error {
				return c.JSON(http.StatusMethodNotAllowed, jsonRPCResp{JSONRPC: "2.0", Error: &jsonRPCErr{Code: -32601, Message: "Method not allowed: DELETE not supported on MCP endpoint"}})
			})
		},
	}}
}

func init() {
	RegisterComponent("mcp", func(cfg *config.Config, log *logger.Logger) (InfrastructureComponent, error) {
		if !cfg.MCP.Enabled {
			return nil, nil
		}
		token := cfg.MCP.Token
		if token == "" {
			token = generateTempToken()
			if log != nil {
				log.Warn("MCP temporary token generated — set mcp.token in config.yaml for persistence", "endpoint", cfg.MCP.Endpoint)
			}
		}
		window := time.Duration(cfg.MCP.RateLimitTime) * time.Second
		if window == 0 {
			window = time.Duration(60) * time.Second
		}
		cooldown := time.Duration(cfg.MCP.RateLimitCooldownTime) * time.Second
		if cooldown == 0 {
			cooldown = time.Duration(300) * time.Second
		}
		max := cfg.MCP.RateLimitIP
		if max <= 0 {
			max = 100
		}
		exclude := make(map[string]struct{}, len(cfg.MCP.RateLimitExcludeIP))
		for _, ip := range cfg.MCP.RateLimitExcludeIP {
			ip = strings.TrimSpace(ip)
			if ip != "" {
				exclude[ip] = struct{}{}
			}
		}
		if len(exclude) == 0 {
			exclude["127.0.0.1"] = struct{}{}
			exclude["::1"] = struct{}{}
			exclude["localhost"] = struct{}{}
		}
		execTimeout := time.Duration(cfg.MCP.ExecTimeout) * time.Second
		if execTimeout <= 0 {
			execTimeout = 10 * time.Second
		}
		if execTimeout > 60*time.Second {
			execTimeout = 60 * time.Second
		}
		execMax := cfg.MCP.ExecMaxOutput
		if execMax <= 0 {
			execMax = 65536
		}
		execAllowed := make(map[string]struct{}, len(cfg.MCP.ExecAllowedCommands))
		for _, c := range cfg.MCP.ExecAllowedCommands {
			c = strings.TrimSpace(c)
			if c != "" {
				execAllowed[c] = struct{}{}
			}
		}
		fmMax := cfg.MCP.FileManagerMaxUpload
		if fmMax <= 0 {
			fmMax = 20971520
		}
		if fmMax > 50<<20 {
			fmMax = 50 << 20
		}
		if fmMax > 500<<20 {
			fmMax = 500 << 20
		}
		fmThumbMax := cfg.MCP.FileManagerThumbnailMaxBytes
		if fmThumbMax <= 0 {
			fmThumbMax = 10 << 20
		}
		fmThumbSize := cfg.MCP.FileManagerThumbnailSize
		if fmThumbSize <= 0 || fmThumbSize > 1024 {
			fmThumbSize = 256
		}
		dbTimeout := time.Duration(cfg.MCP.DBTimeout) * time.Second
		if dbTimeout <= 0 {
			dbTimeout = 10 * time.Second
		}
		if dbTimeout > 60*time.Second {
			dbTimeout = 60 * time.Second
		}
		dbMaxRows := cfg.MCP.DBMaxRows
		if dbMaxRows <= 0 {
			dbMaxRows = 200
		}
		if dbMaxRows > 1000 {
			dbMaxRows = 1000
		}
		fmRoot := strings.TrimSpace(cfg.MCP.FileManagerRoot)
		if fmRoot == "" {
			fmRoot = "."
		}
		if abs, err := filepath.Abs(fmRoot); err == nil {
			fmRoot = abs
		}
		_ = os.MkdirAll(fmRoot, 0700)
		denyPaths := make([]string, 0, len(cfg.MCP.FileManagerDenyPaths))
		for _, p := range cfg.MCP.FileManagerDenyPaths {
			p = strings.TrimSpace(p)
			if p != "" {
				denyPaths = append(denyPaths, p)
			}
		}
		execDeny := make(map[string]struct{}, len(cfg.MCP.ExecDenyCommands))
		for _, c := range cfg.MCP.ExecDenyCommands {
			c = strings.TrimSpace(c)
			if c != "" {
				execDeny[c] = struct{}{}
			}
		}
		serviceMethods := make(map[string]struct{}, len(cfg.MCP.ServiceCallAllowMethods))
		for _, m := range cfg.MCP.ServiceCallAllowMethods {
			m = strings.ToUpper(strings.TrimSpace(m))
			if m != "" {
				serviceMethods[m] = struct{}{}
			}
		}
		now := time.Now()
		srv := &MCPServer{
			enabled:           true,
			endpoint:          cfg.MCP.Endpoint,
			token:             token,
			allowedOrigins:    cfg.MCP.AllowedOrigins,
			logger:            log,
			rateLimitEnabled:  cfg.MCP.RateLimitEnabled,
			rateLimitMax:      max,
			rateLimitWindow:   window,
			rateLimitCooldown: cooldown,
			rateLimitExclude:  exclude,
			ipStates:          make(map[string]*ipState),
			startTime:         now,
			appName:           cfg.App.Name,
			appVersion:        cfg.App.Version,
			appEnv:            cfg.App.Env,
			serverPort:        cfg.Server.Port,
			identity:          resolveIdentity(now),
			execEnabled:       cfg.MCP.ExecEnabled,
			execTimeout:       execTimeout,
			execMaxOutput:     execMax,
			execAllowed:       execAllowed,
			buildInfo:         resolveBuildInfo(cfg),
			fmEnabled:         cfg.MCP.FileManagerEnabled,
			fmRoot:            fmRoot,
			fmMaxUpload:       fmMax,
			fmThumbMaxBytes:   fmThumbMax,
			fmThumbSize:       fmThumbSize,
			dbEnabled:         cfg.MCP.DBEnabled,
			dbTimeout:         dbTimeout,
			dbMaxRows:         dbMaxRows,
			toolsExec:         cfg.MCP.Tools.Exec,
			toolsFileManager:  cfg.MCP.Tools.FileManager,
			toolsDB:           cfg.MCP.Tools.DB,
			toolsServiceCall:  cfg.MCP.Tools.ServiceCall,
			toolsSystem:       cfg.MCP.Tools.System,
			execAllowAll:      cfg.MCP.ExecAllowAll,
			execAllowShellOps: cfg.MCP.ExecAllowShellOps,
			execWorkdir:       strings.TrimSpace(cfg.MCP.ExecWorkdir),
			execDenyCommands:  execDeny,
			fileManagerDeny:   denyPaths,
			fileManagerReadOnly: cfg.MCP.FileManagerReadOnly,
			dbReadOnly:        cfg.MCP.DBReadOnly,
			serviceCallPaths:  cfg.MCP.ServiceCallAllowPaths,
			serviceCallMethods: serviceMethods,
			auditLogEnabled:   cfg.MCP.AuditLogEnabled,
			auditLogPath:      cfg.MCP.AuditLogPath,
			mcpLogLevel:       parseMCPLogLevel(cfg.MCP.LogLevel),
		}
		mcpSingletonMu.Lock()
		mcpSingleton = srv
		mcpSingletonMu.Unlock()
		return srv, nil
	})
}

func generateTempToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("failed to generate MCP token: %v", err))
	}
	return hex.EncodeToString(b)
}

func SetInitManager(m *InfraInitManager) {
	mcpSingletonMu.RLock()
	inst := mcpSingleton
	mcpSingletonMu.RUnlock()
	if inst != nil {
		inst.mu.Lock()
		inst.initManager = m
		inst.mu.Unlock()
		return
	}
	if comp, ok := GetGlobalRegistry().Get("mcp"); ok {
		if srv, ok := comp.(*MCPServer); ok {
			srv.mu.Lock()
			srv.initManager = m
			srv.mu.Unlock()
		}
	}
}

func SetServices(svcs []ServiceMeta) {
	mcpSingletonMu.RLock()
	inst := mcpSingleton
	mcpSingletonMu.RUnlock()
	if inst != nil {
		inst.mu.Lock()
		inst.services = svcs
		inst.mu.Unlock()
		return
	}
	if comp, ok := GetGlobalRegistry().Get("mcp"); ok {
		if srv, ok := comp.(*MCPServer); ok {
			srv.mu.Lock()
			srv.services = svcs
			srv.mu.Unlock()
		}
	}
}

type jsonRPCReq struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      *int64          `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type jsonRPCResp struct {
	JSONRPC string      `json:"jsonrpc"`
	ID      *int64      `json:"id"`
	Result  any         `json:"result,omitempty"`
	Error   *jsonRPCErr `json:"error,omitempty"`
}

type jsonRPCErr struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func isSSE(c echo.Context) bool {
	return strings.Contains(c.Request().Header.Get("Accept"), "text/event-stream")
}

func writeSSE(c echo.Context, payload any) error {
	c.Response().Header().Set("Content-Type", "text/event-stream")
	c.Response().Header().Set("Cache-Control", "no-cache")
	c.Response().Header().Set("Connection", "keep-alive")
	c.Response().WriteHeader(http.StatusOK)
	buf := sseBufPool.Get().(*bytes.Buffer)
	buf.Reset()
	defer sseBufPool.Put(buf)
	buf.WriteString("event: message\n")
	buf.WriteString("data: ")
	enc := json.NewEncoder(buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(payload); err != nil {
		return err
	}
	buf.WriteString("\n")
	_, err := c.Response().Write(buf.Bytes())
	return err
}

func writeSSEBatch(c echo.Context, payloads []jsonRPCResp) error {
	c.Response().Header().Set("Content-Type", "text/event-stream")
	c.Response().Header().Set("Cache-Control", "no-cache")
	c.Response().Header().Set("Connection", "keep-alive")
	c.Response().WriteHeader(http.StatusOK)
	for _, p := range payloads {
		buf := sseBufPool.Get().(*bytes.Buffer)
		buf.Reset()
		buf.WriteString("event: message\n")
		buf.WriteString("data: ")
		enc := json.NewEncoder(buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(p); err != nil {
			sseBufPool.Put(buf)
			return err
		}
		buf.WriteString("\n")
		_, err := c.Response().Write(buf.Bytes())
		sseBufPool.Put(buf)
		if err != nil {
			return err
		}
	}
	return nil
}

func (m *MCPServer) Handler() echo.HandlerFunc {
	return func(c echo.Context) error {
		origin := c.Request().Header.Get("Origin")
		reqHeaders := c.Request().Header.Get("Access-Control-Request-Headers")
		allowHeaders := "Content-Type, Accept, Authorization, MCP-Protocol-Version, X-MCP-Token, X-Requested-With"
		if reqHeaders != "" {
			allowHeaders = reqHeaders
		}
		c.Response().Header().Set("Access-Control-Allow-Methods", "POST, GET, DELETE, OPTIONS")
		c.Response().Header().Set("Access-Control-Allow-Headers", allowHeaders)
		c.Response().Header().Set("Access-Control-Max-Age", "86400")
		id := m.getIdentity()
		c.Response().Header().Set("X-MCP-Instance-ID", id.InstanceID)
		c.Response().Header().Set("X-MCP-Pod-Name", id.PodName)
		if origin != "" {
			if !m.isOriginAllowed(c) {
				if isSSE(c) {
					c.Response().Header().Set("Content-Type", "text/event-stream")
					_, _ = c.Response().Write([]byte("event: error\ndata: {\"code\":-32000,\"message\":\"Forbidden: Origin not allowed\"}\n\n"))
					return c.String(http.StatusForbidden, "")
				}
				return c.JSON(http.StatusForbidden, jsonRPCResp{
					JSONRPC: "2.0",
					Error:   &jsonRPCErr{Code: -32000, Message: "Forbidden: Origin not allowed"},
				})
			}
			c.Response().Header().Set("Access-Control-Allow-Origin", origin)
			c.Response().Header().Set("Vary", "Origin")
		} else {
			c.Response().Header().Set("Access-Control-Allow-Origin", "*")
		}
		if c.Request().Method == http.MethodOptions {
			return c.NoContent(http.StatusNoContent)
		}
		if c.Request().Method != http.MethodPost {
			if isSSE(c) {
				c.Response().Header().Set("Content-Type", "text/event-stream")
				c.Response().WriteHeader(http.StatusMethodNotAllowed)
				_, _ = c.Response().Write([]byte("event: error\ndata: {\"code\":-32601,\"message\":\"Method not allowed\"}\n\n"))
				return nil
			}
			return c.JSON(http.StatusMethodNotAllowed, jsonRPCResp{
				JSONRPC: "2.0",
				Error:   &jsonRPCErr{Code: -32601, Message: "Method not allowed"},
			})
		}
		clientIP := c.RealIP()
		if ok, retry := m.allowIP(clientIP); !ok {
			c.Response().Header().Set("Retry-After", fmt.Sprintf("%.0f", retry.Seconds()))
			return c.JSON(http.StatusTooManyRequests, jsonRPCResp{
				JSONRPC: "2.0",
				ID:      nil,
				Error:   &jsonRPCErr{Code: -32003, Message: fmt.Sprintf("Rate limit exceeded, retry after %ds", int(retry.Seconds())), Data: map[string]any{"retry_after": int(retry.Seconds()), "cooldown": int(m.rateLimitCooldown.Seconds())}},
			})
		}
		if m.token != "" {
			if !m.authenticate(c) {
				return c.JSON(http.StatusUnauthorized, jsonRPCResp{
					JSONRPC: "2.0",
					Error:   &jsonRPCErr{Code: -32603, Message: "Unauthorized"},
				})
			}
		}
		body, err := io.ReadAll(io.LimitReader(c.Request().Body, 300<<20))
		if err != nil {
			return c.JSON(http.StatusBadRequest, jsonRPCResp{
				JSONRPC: "2.0",
				Error:   &jsonRPCErr{Code: -32700, Message: "Parse error"},
			})
		}
		trimmed := bytes.TrimSpace(body)
		if len(trimmed) == 0 {
			return c.JSON(http.StatusBadRequest, jsonRPCResp{
				JSONRPC: "2.0",
				Error:   &jsonRPCErr{Code: -32700, Message: "Parse error"},
			})
		}
		isBatch := len(trimmed) > 0 && trimmed[0] == '['
		sse := isSSE(c)
		if isBatch {
			var batch []jsonRPCReq
			if err := json.Unmarshal(trimmed, &batch); err != nil {
				return c.JSON(http.StatusBadRequest, jsonRPCResp{
					JSONRPC: "2.0",
					Error:   &jsonRPCErr{Code: -32700, Message: "Parse error"},
				})
			}
			if len(batch) == 0 {
				return c.JSON(http.StatusBadRequest, jsonRPCResp{
					JSONRPC: "2.0",
					Error:   &jsonRPCErr{Code: -32600, Message: "Invalid Request: empty batch"},
				})
			}
			headerVersion := c.Request().Header.Get("MCP-Protocol-Version")
			if headerVersion == "" {
				headerVersion = c.Request().Header.Get("Mcp-Protocol-Version")
			}
			if headerVersion != "" && !slices.Contains(supportedMCPVersions, headerVersion) {
				return c.JSON(http.StatusBadRequest, jsonRPCResp{
					JSONRPC: "2.0",
					Error: &jsonRPCErr{
						Code:    -32022,
						Message: "Unsupported protocol version",
						Data:    map[string]any{"supported": supportedMCPVersions, "requested": headerVersion},
					},
				})
			}
			selectedVersion := headerVersion
			if selectedVersion == "" {
				selectedVersion = "2025-03-26"
			}
			c.Response().Header().Set("MCP-Protocol-Version", selectedVersion)
			if sse {
				c.Response().Header().Set("MCP-Protocol-Version", selectedVersion)
			}
			responses := make([]jsonRPCResp, 0, len(batch))
			for i := range batch {
				req := &batch[i]
				if req.JSONRPC != "2.0" || req.Method == "" {
					responses = append(responses, jsonRPCResp{JSONRPC: "2.0", ID: req.ID, Error: &jsonRPCErr{Code: -32600, Message: "Invalid Request"}})
					continue
				}
				if req.ID == nil {
					_ = m.route(req)
					continue
				}
				resp := m.route(req)
				responses = append(responses, resp)
			}
			if len(responses) == 0 {
				return c.NoContent(http.StatusAccepted)
			}
			if sse {
				return writeSSEBatch(c, responses)
			}
			return c.JSON(http.StatusOK, responses)
		}
		var req jsonRPCReq
		if err := json.Unmarshal(trimmed, &req); err != nil {
			return c.JSON(http.StatusBadRequest, jsonRPCResp{
				JSONRPC: "2.0",
				Error:   &jsonRPCErr{Code: -32700, Message: "Parse error"},
			})
		}
		if req.ID == nil {
			_ = m.route(&req)
			return c.NoContent(http.StatusAccepted)
		}
		headerVersion := c.Request().Header.Get("MCP-Protocol-Version")
		if headerVersion == "" {
			headerVersion = c.Request().Header.Get("Mcp-Protocol-Version")
		}
		bodyVersion := extractProtocolVersion(req.Params)
		requestedVersion := bodyVersion
		if requestedVersion == "" {
			requestedVersion = headerVersion
		}
		if headerVersion != "" && bodyVersion != "" && headerVersion != bodyVersion {
			return c.JSON(http.StatusBadRequest, jsonRPCResp{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &jsonRPCErr{Code: -32020, Message: fmt.Sprintf("Header mismatch: MCP-Protocol-Version header %q does not match body _meta protocolVersion %q", headerVersion, bodyVersion)},
			})
		}
		if requestedVersion == "" {
			requestedVersion = "2025-03-26"
		}
		if !slices.Contains(supportedMCPVersions, requestedVersion) {
			return c.JSON(http.StatusBadRequest, jsonRPCResp{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error: &jsonRPCErr{
					Code:    -32022,
					Message: "Unsupported protocol version",
					Data:    map[string]any{"supported": supportedMCPVersions, "requested": requestedVersion},
				},
			})
		}
		c.Response().Header().Set("MCP-Protocol-Version", requestedVersion)
		resp := m.route(&req)
		if resp.Error != nil && resp.Error.Code == -32601 && isModernVersion(requestedVersion) {
			if sse {
				c.Response().Header().Set("MCP-Protocol-Version", requestedVersion)
				return writeSSE(c, resp)
			}
			return c.JSON(http.StatusNotFound, resp)
		}
		if sse {
			return writeSSE(c, resp)
		}
		return c.JSON(http.StatusOK, resp)
	}
}

func isModernVersion(v string) bool { return v == "2026-07-28" || v == "2025-11-25" }

func extractProtocolVersion(params json.RawMessage) string {
	if len(params) == 0 {
		return ""
	}
	var tmp struct {
		Meta map[string]any `json:"_meta"`
	}
	if err := json.Unmarshal(params, &tmp); err != nil || tmp.Meta == nil {
		return ""
	}
	if v, ok := tmp.Meta["io.modelcontextprotocol/protocolVersion"].(string); ok {
		return v
	}
	return ""
}

func (m *MCPServer) authenticate(c echo.Context) bool {
	if token := extractRequestToken(c); token != "" {
		return token == m.token
	}
	return false
}

func extractRequestToken(c echo.Context) string {
	if auth := c.Request().Header.Get("Authorization"); auth != "" {
		const prefix = "Bearer "
		if len(auth) > len(prefix) && auth[:len(prefix)] == prefix {
			return strings.TrimSpace(auth[len(prefix):])
		}
		if strings.TrimSpace(auth) != "" {
			return strings.TrimSpace(auth)
		}
	}
	if header := c.Request().Header.Get("X-MCP-Token"); header != "" {
		return strings.TrimSpace(header)
	}
	if header := c.Request().Header.Get("X-Api-Key"); header != "" {
		return strings.TrimSpace(header)
	}
	q := c.QueryParams()
	for _, key := range []string{"token", "mcp_token", "mcpToken", "access_token", "api_key", "apiKey"} {
		if v := strings.TrimSpace(q.Get(key)); v != "" {
			if strings.HasPrefix(strings.ToLower(v), "bearer ") {
				v = strings.TrimSpace(v[7:])
			}
			return v
		}
	}
	return ""
}

func GetMCPToken() string {
	mcpSingletonMu.RLock()
	if mcpSingleton != nil && mcpSingleton.token != "" {
		t := mcpSingleton.token
		mcpSingletonMu.RUnlock()
		return t
	}
	mcpSingletonMu.RUnlock()
	if cfg, err := config.LoadConfig(); err == nil && cfg.MCP.Token != "" {
		return cfg.MCP.Token
	}
	return ""
}

func getEffectiveMCPToken() string {
	mcpSingletonMu.RLock()
	if mcpSingleton != nil && mcpSingleton.token != "" {
		t := mcpSingleton.token
		mcpSingletonMu.RUnlock()
		return t
	}
	mcpSingletonMu.RUnlock()
	if cfg, err := config.LoadConfig(); err == nil && cfg.MCP.Token != "" {
		return cfg.MCP.Token
	}
	return ""
}

func IsMCPAuthenticated(c echo.Context) bool {
	token := getEffectiveMCPToken()
	if token == "" {
		return false
	}
	if provided := extractRequestToken(c); provided != "" {
		return provided == token
	}
	return false
}

func RequireMCPAuth(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		if !IsMCPAuthenticated(c) {
			return c.JSON(http.StatusUnauthorized, map[string]any{"error": "Unauthorized: valid MCP token required (Authorization: Bearer <token> or X-MCP-Token or ?token=<token>)"})
		}
		return next(c)
	}
}

func (m *MCPServer) isOriginAllowed(c echo.Context) bool {
	origin := c.Request().Header.Get("Origin")
	if len(m.allowedOrigins) == 0 {
		return true
	}
	for _, o := range m.allowedOrigins {
		if o == "*" || o == origin || isWildcardOrigin(o, origin) {
			return true
		}
	}
	return false
}

func isWildcardOrigin(pattern, origin string) bool {
	idx := strings.Index(pattern, "*.")
	if idx < 0 {
		return false
	}
	suffix := pattern[idx+1:]
	return strings.HasSuffix(origin, suffix)
}

func (m *MCPServer) isRateLimitExcluded(ip string) bool {
	if _, ok := m.rateLimitExclude[ip]; ok {
		return true
	}
	if ip == "127.0.0.1" || ip == "::1" {
		if _, ok := m.rateLimitExclude["localhost"]; ok {
			return true
		}
	}
	hostOnly := ip
	if idx := strings.Index(ip, ":"); idx >= 0 && strings.Count(ip, ":") == 1 {
		hostOnly = ip[:idx]
	}
	if _, ok := m.rateLimitExclude[hostOnly]; ok {
		return true
	}
	return false
}

func (m *MCPServer) allowIP(ip string) (bool, time.Duration) {
	if !m.rateLimitEnabled {
		return true, 0
	}
	if ip == "" {
		ip = "unknown"
	}
	if m.isRateLimitExcluded(ip) {
		return true, 0
	}
	if m.rateLimitWindow <= 0 || m.rateLimitMax <= 0 {
		return true, 0
	}
	now := time.Now()
	m.ipMu.Lock()
	defer m.ipMu.Unlock()
	if m.ipStates == nil {
		m.ipStates = make(map[string]*ipState)
	}
	st, ok := m.ipStates[ip]
	if !ok {
		m.ipStates[ip] = &ipState{windowStart: now, count: 1}
		return true, 0
	}
	if !st.blockedUntil.IsZero() && now.Before(st.blockedUntil) {
		return false, time.Until(st.blockedUntil)
	}
	if !st.blockedUntil.IsZero() && now.After(st.blockedUntil) {
		st.blockedUntil = time.Time{}
		st.windowStart = now
		st.count = 1
		return true, 0
	}
	if now.Sub(st.windowStart) > m.rateLimitWindow {
		st.windowStart = now
		st.count = 1
		return true, 0
	}
	st.count++
	if st.count > m.rateLimitMax {
		st.blockedUntil = now.Add(m.rateLimitCooldown)
		return false, m.rateLimitCooldown
	}
	return true, 0
}

func (m *MCPServer) route(req *jsonRPCReq) jsonRPCResp {
	resp := jsonRPCResp{JSONRPC: "2.0", ID: req.ID}
	switch req.Method {
	case "initialize":
		resp.Result = m.handleInitialize()
	case "server/discover":
		resp.Result = m.handleDiscover()
	case "tools/list":
		resp.Result = m.handleToolsList()
	case "tools/call":
		resp.Result, resp.Error = m.handleToolsCall(req.Params)
	case "resources/list", "resources/templates/list":
		resp.Result = m.handleResourcesList()
	case "resources/read":
		resp.Result, resp.Error = m.handleResourcesRead(req.Params)
	case "prompts/list":
		resp.Result = map[string]any{"prompts": []any{}}
	case "prompts/get":
		resp.Error = &jsonRPCErr{Code: -32602, Message: "Prompt not found"}
	case "ping":
		resp.Result = map[string]any{}
	case "notifications/initialized", "notifications/cancelled", "notifications/progress":
	default:
		resp.Error = &jsonRPCErr{Code: -32601, Message: "Method not found: " + req.Method}
	}
	return resp
}

func (m *MCPServer) serverVersion() string {
	if v := m.appVersion; v != "" {
		return v
	}
	return "1.0"
}

func (m *MCPServer) handleInitialize() map[string]any {
	id := m.getIdentity()
	return map[string]any{
		"protocolVersion": mcpProtocolVersion,
		"capabilities":    map[string]any{"tools": map[string]any{}, "resources": map[string]any{}, "prompts": map[string]any{}},
		"serverInfo":      map[string]any{"name": "stackyrd", "version": m.serverVersion(), "instanceId": id.InstanceID},
		"_meta":           map[string]any{"io.stackyrd/instance": id},
	}
}

func (m *MCPServer) handleDiscover() map[string]any {
	id := m.getIdentity()
	return map[string]any{
		"supportedVersions": supportedMCPVersions,
		"capabilities":      map[string]any{"tools": map[string]any{}, "resources": map[string]any{}, "prompts": map[string]any{}},
		"_meta": map[string]any{
			"io.modelcontextprotocol/serverInfo": map[string]any{"name": "stackyrd", "version": m.serverVersion(), "instanceId": id.InstanceID},
			"io.stackyrd/instance":               id,
		},
		"instructions": "stackyrd MCP server exposes health, services, infra, and endpoint introspection tools.",
	}
}

func (m *MCPServer) handleToolsList() map[string]any {
	return map[string]any{"tools": m.toolDefs()}
}

func (m *MCPServer) handleResourcesList() map[string]any {
	return map[string]any{"resources": m.resourceDefs()}
}

func (m *MCPServer) resourceDefs() []map[string]any {
	resourceDefsOnce.Do(func() {
		resourceDefsCache = []map[string]any{
			{"uri": "stackyrd://dashboard", "name": "Stackyrd Dashboard", "description": "Full TUI sidebar snapshot: app, resources, services, infra, middleware, endpoints and uptime", "mimeType": "application/json"},
			{"uri": "stackyrd://resources", "name": "System Resources", "description": "CPU, RAM, goroutines, host, PID and memory as shown in TUI sidebar Resources section", "mimeType": "application/json"},
			{"uri": "stackyrd://services", "name": "Services", "description": "Service states (running/failed/disabled)", "mimeType": "application/json"},
			{"uri": "stackyrd://infra", "name": "Infrastructure", "description": "Infrastructure components and connection status", "mimeType": "application/json"},
			{"uri": "stackyrd://middleware", "name": "Middleware", "description": "Middleware enabled/disabled states", "mimeType": "application/json"},
			{"uri": "stackyrd://endpoints", "name": "Endpoints", "description": "All registered service endpoints", "mimeType": "application/json"},
			{"uri": "stackyrd://app", "name": "App Info", "description": "App name, version, env, port, uptime and start time", "mimeType": "application/json"},
			{"uri": "stackyrd://identity", "name": "Instance Identity", "description": "Pod identity: instance_id, pod_name, pod_ip, namespace, node, hostname, pid", "mimeType": "application/json"},
			{"uri": "stackyrd://cluster", "name": "Cluster", "description": "Cluster members (phase 1: local instance only; phase 2: Redis-aggregated)", "mimeType": "application/json"},
			{"uri": "stackyrd://memory", "name": "Memory Details", "description": "Detailed memory usage with visualization thresholds and scale for frontend gauges", "mimeType": "application/json"},
			{"uri": "stackyrd://goroutines", "name": "Goroutine Dump", "description": "All goroutines with id, function, state and stack trace for leak detection and visualization", "mimeType": "application/json"},
			{"uri": "stackyrd://config", "name": "Configuration", "description": "Raw config.yaml from embed afero fs (alias config.yaml) with parsed view", "mimeType": "application/json"},
			{"uri": "stackyrd://cron", "name": "Cron Jobs", "description": "Scheduled cron jobs with schedule, last/next run and pool status", "mimeType": "application/json"},
			{"uri": "stackyrd://build", "name": "Build Info", "description": "Build metadata: version, Go version, OS/arch, VCS revision and build time", "mimeType": "application/json"},
			{"uri": "stackyrd://fs", "name": "Filesystem Root", "description": "Filesystem listing at filemanager root (same as filemanager action=list path=.)", "mimeType": "application/json"},
			{"uri": "stackyrd://svc", "name": "Service Proxy", "description": "Proxyable running services (same as stackyrd_service_call discovery)", "mimeType": "application/json"},
			{"uri": "stackyrd://db", "name": "Databases", "description": "Postgres/Mongo/Redis connection status (same as db action=status)", "mimeType": "application/json"},
		}
	})
	return resourceDefsCache
}

func (m *MCPServer) handleResourcesRead(params json.RawMessage) (any, *jsonRPCErr) {
	var p struct {
		URI string `json:"uri"`
	}
	if err := json.Unmarshal(params, &p); err != nil || p.URI == "" {
		return nil, &jsonRPCErr{Code: -32602, Message: "Missing resource uri"}
	}
	var data string
	switch p.URI {
	case "stackyrd://dashboard":
		if !m.toolEnabled("stackyrd_dashboard") {
			return nil, &jsonRPCErr{Code: -32603, Message: "resource disabled: stackyrd://dashboard — enable mcp.tools.system"}
		}
		data = m.toolDashboard()
	case "stackyrd://resources":
		if !m.toolEnabled("stackyrd_resources") {
			return nil, &jsonRPCErr{Code: -32603, Message: "resource disabled: stackyrd://resources — enable mcp.tools.system"}
		}
		data = m.toolResources()
	case "stackyrd://services":
		data = m.toolServices()
	case "stackyrd://infra":
		data = m.toolInfra()
	case "stackyrd://middleware":
		data = m.toolMiddleware()
	case "stackyrd://endpoints":
		data = m.toolEndpoints()
	case "stackyrd://app":
		if !m.toolEnabled("stackyrd_app") {
			return nil, &jsonRPCErr{Code: -32603, Message: "resource disabled: stackyrd://app — enable mcp.tools.system"}
		}
		data = m.toolAppInfo()
	case "stackyrd://identity":
		if !m.toolEnabled("stackyrd_identity") {
			return nil, &jsonRPCErr{Code: -32603, Message: "resource disabled: stackyrd://identity — enable mcp.tools.system"}
		}
		data = m.toolIdentity()
	case "stackyrd://cluster":
		if !m.toolEnabled("stackyrd_cluster") {
			return nil, &jsonRPCErr{Code: -32603, Message: "resource disabled: stackyrd://cluster — enable mcp.tools.system"}
		}
		data = m.toolCluster()
	case "stackyrd://memory":
		if !m.toolEnabled("stackyrd_memory") {
			return nil, &jsonRPCErr{Code: -32603, Message: "resource disabled: stackyrd://memory — enable mcp.tools.system"}
		}
		data = m.toolMemory()
	case "stackyrd://goroutines":
		if !m.toolEnabled("stackyrd_goroutines") {
			return nil, &jsonRPCErr{Code: -32603, Message: "resource disabled: stackyrd://goroutines — enable mcp.tools.system"}
		}
		data = m.toolGoroutines()
	case "stackyrd://config":
		if !m.toolEnabled("stackyrd_config") {
			return nil, &jsonRPCErr{Code: -32603, Message: "resource disabled: stackyrd://config — enable mcp.tools.system"}
		}
		data = m.toolConfig()
	case "stackyrd://cron":
		if !m.toolEnabled("stackyrd_cron") {
			return nil, &jsonRPCErr{Code: -32603, Message: "resource disabled: stackyrd://cron — enable mcp.tools.system"}
		}
		data = m.toolCron()
	case "stackyrd://build":
		if !m.toolEnabled("stackyrd_build") {
			return nil, &jsonRPCErr{Code: -32603, Message: "resource disabled: stackyrd://build — enable mcp.tools.system"}
		}
		data = m.toolBuild()
	case "stackyrd://fs", "stackyrd://fs/":
		if !m.toolEnabled("stackyrd_filemanager") {
			return nil, &jsonRPCErr{Code: -32603, Message: "resource disabled: stackyrd://fs — enable mcp.tools.filemanager"}
		}
		data = m.toolFileManager(map[string]any{"action": "list", "path": "."})
	case "stackyrd://svc":
		if !m.toolEnabled("stackyrd_service_call") {
			return nil, &jsonRPCErr{Code: -32603, Message: "resource disabled: stackyrd://svc — enable mcp.tools.service_call"}
		}
		data = m.toolServiceProxyList()
	case "stackyrd://db":
		if !m.toolEnabled("stackyrd_db") {
			return nil, &jsonRPCErr{Code: -32603, Message: "resource disabled: stackyrd://db — enable mcp.tools.db"}
		}
		data, _ = m.toolDB(map[string]any{"action": "status"})
	default:
		if strings.HasPrefix(p.URI, "stackyrd://svc/") {
			if !m.toolEnabled("stackyrd_service_call") {
				return nil, &jsonRPCErr{Code: -32603, Message: "resource disabled: stackyrd://svc — enable mcp.tools.service_call"}
			}
			svcData, svcErr := m.toolServiceProxyResource(p.URI)
			if svcErr != nil {
				return nil, svcErr
			}
			data = svcData
		} else if strings.HasPrefix(p.URI, "stackyrd://fs/") {
			if !m.toolEnabled("stackyrd_filemanager") {
				return nil, &jsonRPCErr{Code: -32603, Message: "resource disabled: stackyrd://fs — enable mcp.tools.filemanager"}
			}
			rel := strings.TrimPrefix(p.URI, "stackyrd://fs/")
			if rel == "" {
				rel = "."
			}
			data = m.toolFileManager(map[string]any{"action": "list", "path": rel})
		} else {
			return nil, &jsonRPCErr{Code: -32602, Message: "Resource not found: " + p.URI}
		}
	}
	return map[string]any{
		"contents": []map[string]any{{"uri": p.URI, "mimeType": "application/json", "text": data}},
	}, nil
}

func (m *MCPServer) toolDefs() []ToolDef {
	if m.toolDefsCache == nil {
		m.mu.Lock()
		if m.toolDefsCache == nil {
			m.toolDefsCache = m.buildToolDefs()
		}
		m.mu.Unlock()
	}
	return m.toolDefsCache
}

func (m *MCPServer) buildToolDefs() []ToolDef {
	eff := m.resolveEffective()
	defs := []ToolDef{
		{Name: "stackyrd_health", Description: "Get stackyrd infrastructure initialization status and overall progress.", InputSchema: emptySchema()},
		{Name: "stackyrd_services", Description: "List all registered services with their run state, wire name, and endpoints.", InputSchema: emptySchema()},
		{Name: "stackyrd_infra", Description: "List all infrastructure components and their connection status.", InputSchema: emptySchema()},
		{Name: "stackyrd_infra_detail", Description: "Get the full status map of one infrastructure component by name.", InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"name": map[string]any{"type": "string", "description": "Component name, e.g. redis"},
			},
			"required": []string{"name"},
		}},
		{Name: "stackyrd_endpoints", Description: "List all registered service endpoints.", InputSchema: emptySchema()},
	}
	system := []ToolDef{
		{Name: "stackyrd_uptime", Description: "Get server uptime, start time and uptime seconds.", InputSchema: emptySchema()},
		{Name: "stackyrd_resources", Description: "Get system resources (CPU, RAM, goroutines, host, PID, memory) as in TUI sidebar Resources.", InputSchema: emptySchema()},
		{Name: "stackyrd_middleware", Description: "List all middleware with enabled/disabled states.", InputSchema: emptySchema()},
		{Name: "stackyrd_dashboard", Description: "Get full dashboard snapshot (app, resources, services, infra, middleware, endpoints, uptime) mirroring TUI sidebar.", InputSchema: emptySchema()},
		{Name: "stackyrd_app", Description: "Get app info (name, version, env, port, uptime).", InputSchema: emptySchema()},
		{Name: "stackyrd_identity", Description: "Get this pod's instance identity (instance_id, pod_name, pod_ip, namespace, node, hostname, pid).", InputSchema: emptySchema()},
		{Name: "stackyrd_cluster", Description: "List cluster members (currently local instance only; future Redis-aggregated).", InputSchema: emptySchema()},
		{Name: "stackyrd_memory", Description: "Get detailed memory usage with visualization thresholds and scale (system, app heap, gauge).", InputSchema: emptySchema()},
		{Name: "stackyrd_goroutines", Description: "Dump all goroutines with id, function, state and full stack trace for leak detection and visualization.", InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"filter": map[string]any{"type": "string", "description": "Optional case-insensitive substring filter on function or state (e.g. 'chan', 'net/http')."},
				"limit":  map[string]any{"type": "integer", "description": "Max goroutines to return (default 500, 0 = unlimited)."},
			},
		}},
		{Name: "stackyrd_config", Description: "Read config.yaml from embed afero fs (alias config.yaml) — raw YAML + parsed view. Sensitive values are redacted.", InputSchema: emptySchema()},
		{Name: "stackyrd_cron", Description: "List all cron jobs with schedule, last/next run and pool status.", InputSchema: emptySchema()},
		{Name: "stackyrd_cron_trigger", Description: "Trigger a cron job immediately by name or id (async).", InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"name": map[string]any{"type": "string", "description": "Job name (e.g. 'cleanup') — case-insensitive substring match."},
				"id":   map[string]any{"type": "integer", "description": "Job ID (takes precedence over name if set)."},
			},
		}},
		{Name: "stackyrd_build", Description: "Get build info: version, Go version, OS/arch, VCS revision and build time.", InputSchema: emptySchema()},
		{Name: "stackyrd_system_control", Description: "Safe runtime control: gc (force Go GC) or clear_cache (invalidate MCP dashboard/resources/memory/config/goroutine caches). Requires mcp.tools.system.", InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action": map[string]any{"type": "string", "enum": []string{"gc", "clear_cache"}, "description": "gc = runtime.GC + mem snapshot; clear_cache = drop MCP internal caches"},
			},
			"required": []string{"action"},
		}},
	}
	if eff.toolsSystem {
		defs = append(defs, system...)
	}
	if eff.toolsExec || eff.execEnabled {
		defs = append(defs, ToolDef{
			Name: "stackyrd_exec", Description: "Execute a command and return stdout/stderr (requires mcp.tools.exec or mcp.exec_enabled, token auth, allowlist + timeout). Shell operators and high-risk commands are denied by default.", InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"command": map[string]any{"type": "string", "description": "Command to run (argv, not shell by default)."},
					"stdin":   map[string]any{"type": "string", "description": "Optional stdin piped to command."},
					"input":   map[string]any{"type": "string", "description": "Alias for stdin."},
					"args":    map[string]any{"type": "array", "description": "Command arguments.", "items": map[string]any{"type": "string"}},
					"timeout": map[string]any{"type": "integer", "description": "Timeout seconds (1-60, default from config mcp.exec_timeout)."},
					"workdir": map[string]any{"type": "string", "description": "Working directory (default mcp.exec_workdir)."},
				},
				"required": []string{"command"},
			},
		})
	}
	if eff.toolsFileManager || eff.fmEnabled {
		defs = append(defs, ToolDef{
			Name: "stackyrd_filemanager", Description: "Filesystem manager: list/read/write/mkdir/stat/delete/upload/download/thumbnail/rename within mcp.filemanager_root. Sensitive paths are denied.", InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action":        map[string]any{"type": "string", "enum": []string{"list", "read", "write", "mkdir", "stat", "delete", "upload", "download", "thumbnail", "rename"}, "description": "Operation"},
					"path":          map[string]any{"type": "string", "description": "Relative path within filemanager root (e.g. '.', 'uploads/img.png', 'a/b/c.txt')"},
					"dest":          map[string]any{"type": "string", "description": "Destination path for rename/move"},
					"content":       map[string]any{"type": "string", "description": "Text content for write, or base64 for upload/download"},
					"encoding":      map[string]any{"type": "string", "enum": []string{"text", "base64"}, "description": "Encoding for content (default text for read/write, base64 for upload/download)"},
					"mkdir_parents": map[string]any{"type": "boolean", "description": "Create parent directories for mkdir/write"},
					"recursive":     map[string]any{"type": "boolean", "description": "Recursive delete"},
					"size":          map[string]any{"type": "integer", "description": "Thumbnail size px (default from config, 32-512)"},
				},
				"required": []string{"action", "path"},
			},
		})
	}
	if eff.toolsDB || eff.dbEnabled {
		defs = append(defs, ToolDef{
			Name: "stackyrd_db", Description: "Query connected databases (reads) and, when mcp.db_read_only=false, writes. Raw SQL is classified; mutating DDL/DML rejected for pg_query.", InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action":      map[string]any{"type": "string", "enum": []string{"status", "pg_query", "pg_exec", "mongo_find", "mongo_collections", "mongo_write", "redis_get", "redis_scan", "redis_write"}, "description": "Operation"},
					"connection":  map[string]any{"type": "string", "description": "Named pg/mongo connection (default: default connection)"},
					"sql":         map[string]any{"type": "string", "description": "Raw SQL: single SELECT/WITH/EXPLAIN statement for pg_query"},
					"collection":  map[string]any{"type": "string", "description": "Mongo collection name"},
					"filter":      map[string]any{"type": "string", "description": "Mongo filter as JSON object (default {})"},
					"document":    map[string]any{"type": "string", "description": "Mongo insert_one document as JSON object"},
					"update":      map[string]any{"type": "string", "description": "Mongo update_one/update_many update doc as JSON object"},
					"op":          map[string]any{"type": "string", "enum": []string{"insert_one", "update_one", "update_many", "delete_one", "delete_many", "set", "delete"}, "description": "Write op for mongo_write / redis_write"},
					"key":         map[string]any{"type": "string", "description": "Redis key"},
					"value":       map[string]any{"type": "string", "description": "Redis set value"},
					"ttl_seconds": map[string]any{"type": "integer", "description": "Redis set TTL seconds (0 = persistent)"},
					"pattern":     map[string]any{"type": "string", "description": "Redis scan pattern (default *)"},
					"limit":       map[string]any{"type": "integer", "description": "Max rows/docs/keys (default 50, capped by mcp.db_max_rows)"},
				},
				"required": []string{"action"},
			},
		})
	}
	if eff.toolsServiceCall {
		defs = append(defs, ToolDef{
			Name: "stackyrd_service_call", Description: "Call a registered running service via internal loopback. Requires mcp.tools.service_call; path/method allowlisted; credentials stripped.", InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"service": map[string]any{"type": "string", "description": "Service wire_name or Name, e.g. 'hello-service'"},
					"method":  map[string]any{"type": "string", "enum": []string{"GET", "POST", "PUT", "PATCH", "DELETE"}, "description": "HTTP method (default GET)"},
					"path":    map[string]any{"type": "string", "description": "Sub-path appended to service endpoint, e.g. '/' or '/123'"},
					"query":   map[string]any{"type": "string", "description": "Raw query string without leading '?', e.g. 'a=1&b=2'"},
					"body":    map[string]any{"type": "string", "description": "JSON string for POST/PUT/PATCH"},
				},
				"required": []string{"service"},
			},
		})
	}
	return defs
}

func (m *MCPServer) resolveEffected() *MCPServer {
	return m.resolveEffective()
}

func emptySchema() map[string]any {
	return map[string]any{"type": "object", "properties": map[string]any{}}
}

type callParams struct {
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments"`
}

func (m *MCPServer) handleToolsCall(params json.RawMessage) (map[string]any, *jsonRPCErr) {
	var cp callParams
	if len(params) > 0 {
		if err := json.Unmarshal(params, &cp); err != nil {
			return toolResult(`{"error":"invalid tool call arguments"}`, true), nil
		}
	}
	if cp.Name != "" && !m.toolEnabled(cp.Name) {
		return nil, &jsonRPCErr{Code: -32603, Message: "tool disabled: " + cp.Name + " — enable via mcp.tools.<name> in config.yaml"}
	}
	var text string
	var isErr bool
	var action string
	if cp.Arguments != nil {
		action = argString(cp.Arguments, "action")
		if action == "" {
			switch cp.Name {
			case "stackyrd_exec":
				action = "exec"
			case "stackyrd_filemanager":
				action = argString(cp.Arguments, "action")
			case "stackyrd_db":
				action = argString(cp.Arguments, "action")
			case "stackyrd_service_call":
				action = argString(cp.Arguments, "method") + " " + argString(cp.Arguments, "path")
			case "stackyrd_system_control":
				action = argString(cp.Arguments, "action")
			}
		}
	}
	switch cp.Name {
	case "stackyrd_health":
		text = m.toolHealth()
	case "stackyrd_services":
		text = m.toolServices()
	case "stackyrd_infra":
		text = m.toolInfra()
	case "stackyrd_infra_detail":
		text = m.toolInfraDetail(argString(cp.Arguments, "name"))
	case "stackyrd_endpoints":
		text = m.toolEndpoints()
	case "stackyrd_uptime":
		text = m.toolUptime()
	case "stackyrd_resources":
		text = m.toolResources()
	case "stackyrd_middleware":
		text = m.toolMiddleware()
	case "stackyrd_dashboard":
		text = m.toolDashboard()
	case "stackyrd_app":
		text = m.toolAppInfo()
	case "stackyrd_identity":
		text = m.toolIdentity()
	case "stackyrd_cluster":
		text = m.toolCluster()
	case "stackyrd_memory":
		text = m.toolMemory()
	case "stackyrd_goroutines":
		filter := argString(cp.Arguments, "filter")
		limit := 500
		if v, ok := cp.Arguments["limit"]; ok {
			switch n := v.(type) {
			case float64:
				limit = int(n)
			case int:
				limit = n
			case int64:
				limit = int(n)
			}
			if limit < 0 {
				limit = 0
			}
			if limit > 2000 {
				limit = 2000
			}
		}
		text = m.toolGoroutinesFiltered(filter, limit)
	case "stackyrd_config":
		text = m.toolConfig()
	case "stackyrd_cron":
		text = m.toolCron()
	case "stackyrd_cron_trigger":
		text = m.toolCronTrigger(cp.Arguments)
	case "stackyrd_build":
		text = m.toolBuild()
	case "stackyrd_exec":
		text, isErr = m.toolExec(cp.Arguments)
	case "stackyrd_filemanager":
		text, isErr = m.toolFileManagerResult(cp.Arguments)
	case "stackyrd_system_control":
		text, isErr = m.toolSystemControl(cp.Arguments)
	case "stackyrd_service_call":
		text, isErr = m.toolServiceProxy(cp.Arguments)
	case "stackyrd_db":
		text, isErr = m.toolDB(cp.Arguments)
	default:
		text = fmt.Sprintf(`{"error":"unknown tool: %s"}`, cp.Name)
		isErr = true
	}
	m.auditLog(cp.Name, action, cp.Arguments, func() error {
		if isErr {
			return fmt.Errorf("%s", text)
		}
		return nil
	}())
	return toolResult(text, isErr), nil
}

func toolResult(text string, isErr bool) map[string]any {
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": text}},
		"isError": isErr,
	}
}

func argString(args map[string]any, key string) string {
	if v, ok := args[key].(string); ok {
		return v
	}
	return ""
}

func marshalJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf(`{"error":%q}`, err.Error())
	}
	return string(b)
}

// toolEnabled reports whether a tool is advertised/executable. Tier-A spec tools
// are always enabled; privileged tools require their mcp.tools.* flag (or the
// legacy master-toggle fallback where applicable).
func (m *MCPServer) toolEnabled(tool string) bool {
	eff := m.resolveEffective()
	switch tool {
	case "stackyrd_exec":
		return eff.toolsExec || eff.execEnabled
	case "stackyrd_filemanager":
		return eff.toolsFileManager || eff.fmEnabled
	case "stackyrd_db":
		return eff.toolsDB || eff.dbEnabled
	case "stackyrd_service_call":
		return eff.toolsServiceCall
	case "stackyrd_system_control", "stackyrd_identity", "stackyrd_cluster", "stackyrd_memory",
		"stackyrd_goroutines", "stackyrd_config", "stackyrd_cron", "stackyrd_cron_trigger", "stackyrd_build":
		return eff.toolsSystem
	default:
		return true
	}
}

var auditRedactKeys = map[string]bool{"command": true, "sql": true, "content": true, "body": true}

const auditRedactLen = 120

var configRedactKeys = map[string]bool{
	"token": true, "secret": true, "password": true, "api_key": true,
	"secret_access_key": true, "access_key_id": true, "uri": true,
}

func redactConfig(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			if configRedactKeys[k] {
				out[k] = "<redacted>"
				continue
			}
			out[k] = redactConfig(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = redactConfig(val)
		}
		return out
	default:
		return v
	}
}

func redactArgs(args map[string]any) map[string]any {
	if args == nil {
		return nil
	}
	out := make(map[string]any, len(args))
	for k, v := range args {
		if auditRedactKeys[k] {
			s, _ := v.(string)
			if s == "" {
				out[k] = v
				continue
			}
			if len(s) > auditRedactLen {
				out[k] = s[:auditRedactLen] + "...<redacted>"
			} else {
				out[k] = s
			}
			continue
		}
		out[k] = v
	}
	return out
}

func (m *MCPServer) auditLog(tool, action string, args map[string]any, err error) {
	eff := m.resolveEffective()
	if eff == nil || !eff.auditLogEnabled {
		return
	}
	l := eff.logger
	if l == nil {
		return
	}
	keyvals := []any{"tool", tool, "action", action, "success", err == nil}
	if err != nil {
		keyvals = append(keyvals, "error", err.Error())
	}
	keyvals = append(keyvals, "args", redactArgs(args))
	eventLevel := logLevelInfo
	if err != nil {
		eventLevel = logLevelError
	}
	if !eff.shouldLog(eventLevel) {
		return
	}
	if err != nil {
		l.Error("mcp tool call", nil, keyvals...)
	} else {
		l.Info("mcp tool call", keyvals...)
	}
}

func (m *MCPServer) shouldLog(level int) bool {
	eff := m.resolveEffective()
	if eff == nil {
		return level >= logLevelError
	}
	return level >= eff.mcpLogLevel
}

func parseMCPLogLevel(s string) int {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "verbose", "debug":
		return logLevelDebug
	case "info":
		return logLevelInfo
	case "warn", "warning":
		return logLevelWarn
	case "error":
		return logLevelError
	default:
		return logLevelError
	}
}
