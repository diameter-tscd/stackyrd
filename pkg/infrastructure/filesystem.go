package infrastructure

import (
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"sync"

	"stackyrd/config"
	"stackyrd/pkg/logger"
)

// ErrNotInitialized is returned when the filesystem manager is used before Init.
var ErrNotInitialized = errors.New("filesystem manager not initialized")

var (
	instance    *fsManager
	initOnce    sync.Once
	factoryOnce sync.Once
)

// fsManager is the singleton filesystem manager.
type fsManager struct {
	fs      fs.FS
	aliases map[string]string
	mu      sync.RWMutex
}

// cowFS layers a writable overlay over a read-only base filesystem.
// Reads resolve against the overlay first, then fall back to base.
type cowFS struct {
	base fs.FS
	ovr  fs.FS
}

func (c cowFS) Open(name string) (fs.File, error) {
	if f, err := c.ovr.Open(name); err == nil {
		return f, nil
	}
	return c.base.Open(name)
}

// Init initializes the singleton filesystem manager.
func Init(embedFS embed.FS, aliasMap map[string]string, isDev bool) {
	initOnce.Do(func() {
		instance = &fsManager{
			aliases: make(map[string]string),
		}

		var base fs.FS = embedFS
		if isDev {
			// Development: copy-on-write layering — local overrides take precedence.
			instance.fs = cowFS{base: base, ovr: os.DirFS(".")}
		} else {
			// Production: read-only embedded filesystem.
			instance.fs = base
		}

		for alias, path := range aliasMap {
			instance.aliases[alias] = path
		}
	})
}

// Read reads the file content for the given alias.
func Read(alias string) ([]byte, error) {
	if instance == nil {
		return nil, fmt.Errorf("filesystem manager not initialized: %w", ErrNotInitialized)
	}

	instance.mu.RLock()
	defer instance.mu.RUnlock()

	physicalPath, err := instance.resolveAlias(alias)
	if err != nil {
		return nil, err
	}

	return fs.ReadFile(instance.fs, physicalPath)
}

// Stream returns a ReadCloser for streaming the file content for the given alias.
func Stream(alias string) (io.ReadCloser, error) {
	if instance == nil {
		return nil, fmt.Errorf("filesystem manager not initialized: %w", ErrNotInitialized)
	}

	instance.mu.RLock()
	defer instance.mu.RUnlock()

	physicalPath, err := instance.resolveAlias(alias)
	if err != nil {
		return nil, err
	}

	return instance.fs.Open(physicalPath)
}

// Exists checks if the alias exists in the alias map AND the file exists.
func Exists(alias string) bool {
	if instance == nil {
		return false
	}

	instance.mu.RLock()
	defer instance.mu.RUnlock()

	physicalPath, exists := instance.aliases[alias]
	if !exists {
		return false
	}

	physicalPath = strings.TrimPrefix(physicalPath, "all:")
	_, err := fs.Stat(instance.fs, physicalPath)
	return err == nil
}

// resolveAlias resolves an alias to its physical path.
func (m *fsManager) resolveAlias(alias string) (string, error) {
	physicalPath, exists := m.aliases[alias]
	if !exists {
		return "", fmt.Errorf("alias '%s' not found in alias map", alias)
	}

	return strings.TrimPrefix(physicalPath, "all:"), nil
}

func (m *fsManager) Name() string { return "Filesystem" }

func (m *fsManager) GetStatus() map[string]any {
	if instance == nil {
		return map[string]any{"initialized": false}
	}

	instance.mu.RLock()
	defer instance.mu.RUnlock()
	return map[string]any{
		"initialized": true,
		"connected":   true,
		"aliases":     len(instance.aliases),
	}
}

func (m *fsManager) Close() error { return nil }

func init() {
	RegisterComponent("filesystem", func(cfg *config.Config, l *logger.Logger) (InfrastructureComponent, error) {
		factoryOnce.Do(func() {
			if instance == nil {
				instance = &fsManager{
					fs:      os.DirFS("."),
					aliases: make(map[string]string),
				}
			}
		})
		l.Info("Filesystem manager initialized (OS filesystem)")
		return instance, nil
	})
}
