package infrastructure_test

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"stackyrd/config"
	"stackyrd/pkg/infrastructure"
	"stackyrd/pkg/logger"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// initLogFileComponent builds the logfile component through its registered
// factory (the only public construction path) against a temp directory.
func initLogFileComponent(t *testing.T, mutate func(*config.LogConfig)) (io.Writer, string) {
	t.Helper()
	dir := t.TempDir()
	logCfg := config.LogConfig{
		Enabled:   true,
		Path:      dir,
		Filename:  "app.log",
		Rotation:  "daily",
		MaxSizeMB: 1,
		MaxFiles:  3,
	}
	if mutate != nil {
		mutate(&logCfg)
	}

	cfg := &config.Config{Log: logCfg}
	l := logger.NewQuiet(false, nil)

	reg := infrastructure.GetGlobalRegistry()
	require.NoError(t, reg.Initialize(cfg, l))
	t.Cleanup(func() { _ = reg.CloseAll() })

	comp, ok := reg.GetAll()["logfile"]
	require.True(t, ok, "logfile component must be registered")
	require.NotNil(t, comp, "logfile component must be enabled")
	writer, ok := comp.(io.Writer)
	require.True(t, ok, "logfile component must implement io.Writer")
	return writer, dir
}

func TestFileLogger_DailyModeWritesDatedFile(t *testing.T) {
	w, dir := initLogFileComponent(t, nil)

	_, err := w.Write([]byte("hello daily\n"))
	require.NoError(t, err)

	data, err := os.ReadFile(filepath.Join(dir, "app.log."+time.Now().Format("2006-01-02")))
	require.NoError(t, err)
	assert.Contains(t, string(data), "hello daily")
}

func TestFileLogger_SizeModeRotatesAtMaxSize(t *testing.T) {
	w, dir := initLogFileComponent(t, func(c *config.LogConfig) { c.Rotation = "size" })

	first := strings.Repeat("a", (1<<20)+1) // exceed max_size_mb in one write
	_, err := w.Write([]byte(first))
	require.NoError(t, err)

	// Next write triggers the rotation.
	_, err = w.Write([]byte("second"))
	require.NoError(t, err)

	today := time.Now().Format("2006-01-02")
	archive, err := os.ReadFile(filepath.Join(dir, "app.log.1."+today))
	require.NoError(t, err, "rotated archive must exist")
	assert.Contains(t, string(archive), "aaaa")

	current, err := os.ReadFile(filepath.Join(dir, "app.log."+today))
	require.NoError(t, err)
	assert.Contains(t, string(current), "second")
	assert.NotContains(t, string(current), "aaaa")
}

func TestFileLogger_StaticMirror(t *testing.T) {
	w, dir := initLogFileComponent(t, func(c *config.LogConfig) { c.Static = true })

	_, err := w.Write([]byte("mirror me\n"))
	require.NoError(t, err)

	staticData, err := os.ReadFile(filepath.Join(dir, "app.log"))
	require.NoError(t, err, "static file must exist")
	assert.Contains(t, string(staticData), "mirror me")

	datedData, err := os.ReadFile(filepath.Join(dir, "app.log."+time.Now().Format("2006-01-02")))
	require.NoError(t, err)
	assert.Contains(t, string(datedData), "mirror me")
}

func TestFileLogger_StaticOnlyMode(t *testing.T) {
	w, dir := initLogFileComponent(t, func(c *config.LogConfig) {
		c.Rotation = "none"
		c.Static = true
	})

	_, err := w.Write([]byte("static only\n"))
	require.NoError(t, err)

	_, err = os.Stat(filepath.Join(dir, "app.log"))
	require.NoError(t, err, "static file must exist")

	entries, readErr := os.ReadDir(dir)
	require.NoError(t, readErr)
	assert.Len(t, entries, 1, "static-only mode must create exactly one file")
}
