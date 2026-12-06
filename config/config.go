package config

import (
	"errors"
	"fmt"
	"os"
	"stackyrd/pkg/utils"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/spf13/viper"
)

// cache control for config reloading
var (
	configCache     *Config
	configCacheMu   sync.RWMutex
	configCacheTime time.Time
	configCacheTTL  = 5 * time.Minute
	viperMu         sync.Mutex // serializes global-viper mutations across goroutines

	saveThemeMu       sync.Mutex
	saveThemeLast     time.Time
	saveThemeDebounce = 100 * time.Millisecond

	watchOnce sync.Once
	watchErr  error

	hotReloadDisabled atomic.Bool

	watchersMu sync.RWMutex
	watchers   []func(*Config)
)

func setupViperDefaults() {
	viper.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	viper.AutomaticEnv()

	viper.SetDefault("app.theme", "default")

	viper.SetDefault("app.name", "Golang App")
	viper.SetDefault("app.env", "development")
	viper.SetDefault("app.banner_path", "banner.txt")
	viper.SetDefault("app.startup_delay", 15)
	viper.SetDefault("app.quiet_startup", true)
	viper.SetDefault("app.enable_tui", false)
	viper.SetDefault("app.tui.sidebar_min_width", 135)
	viper.SetDefault("app.tui.sidebar_min_height", 42)
	viper.SetDefault("server.port", "8080")
	viper.SetDefault("server.services_endpoint", "/api/v1")
	viper.SetDefault("auth.type", "none")

	viper.SetDefault("swagger.enabled", false)
	viper.SetDefault("swagger.base_path", "/swagger")
	viper.SetDefault("swagger.basic_auth.username", "")
	viper.SetDefault("swagger.basic_auth.password", "")
	viper.SetDefault("swagger.basic_auth.password_hash", "")
	viper.SetDefault("metrics.enabled", false)
	viper.SetDefault("metrics.path", "/metrics")
	viper.SetDefault("tracing.enabled", false)
	viper.SetDefault("tracing.endpoint", "localhost:4318")
	viper.SetDefault("tracing.insecure", true)
	viper.SetDefault("tracing.sample_ratio", 1.0)
	viper.SetDefault("tracing.service_name", "")
	viper.SetDefault("tracing.logs_enabled", true)
	viper.SetDefault("mcp.enabled", false)
	viper.SetDefault("mcp.endpoint", "/mcp")
	viper.SetDefault("mcp.token", "")
	viper.SetDefault("mcp.allowed_origins", []string{})
	viper.SetDefault("mcp.rate_limit_enabled", false)
	viper.SetDefault("mcp.rate_limit_ip", 100)
	viper.SetDefault("mcp.rate_limit_time", 60)
	viper.SetDefault("mcp.rate_limit_cooldowntime", 300)
	viper.SetDefault("mcp.rate_limit_excludeip", []string{"127.0.0.1", "::1", "localhost"})
	viper.SetDefault("mcp.exec_enabled", false)
	viper.SetDefault("mcp.exec_timeout", 10)
	viper.SetDefault("mcp.exec_max_output", 65536)
	viper.SetDefault("mcp.exec_allowed_commands", []string{})
	viper.SetDefault("mcp.exec_allow_all", false)
	viper.SetDefault("mcp.exec_allow_shell_ops", false)
	viper.SetDefault("mcp.exec_workdir", ".")
	viper.SetDefault("mcp.exec_deny_commands", []string{"rm", "mv", "curl", "wget", "nc", "ncat", "python", "python3", "node", "ruby", "perl", "php", "sh", "bash", "zsh", "dash", "su", "sudo", "doas", "chmod", "chown", "dd", "mkfs", "mount", "umount", "iptables", "docker", "kubectl", "ssh", "scp", "rsync"})
	viper.SetDefault("mcp.filemanager_enabled", true)
	viper.SetDefault("mcp.filemanager_root", "var/mcp_filemanager")
	viper.SetDefault("mcp.filemanager_max_upload", 20971520)
	viper.SetDefault("mcp.filemanager_thumbnail_max_bytes", 10485760)
	viper.SetDefault("mcp.filemanager_thumbnail_size", 256)
	viper.SetDefault("mcp.filemanager_deny_paths", []string{".env", "config.yaml", "config.yml", "*.key", "*.pem", "*.p12", "*.jks", "secrets/", "dist/", "logs/", ".git/", "node_modules/"})
	viper.SetDefault("mcp.filemanager_read_only", false)
	viper.SetDefault("mcp.tools.exec", false)
	viper.SetDefault("mcp.tools.filemanager", false)
	viper.SetDefault("mcp.tools.db", false)
	viper.SetDefault("mcp.tools.service_call", false)
	viper.SetDefault("mcp.tools.system", false)
	viper.SetDefault("mcp.db_enabled", false)
	viper.SetDefault("mcp.db_timeout", 10)
	viper.SetDefault("mcp.db_read_only", true)
	viper.SetDefault("mcp.db_max_rows", 100)
	viper.SetDefault("mcp.service_call_allow_paths", []string{})
	viper.SetDefault("mcp.service_call_allow_methods", []string{"GET"})
	viper.SetDefault("mcp.audit_log_enabled", true)
	viper.SetDefault("mcp.audit_log_path", "logs/mcp_audit.log")
	viper.SetDefault("mcp.log_level", "error")
	viper.SetDefault("audit.skip_paths", []string{"/health", "/health/dependencies"})
	viper.SetDefault("websocket.enabled", false)
	viper.SetDefault("websocket.path", "/api/v1/ws")
	viper.SetDefault("websocket.secure_only", true)
	viper.SetDefault("websocket.allow_legacy", false)
	viper.SetDefault("websocket.require_signature", true)
	viper.SetDefault("websocket.read_buffer_size", 65536)
	viper.SetDefault("websocket.write_buffer_size", 65536)
	viper.SetDefault("websocket.max_message_size", 1048576)
	viper.SetDefault("websocket.ping_interval", "30s")
	viper.SetDefault("websocket.pong_wait", "60s")
	viper.SetDefault("websocket.write_wait", "10s")
	viper.SetDefault("websocket.nonce_ttl", "5m")
	viper.SetDefault("websocket.crypto_provider", "ed25519")
	viper.SetDefault("websocket.identity_registry_file", "certs/agents.json")
	viper.SetDefault("websocket.enrollment_enabled", true)
	viper.SetDefault("websocket.mtls.enabled", false)
	viper.SetDefault("websocket.proxy.enabled", false)
	viper.SetDefault("websocket.proxy.cert_header", "X-SSL-Client-Cert")
	viper.SetDefault("websocket.proxy.identity_header", "X-SSL-Client-Subject")
}

