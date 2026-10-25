package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/viper"
)

func TestSaveTheme(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "config.yaml")
	content := "app:\n  name: \"test\"\n  theme: \"default\"  # TUI color theme\nserver:\n  port: \"8080\"\n"
	if err := os.WriteFile(src, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	viper.Reset()
	viper.SetConfigFile(src)
	if err := viper.ReadInConfig(); err != nil {
		t.Fatal(err)
	}

	if err := SaveTheme("ocean_blue"); err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	out := string(got)
	if !strings.Contains(out, `theme: "ocean_blue" # TUI color theme`) {
		t.Fatalf("theme line not updated:\n%s", out)
	}
	if !strings.Contains(out, "server:") || !strings.Contains(out, `port: "8080"`) {
		t.Fatalf("config file mangled:\n%s", out)
	}
}

func TestSaveThemeNoFile(t *testing.T) {
	viper.Reset()
	if err := SaveTheme("ocean_blue"); err == nil {
		t.Fatal("expected error when no config file is loaded")
	}
}

func TestSecretsAreNotSerialized(t *testing.T) {
	cfg := Config{
		Auth: AuthConfig{Type: "apikey", Secret: "AUTH_SECRET_VALUE"},
		MCP:  MCPConfig{Enabled: true, Token: "MCP_TOKEN_VALUE"},
		Redis: RedisConfig{
			Password: "REDIS_PASSWORD_VALUE",
		},
		Postgres: PostgresConfig{Connections: []PostgresConnectionConfig{
			{Password: "PG_PASSWORD_VALUE"},
		}},
		MinIO: MinIOConfig{
			AccessKeyID:     "MINIO_ACCESS_VALUE",
			SecretAccessKey: "MINIO_SECRET_VALUE",
		},
		Grafana: GrafanaConfig{
			APIKey:   "GRAFANA_KEY_VALUE",
			Password: "GRAFANA_PASSWORD_VALUE",
		},
		Webhook: WebhookConfig{Secret: "WEBHOOK_SECRET_VALUE"},
		Encryption: EncryptionConfig{
			Key: "ENCRYPTION_KEY_VALUE",
		},
	}

	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{
		"AUTH_SECRET_VALUE", "MCP_TOKEN_VALUE", "REDIS_PASSWORD_VALUE",
		"PG_PASSWORD_VALUE", "MINIO_ACCESS_VALUE", "MINIO_SECRET_VALUE",
		"GRAFANA_KEY_VALUE", "GRAFANA_PASSWORD_VALUE", "WEBHOOK_SECRET_VALUE",
		"ENCRYPTION_KEY_VALUE",
	} {
		if strings.Contains(string(data), secret) {
			t.Fatalf("serialized config leaked %q: %s", secret, data)
		}
	}
}
