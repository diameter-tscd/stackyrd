package infrastructure

import (
	"context"
	"stackyrd/config"
	"stackyrd/pkg/logger"
	"stackyrd/pkg/utils"
	"sync"
	"sync/atomic"
	"time"
)

// InfraInitStatus represents the initialization status of an infrastructure component
type InfraInitStatus struct {
	Name        string        `json:"name"`
	Initialized bool          `json:"initialized"`
	Error       string        `json:"error,omitempty"`
	StartTime   time.Time     `json:"start_time"`
	Duration    time.Duration `json:"duration,omitempty"`
	Progress    float64       `json:"progress"` // 0.0 to 1.0
}

// InfraInitManager manages asynchronous infrastructure initialization
type InfraInitManager struct {
	status   map[string]*InfraInitStatus
	mu       sync.RWMutex
	logger   *logger.Logger
	doneChan chan struct{}
	wg       sync.WaitGroup
	ready    atomic.Bool
	started  sync.Once

	// cacheMu guards GetStatus TTL-snapshot. updateStatus invalidates it.
	cacheMu      sync.Mutex
	cacheExpiry  time.Time
	cachedStatus map[string]*InfraInitStatus
}

// statusCacheTTL controls how stale a GetStatus snapshot may be.
const statusCacheTTL = 500 * time.Millisecond

// NewInfraInitManager creates a new infrastructure initialization manager
func NewInfraInitManager(logger *logger.Logger) *InfraInitManager {
	return &InfraInitManager{
		status:   make(map[string]*InfraInitStatus),
		logger:   logger,
		doneChan: make(chan struct{}),
	}
}

// StartAsyncInitialization begins asynchronous initialization of all infrastructure components
func (im *InfraInitManager) StartAsyncInitialization(cfg *config.Config, logger *logger.Logger) *ComponentRegistry {
	im.started.Do(func() {
		im.startAsyncInitialization(cfg, logger)
	})
	return GetGlobalRegistry()
}

func (im *InfraInitManager) startAsyncInitialization(cfg *config.Config, logger *logger.Logger) {
	registry := GetGlobalRegistry()

	// Initialize all registered components (registry.Initialize logs per-component failures)
	_ = registry.Initialize(cfg, logger)

	// Start async health checks and monitoring (non-blocking)
	components := registry.GetAll()
	im.wg.Add(len(components))
	for name, component := range components {
		name := name
		component := component
		go func(compName string, comp InfrastructureComponent) {
			defer im.wg.Done()
			utils.GoSafe(im.logger, func() {
				startTime := time.Now()

				// Perform health check with timeout so a hung component can
				// never wedge WaitForInitialization.
				statusCh := make(chan map[string]any, 1)
				go utils.GoSafe(im.logger, func() {
					statusCh <- comp.GetStatus()
				})
				select {
				case status := <-statusCh:
					if connected, ok := status["connected"].(bool); ok && connected {
						logger.Debug("Health check passed", "component", compName)
					} else {
						logger.Warn("Health check failed or not applicable", "component", compName)
					}
				case <-time.After(10 * time.Second):
					logger.Warn("Health check timed out", "component", compName)
				}

				// Update status to initialized, with the real measured duration.
				im.updateStatus(compName, &InfraInitStatus{
					Name:        compName,
					Initialized: true,
					StartTime:   startTime,
					Duration:    time.Since(startTime),
					Progress:    1.0,
				})
			})
		}(name, component)
	}

	// Mark as ready once all async health checks complete
	go func() {
		im.wg.Wait()
		im.ready.Store(true)
		close(im.doneChan)
	}()
}

// updateStatus updates the initialization status of a component
func (im *InfraInitManager) updateStatus(name string, status *InfraInitStatus) {
	im.mu.Lock()
	im.status[name] = status
	im.mu.Unlock()
	im.invalidateStatusCache()
}

func (im *InfraInitManager) invalidateStatusCache() {
	im.cacheMu.Lock()
	im.cacheExpiry = time.Time{}
	im.cacheMu.Unlock()
}

// updateStatusProgress updates only the progress of a component.
// It replaces the status pointer (never mutates in place) so cached
// snapshots shared by reference stay race-free.
func (im *InfraInitManager) updateStatusProgress(name string, progress float64) {
	im.mu.Lock()
	if status, exists := im.status[name]; exists {
		updated := *status
		updated.Progress = progress
		im.status[name] = &updated
	}
	im.mu.Unlock()
	im.invalidateStatusCache()
}

// GetStatus returns the current initialization status of all components.
// Status pointers are never mutated in place (updateStatus replaces them),
// so sharing them across snapshots is race-free; the map itself is copied so
// a caller cannot corrupt the shared cache.
func (im *InfraInitManager) GetStatus() map[string]*InfraInitStatus {
	im.cacheMu.Lock()
	if time.Now().Before(im.cacheExpiry) && im.cachedStatus != nil {
		result := make(map[string]*InfraInitStatus, len(im.cachedStatus))
		for k, v := range im.cachedStatus {
			result[k] = v
		}
		im.cacheMu.Unlock()
		return result
	}
	im.cacheMu.Unlock()

	im.mu.RLock()
	result := make(map[string]*InfraInitStatus, len(im.status))
	for k, v := range im.status {
		result[k] = v
	}
	im.mu.RUnlock()

	im.cacheMu.Lock()
	im.cachedStatus = result
	im.cacheExpiry = time.Now().Add(statusCacheTTL)
	im.cacheMu.Unlock()
	return result
}

// IsInitialized checks if a specific component is initialized
func (im *InfraInitManager) IsInitialized(component string) bool {
	im.mu.RLock()
	defer im.mu.RUnlock()

	if status, exists := im.status[component]; exists {
		return status.Initialized
	}
	return false
}

// WaitForInitialization waits for all components to complete initialization
func (im *InfraInitManager) WaitForInitialization(ctx context.Context) error {
	select {
	case <-im.doneChan:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// IsReady returns true once all components have completed their health checks
func (im *InfraInitManager) IsReady() bool {
	return im.ready.Load()
}

// GetInitializationProgress returns overall initialization progress (0.0 to 1.0)
func (im *InfraInitManager) GetInitializationProgress() float64 {
	status := im.GetStatus()
	if len(status) == 0 {
		return 0.0
	}

	totalProgress := 0.0
	for _, s := range status {
		totalProgress += s.Progress
	}

	return totalProgress / float64(len(status))
}