type Config struct {
	App        AppConfig        `mapstructure:"app"`
	Server     ServerConfig     `mapstructure:"server"`
	Services   ServicesConfig   `mapstructure:"services"`
	Middleware MiddlewareConfig `mapstructure:"middleware"`
	Auth       AuthConfig       `mapstructure:"auth"`
	Swagger    SwaggerConfig    `mapstructure:"swagger"`
	MCP        MCPConfig        `mapstructure:"mcp"`
	Metrics    MetricsConfig    `mapstructure:"metrics"`
	Cron       CronConfig       `mapstructure:"cron"`
	Encryption EncryptionConfig `mapstructure:"encryption"`
	Tracing    TracingConfig    `mapstructure:"tracing"`
	Log        LogConfig        `mapstructure:"log"`
	Audit      AuditConfig      `mapstructure:"audit"`
	Websocket  WebsocketConfig  `mapstructure:"websocket"`
}

type TracingConfig struct {
	Enabled     bool    `mapstructure:"enabled"`
	Endpoint    string  `mapstructure:"endpoint"`
	Insecure    bool    `mapstructure:"insecure"`
	SampleRatio float64 `mapstructure:"sample_ratio"`
	ServiceName string  `mapstructure:"service_name"`
	LogsEnabled bool    `mapstructure:"logs_enabled"`
}

