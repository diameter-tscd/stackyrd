package registry

import (
	"stackyrd/pkg/infrastructure"
	"sync"
)

type Dependencies struct {
	components map[string]any
	mu         sync.RWMutex
	sealed     bool
}

func NewDependencies() *Dependencies {
	return &Dependencies{
		components: make(map[string]any),
	}
}

func (d *Dependencies) Set(name string, component any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.sealed {
		return
	}
	d.components[name] = component
}

func (d *Dependencies) Seal() {
	d.mu.Lock()
	d.sealed = true
	d.mu.Unlock()
}

func (d *Dependencies) IsSealed() bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.sealed
}

func (d *Dependencies) Get(name string) (any, bool) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	comp, ok := d.components[name]
	return comp, ok
}

func typed[T any](d *Dependencies, name string) *T {
	comp, ok := d.Get(name)
	if !ok {
		return nil
	}
	v, ok := comp.(*T)
	if !ok {
		return nil
	}
	return v
}

func (d *Dependencies) Cron() *infrastructure.CronManager {
	return typed[infrastructure.CronManager](d, "cron")
}

func (d *Dependencies) GetAll() map[string]any {
	d.mu.RLock()
	defer d.mu.RUnlock()
	result := make(map[string]any, len(d.components))
	for k, v := range d.components {
		result[k] = v
	}
	return result
}