type LogConfig struct {
	Enabled       bool   `mapstructure:"enabled"`
	Path          string `mapstructure:"path"`
	Filename      string `mapstructure:"filename"`
	MaxFiles      int    `mapstructure:"max_files"`
	MaxAgeHours   int    `mapstructure:"max_age_hours"`
	MaxSizeMB     int    `mapstructure:"max_size_mb"`
	Compress      bool   `mapstructure:"compress"`
	CompressAfter int    `mapstructure:"compress_after"`
}

type AuditConfig struct {
	SkipPaths []string `mapstructure:"skip_paths"`
}

// WebsocketConfig holds secure WebSocket server-agent communication settings.
type WebsocketConfig struct {
	Enabled           bool           `mapstructure:"enabled"`
	Path              string         `mapstructure:"path"`
	SecureOnly        bool           `mapstructure:"secure_only"`
	AllowLegacy       bool           `mapstructure:"allow_legacy"`
	RequireSignature  bool           `mapstructure:"require_signature"`
	ReadBufferSize    int            `mapstructure:"read_buffer_size"`
	WriteBufferSize   int            `mapstructure:"write_buffer_size"`
	MaxMessageSize    int64          `mapstructure:"max_message_size"`
	PingInterval      string         `mapstructure:"ping_interval"`
	PongWait          string         `mapstructure:"pong_wait"`
	WriteWait         string         `mapstructure:"write_wait"`
	NonceTTL          string         `mapstructure:"nonce_ttl"`
	CryptoProvider    string         `mapstructure:"crypto_provider"`
	IdentityRegistry  string         `mapstructure:"identity_registry_file"`
	EnrollmentEnabled bool           `mapstructure:"enrollment_enabled"`
	MTLS              WebsocketMTLS  `mapstructure:"mtls"`
	Proxy             WebsocketProxy `mapstructure:"proxy"`
}

// WebsocketMTLS configures mutual TLS for WebSocket connections.
type WebsocketMTLS struct {
	Enabled      bool   `mapstructure:"enabled" json:"-"`
	CAFile       string `mapstructure:"ca_file" json:"-"`
	CertFile     string `mapstructure:"cert_file" json:"-"`
	KeyFile      string `mapstructure:"key_file" json:"-"`
	ClientCAFile string `mapstructure:"client_ca_file" json:"-"`
}

// WebsocketProxy configures reverse-proxy forwarded identity headers.
type WebsocketProxy struct {
	Enabled        bool   `mapstructure:"enabled"`
	CertHeader     string `mapstructure:"cert_header"`
	IdentityHeader string `mapstructure:"identity_header"`
}

// MiddlewareConfig is a dynamic map of middleware names to their enabled status.
type MiddlewareConfig map[string]bool

// IsEnabled checks if a middleware is enabled. Returns true by default if not specified.
func (m MiddlewareConfig) IsEnabled(middlewareName string) bool {
	if enabled, exists := m[middlewareName]; exists {
		return enabled
	}
	return true // Default to enabled if not specified
}

type MCPConfig struct {
	Enabled                      bool     `mapstructure:"enabled"`
	Endpoint                     string   `mapstructure:"endpoint"`
	Token                        string   `mapstructure:"token" json:"-"`
	AllowedOrigins               []string `mapstructure:"allowed_origins"`
	RateLimitEnabled             bool     `mapstructure:"rate_limit_enabled"`
	RateLimitIP                  int      `mapstructure:"rate_limit_ip"`
	RateLimitTime                int      `mapstructure:"rate_limit_time"`
	RateLimitCooldownTime        int      `mapstructure:"rate_limit_cooldowntime"`
	RateLimitExcludeIP           []string `mapstructure:"rate_limit_excludeip"`
	ExecEnabled                  bool     `mapstructure:"exec_enabled"`
	ExecTimeout                  int      `mapstructure:"exec_timeout"`
	ExecMaxOutput                int      `mapstructure:"exec_max_output"`
	ExecAllowedCommands          []string `mapstructure:"exec_allowed_commands"`
	ExecAllowAll                 bool     `mapstructure:"exec_allow_all"`
	ExecAllowShellOps            bool     `mapstructure:"exec_allow_shell_ops"`
	ExecWorkdir                  string   `mapstructure:"exec_workdir"`
	ExecDenyCommands             []string `mapstructure:"exec_deny_commands"`
	FileManagerEnabled           bool     `mapstructure:"filemanager_enabled"`
	FileManagerRoot              string   `mapstructure:"filemanager_root"`
	FileManagerMaxUpload         int64    `mapstructure:"filemanager_max_upload"`
	FileManagerThumbnailMaxBytes int64    `mapstructure:"filemanager_thumbnail_max_bytes"`
	FileManagerThumbnailSize     int      `mapstructure:"filemanager_thumbnail_size"`
	FileManagerDenyPaths         []string `mapstructure:"filemanager_deny_paths"`
	FileManagerReadOnly          bool     `mapstructure:"filemanager_read_only"`
	Tools                        MCPTools `mapstructure:"tools"`
	DBEnabled                    bool     `mapstructure:"db_enabled"`
	DBTimeout                    int      `mapstructure:"db_timeout"`
	DBReadOnly                   bool     `mapstructure:"db_read_only"`
	DBMaxRows                    int      `mapstructure:"db_max_rows"`
	ServiceCallAllowPaths        []string `mapstructure:"service_call_allow_paths"`
	ServiceCallAllowMethods      []string `mapstructure:"service_call_allow_methods"`
	AuditLogEnabled              bool     `mapstructure:"audit_log_enabled"`
	AuditLogPath                 string   `mapstructure:"audit_log_path"`
	LogLevel                     string   `mapstructure:"log_level"`
}

// MCPTools gates privileged MCP tool surfaces behind explicit opt-in flags.
type MCPTools struct {
	Exec        bool `mapstructure:"exec"`
	FileManager bool `mapstructure:"filemanager"`
	DB          bool `mapstructure:"db"`
	ServiceCall bool `mapstructure:"service_call"`
	System      bool `mapstructure:"system"`
}

type ExternalConfig struct {
	Services []ExternalService `mapstructure:"services"`
}

type ExternalService struct {
	Name string `mapstructure:"name"`
	URL  string `mapstructure:"url"`
}

type CronConfig struct {
	Enabled bool              `mapstructure:"enabled"`
	Jobs    map[string]string `mapstructure:"jobs"`
}

type EncryptionConfig struct {
	Enabled             bool   `mapstructure:"enabled"`
	Algorithm           string `mapstructure:"algorithm"`
	Key                 string `mapstructure:"key" json:"-"`
	RotateKeys          bool   `mapstructure:"rotate_keys"`
	KeyRotationInterval string `mapstructure:"key_rotation_interval"`
}

type SwaggerConfig struct {
	Enabled   bool             `mapstructure:"enabled"`
	BasePath  string           `mapstructure:"base_path"`
	BasicAuth SwaggerBasicAuth `mapstructure:"basic_auth"`
}

type SwaggerBasicAuth struct {
	Username string `mapstructure:"username" json:"-"`
	Password string `mapstructure:"password" json:"-"`
	// PasswordHash is a bcrypt hash in htpasswd format (`htpasswd -nbB user pass`).
	// When set it takes precedence over Password. Username may be left empty to
	// accept any username and validate only the password.
	PasswordHash string `mapstructure:"password_hash" json:"-"`
}

type TUIConfig struct {
	SidebarMinWidth  int `mapstructure:"sidebar_min_width"`
	SidebarMinHeight int `mapstructure:"sidebar_min_height"`
}

type AppConfig struct {
	Name         string    `mapstructure:"name"`
	Version      string    `mapstructure:"version"`
	Debug        bool      `mapstructure:"debug"`
	Env          string    `mapstructure:"env"`
	BannerPath   string    `mapstructure:"banner_path"`
	StartupDelay int       `mapstructure:"startup_delay"`
	QuietStartup bool      `mapstructure:"quiet_startup"`
	EnableTUI    bool      `mapstructure:"enable_tui"`
	Theme        string    `mapstructure:"theme"`
	TUI          TUIConfig `mapstructure:"tui"`
}

type ServerConfig struct {
	Port             string `mapstructure:"port"`
	ServicesEndpoint string `mapstructure:"services_endpoint"`
}

// ServicesConfig is a dynamic map of service names to their enabled status.
type ServicesConfig map[string]bool

// IsEnabled checks if a service is enabled. Returns true by default if not specified.
func (s ServicesConfig) IsEnabled(serviceName string) bool {
	if enabled, exists := s[serviceName]; exists {
		return enabled
	}
	return true // Default to enabled if not specified
}

type AuthConfig struct {
	Type   string `mapstructure:"type"`
	Secret string `mapstructure:"secret" json:"-"`
}

type MetricsConfig struct {
	Enabled bool   `mapstructure:"enabled"`
	Path    string `mapstructure:"path"`
}

// LoadConfig loads configuration from local file or URL
func LoadConfig() (*Config, error) {
	configCacheMu.RLock()
	if configCache != nil && time.Since(configCacheTime) < configCacheTTL {
		cached := *configCache // defensive copy: callers must not mutate shared state
		configCacheMu.RUnlock()
		return &cached, nil
	}
	configCacheMu.RUnlock()
	return loadFromSource()
}

// ForceReloadConfig bypasses the cache and reloads from source
func ForceReloadConfig() (*Config, error) {
	return loadFromSource()
}

func loadFromSource() (*Config, error) {
	viperMu.Lock()
	defer viperMu.Unlock()

	setupViperDefaults()

	viper.SetConfigName("config")
	viper.SetConfigType("yaml")
	viper.AddConfigPath(".")
	viper.AddConfigPath("./config")

	if err := viper.ReadInConfig(); err != nil {
		var notFound viper.ConfigFileNotFoundError
		if !errors.As(err, &notFound) {
			return nil, fmt.Errorf("failed to read config: %w", err)
		}
	}

	var cfg Config
	if err := viper.Unmarshal(&cfg); err != nil {
		return nil, fmt.Errorf("failed to unmarshal config: %w", err)
	}

	configCacheMu.Lock()
	configCache = &cfg
	configCacheTime = time.Now()
	configCacheMu.Unlock()

	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("config validation failed: %w", err)
	}

	return &cfg, nil
}

func (cfg *Config) Validate() error {
	if port, err := strconv.Atoi(cfg.Server.Port); err != nil || port < 1 || port > 65535 {
		return fmt.Errorf("invalid server.port: %s (must be 1-65535)", cfg.Server.Port)
	}
	if cfg.App.Env != "development" && cfg.App.Env != "production" && cfg.App.Env != "staging" {
		return fmt.Errorf("invalid app.env: %s (must be development, production, or staging)", cfg.App.Env)
	}
	if cfg.Log.MaxFiles < 0 {
		return fmt.Errorf("invalid log.max_files: %d (must be >= 0)", cfg.Log.MaxFiles)
	}
	return nil
}

// LoadConfigWithURL loads configuration from URL (if provided) or local file
func LoadConfigWithURL(configURL string) (*Config, error) {
	if configURL == "" {
		return LoadConfig()
	}

	viperMu.Lock()
	defer viperMu.Unlock()

	if err := utils.LoadConfigFromURL(configURL); err != nil {
		return nil, fmt.Errorf("failed to load config from URL: %w", err)
	}
	hotReloadDisabled.Store(true)

	var cfg Config
	if err := viper.Unmarshal(&cfg); err != nil {
		return nil, fmt.Errorf("failed to unmarshal config: %w", err)
	}

	configCacheMu.Lock()
	configCache = &cfg
	configCacheTime = time.Now()
	configCacheMu.Unlock()

	return &cfg, nil
}

// WatchConfig starts a single viper file watcher (no-op when the active config
// came from a URL) and invokes fn on every successful reload. The cached config
// is refreshed before callbacks run, so config.LoadConfig() returns fresh data.
func WatchConfig(fn func(*Config)) error {
	if fn != nil {
		watchersMu.Lock()
		watchers = append(watchers, fn)
		watchersMu.Unlock()
	}
	watchOnce.Do(func() { watchErr = startConfigWatch() })
	return watchErr
}

func startConfigWatch() error {
	if hotReloadDisabled.Load() {
		return nil
	}
	viperMu.Lock()
	defer viperMu.Unlock()

	setupViperDefaults()
	viper.SetConfigName("config")
	viper.SetConfigType("yaml")
	viper.AddConfigPath(".")
	viper.AddConfigPath("./config")

	if err := viper.ReadInConfig(); err != nil {
		var notFound viper.ConfigFileNotFoundError
		if errors.As(err, &notFound) {
			return nil
		}
		return fmt.Errorf("config watch: read config: %w", err)
	}
	if viper.ConfigFileUsed() == "" {
		return nil
	}

	viper.OnConfigChange(func(_ fsnotify.Event) {
		var cfg Config
		if err := viper.Unmarshal(&cfg); err != nil {
			return
		}
		if err := cfg.Validate(); err != nil {
			return
		}

		configCacheMu.Lock()
		configCache = &cfg
		configCacheTime = time.Now()
		configCacheMu.Unlock()

		watchersMu.RLock()
		fns := append([]func(*Config){}, watchers...)
		watchersMu.RUnlock()
		for _, w := range fns {
			go w(&cfg)
		}
	})
	viper.WatchConfig()
	return nil
}

// SaveTheme persists app.theme back to the local config file so a runtime
// theme change survives a restart. It edits only the theme line, preserving the
// rest of the file byte-for-byte. Remote-URL configs have no file to write.
func SaveTheme(name string) error {
	saveThemeMu.Lock()
	since := time.Since(saveThemeLast)
	if since < saveThemeDebounce {
		time.Sleep(saveThemeDebounce - since)
	}
	saveThemeLast = time.Now()
	saveThemeMu.Unlock()

	viperMu.Lock()
	defer viperMu.Unlock()

	viper.Set("app.theme", name)

	path := viper.ConfigFileUsed()
	if path == "" {
		return errors.New("no local config file to persist to")
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read config: %w", err)
	}

	lines := strings.Split(string(data), "\n")

	// Locate the top-level "app:" key so a "theme:" nested in some other block
	// (datasource config, plugin settings, ...) is never rewritten.
	appIndent := -1
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "app:") {
			appIndent = len(line) - len(trimmed)
			break
		}
	}
	replaced := false
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "theme:") {
			continue
		}
		indent := len(line) - len(trimmed)
		if appIndent >= 0 && indent <= appIndent {
			// Not nested inside app: — leave it alone.
			continue
		}
		comment := ""
		if c := strings.Index(trimmed, "#"); c >= 0 {
			comment = " " + trimmed[c:]
		}
		lines[i] = strings.Repeat(" ", indent) + "theme: " + fmt.Sprintf("%q", name) + comment
		replaced = true
		break
	}
	if !replaced {
		return errors.New("config has no app.theme key")
	}

	mode := os.FileMode(0o644)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}

	// Write via temp file + rename so an interrupted write can't corrupt config.
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(strings.Join(lines, "\n")), mode); err != nil {
		return fmt.Errorf("write config: %w", err)
	}
	return os.Rename(tmp, path)
}
