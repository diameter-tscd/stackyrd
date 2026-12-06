package infrastructure

import (
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"stackyrd/config"
	"stackyrd/internal/middleware"
	"stackyrd/pkg/utils"

	"github.com/shirou/gopsutil/v3/cpu"
	"github.com/shirou/gopsutil/v3/mem"
	"gopkg.in/yaml.v3"
)

func memoryStatus(pct float64) map[string]any {
	switch {
	case pct >= 90:
		return map[string]any{"level": "critical", "label": "Critical", "color": "#ef4444"}
	case pct >= 75:
		return map[string]any{"level": "high", "label": "High", "color": "#f97316"}
	case pct >= 50:
		return map[string]any{"level": "moderate", "label": "Moderate", "color": "#eab308"}
	default:
		return map[string]any{"level": "low", "label": "Healthy", "color": "#22c55e"}
	}
}

func buildMemoryDetails(ms runtime.MemStats) map[string]any {
	var vm *mem.VirtualMemoryStat
	if v, err := mem.VirtualMemory(); err == nil {
		vm = v
	}
	toMiB := func(b uint64) uint64 { return b / 1024 / 1024 }
	toMiB32 := func(b uint64) float64 { return float64(b) / 1024 / 1024 }
	var sysTotal, sysAvailable, sysUsed, sysFree, sysBuffers, sysCached uint64
	var usedPct float64
	if vm != nil {
		sysTotal = vm.Total
		sysAvailable = vm.Available
		sysUsed = vm.Used
		sysFree = vm.Free
		sysBuffers = vm.Buffers
		sysCached = vm.Cached
		usedPct = vm.UsedPercent
	}
	thresholds := memoryThresholds
	status := memoryStatus(usedPct)
	scale := []map[string]any{
		{"value": 0, "label": "0%"},
		{"value": 25, "label": "25%"},
		{"value": 50, "label": "50%"},
		{"value": 75, "label": "75%"},
		{"value": 90, "label": "90%"},
		{"value": 100, "label": "100%"},
	}
	return map[string]any{
		"system": map[string]any{
			"total_bytes":     sysTotal,
			"total_mib":       toMiB(sysTotal),
			"total_gib":       toMiB32(sysTotal) / 1024,
			"available_bytes": sysAvailable,
			"available_mib":   toMiB(sysAvailable),
			"used_bytes":      sysUsed,
			"used_mib":        toMiB(sysUsed),
			"free_bytes":      sysFree,
			"free_mib":        toMiB(sysFree),
			"buffers_mib":     toMiB(sysBuffers),
			"cached_mib":      toMiB(sysCached),
			"used_percent":    usedPct,
			"available_percent": func() float64 {
				if sysTotal == 0 {
					return 0
				}
				return float64(sysAvailable) / float64(sysTotal) * 100
			}(),
			"free_percent": func() float64 {
				if sysTotal == 0 {
					return 0
				}
				return float64(sysFree) / float64(sysTotal) * 100
			}(),
		},
		"app": map[string]any{
			"alloc_mib":         toMiB(ms.Alloc),
			"alloc_bytes":       ms.Alloc,
			"total_alloc_mib":   toMiB(ms.TotalAlloc),
			"sys_mib":           toMiB(ms.Sys),
			"sys_bytes":         ms.Sys,
			"heap_alloc_mib":    toMiB(ms.HeapAlloc),
			"heap_sys_mib":      toMiB(ms.HeapSys),
			"heap_idle_mib":     toMiB(ms.HeapIdle),
			"heap_inuse_mib":    toMiB(ms.HeapInuse),
			"heap_released_mib": toMiB(ms.HeapReleased),
			"heap_objects":      ms.HeapObjects,
			"stack_inuse_mib":   toMiB(ms.StackInuse),
			"stack_sys_mib":     toMiB(ms.StackSys),
			"gc_sys_mib":        toMiB(ms.GCSys),
			"gc_cpu_fraction":   ms.GCCPUFraction,
			"num_gc":            ms.NumGC,
			"num_goroutine":     runtime.NumGoroutine(),
			"self_mib":          toMiB(ms.Sys),
		},
		"visualization": map[string]any{
			"thresholds": thresholds,
			"scale":      scale,
			"gauge": map[string]any{
				"percent":    usedPct,
				"normalized": usedPct / 100,
				"status":     status,
			},
			"status": status,
		},
		"used_percent": usedPct,
		"status":       status,
	}
}

func (m *MCPServer) toolHealth() string {
	eff := m.resolveEffective()
	eff.mu.RLock()
	im := eff.initManager
	st := eff.StartTime
	eff.mu.RUnlock()
	if im == nil {
		return `{"status":"unknown","reason":"infra init manager not ready"}`
	}
	if st.IsZero() {
		st = time.Now()
	}
	status := im.GetStatus()
	type comp struct {
		Name        string  `json:"name"`
		Initialized bool    `json:"initialized"`
		Progress    float64 `json:"progress"`
	}
	comps := make([]comp, 0, len(status))
	for name, st := range status {
		comps = append(comps, comp{Name: name, Initialized: st.Initialized, Progress: st.Progress})
	}
	slices.SortFunc(comps, func(a, b comp) int { return cmp.Compare(a.Name, b.Name) })
	uptime := time.Since(st).Round(time.Second)
	id := eff.getIdentity()
	return marshalJSON(map[string]any{
		"status":         map[bool]string{true: "ready", false: "initializing"}[im.IsReady()],
		"progress":       im.GetInitializationProgress(),
		"components":     comps,
		"uptime":         uptime.String(),
		"uptime_seconds": int64(uptime.Seconds()),
		"started_at":     st.Format(time.RFC3339),
		"instance_id":    id.InstanceID,
		"instance":       id,
	})
}

func (m *MCPServer) toolUptime() string {
	eff := m.resolveEffective()
	eff.mu.RLock()
	st := eff.StartTime
	eff.mu.RUnlock()
	if st.IsZero() {
		st = time.Now()
	}
	uptime := time.Since(st).Round(time.Second)
	id := eff.getIdentity()
	return marshalJSON(map[string]any{
		"uptime":          uptime.String(),
		"uptime_seconds":  int64(uptime.Seconds()),
		"started_at":      st.Format(time.RFC3339),
		"started_at_unix": st.Unix(),
		"instance_id":     id.InstanceID,
		"instance":        id,
	})
}

func (m *MCPServer) toolAppInfo() string {
	eff := m.resolveEffective()
	eff.mu.RLock()
	st := eff.StartTime
	name, ver, env, port := eff.appName, eff.appVersion, eff.appEnv, eff.serverPort
	eff.mu.RUnlock()
	if st.IsZero() {
		st = time.Now()
	}
	uptime := time.Since(st).Round(time.Second)
	id := eff.getIdentity()
	return marshalJSON(map[string]any{
		"name":           name,
		"version":        ver,
		"env":            env,
		"port":           port,
		"uptime":         uptime.String(),
		"uptime_seconds": int64(uptime.Seconds()),
		"started_at":     st.Format(time.RFC3339),
		"pid":            os.Getpid(),
		"instance_id":    id.InstanceID,
		"instance":       id,
	})
}

func (m *MCPServer) toolResources() string {
	eff := m.resolveEffective()
	eff.mu.RLock()
	if eff.resourcesCache != "" && time.Now().Before(eff.resourcesExpiry) {
		cached := eff.resourcesCache
		eff.mu.RUnlock()
		return cached
	}
	eff.mu.RUnlock()
	v, _, _ := eff.sfGroup.Do("toolResources", func() (any, error) {
		eff.mu.RLock()
		if eff.resourcesCache != "" && time.Now().Before(eff.resourcesExpiry) {
			cached := eff.resourcesCache
			eff.mu.RUnlock()
			return cached, nil
		}
		eff.mu.RUnlock()
		var cpuPct float64
		if p, err := cpu.Percent(0, false); err == nil && len(p) > 0 {
			cpuPct = p[0]
		}
		var memPct float64
		var memUsed, memTotal uint64
		if v, err := mem.VirtualMemory(); err == nil {
			memPct = v.UsedPercent
			memUsed = v.Used / 1024 / 1024
			memTotal = v.Total / 1024 / 1024
		}
		hostname := eff.getCachedHostname()
		cpuModel := eff.getCachedCPUModel()
		id := eff.getIdentity()
		result := marshalJSON(map[string]any{
			"cpu_percent":   cpuPct,
			"mem_percent":   memPct,
			"mem_used_mib":  memUsed,
			"mem_total_mib": memTotal,
			"cores":         runtime.NumCPU(),
			"goroutines":    runtime.NumGoroutine(),
			"app_mem_mib":   utils.GetMemSelf(),
			"hostname":      hostname,
			"cpu_model":     cpuModel,
			"pid":           os.Getpid(),
			"instance_id":   id.InstanceID,
			"instance":      id,
		})
		eff.mu.Lock()
		eff.resourcesCache = result
		eff.resourcesExpiry = time.Now().Add(2 * time.Second)
		eff.mu.Unlock()
		return result, nil
	})
	return v.(string)
}

func (m *MCPServer) toolMiddleware() string {
	reg := middleware.GetGlobalMiddlewareRegistry()
	names := reg.GetNames()
	slices.Sort(names)
	out := make([]map[string]any, 0, len(names))
	for _, n := range names {
		out = append(out, map[string]any{"name": n, "enabled": reg.IsEnabled(n)})
	}
	return marshalJSON(out)
}

func (m *MCPServer) toolDashboard() string {
	eff := m.resolveEffective()
	eff.mu.RLock()
	if eff.dashboardCache != "" && time.Now().Before(eff.dashboardExpiry) {
		cached := eff.dashboardCache
		eff.mu.RUnlock()
		return cached
	}
	eff.mu.RUnlock()
	v, _, _ := eff.sfGroup.Do("toolDashboard", func() (any, error) {
		eff.mu.RLock()
		if eff.dashboardCache != "" && time.Now().Before(eff.dashboardExpiry) {
			cached := eff.dashboardCache
			eff.mu.RUnlock()
			return cached, nil
		}
		st := eff.StartTime
		name, ver, env, port := eff.appName, eff.appVersion, eff.appEnv, eff.serverPort
		eff.mu.RUnlock()
		if st.IsZero() {
			st = time.Now()
		}
		uptime := time.Since(st).Round(time.Second)
		var cpuPct float64
		if p, err := cpu.Percent(0, false); err == nil && len(p) > 0 {
			cpuPct = p[0]
		}
		var memPct float64
		var memUsed, memTotal uint64
		if v, err := mem.VirtualMemory(); err == nil {
			memPct = v.UsedPercent
			memUsed = v.Used / 1024 / 1024
			memTotal = v.Total / 1024 / 1024
		}
		hostname := eff.getCachedHostname()
		cpuModel := eff.getCachedCPUModel()
		reg := GetGlobalRegistry()
		all := reg.GetAll()
		infra := make([]map[string]any, 0, len(all))
		names := make([]string, 0, len(all))
		for n := range all {
			names = append(names, n)
		}
		slices.Sort(names)
		for _, n := range names {
			infra = append(infra, map[string]any{"name": n, "status": all[n].GetStatus()})
		}
		disabledInfra := []map[string]any{}
		for _, n := range reg.RegisteredNames() {
			if _, ok := all[n]; !ok {
				disabledInfra = append(disabledInfra, map[string]any{"name": n, "enabled": false, "status": "disabled"})
			}
		}
		mwReg := middleware.GetGlobalMiddlewareRegistry()
		mwNames := mwReg.GetNames()
		slices.Sort(mwNames)
		mwOut := make([]map[string]any, 0, len(mwNames))
		for _, n := range mwNames {
			mwOut = append(mwOut, map[string]any{"name": n, "enabled": mwReg.IsEnabled(n)})
		}
		eff.mu.RLock()
		svcMetas := eff.services
		eff.mu.RUnlock()
		if svcMetas == nil {
			svcMetas = []ServiceMeta{}
		}
		sortedMetas := make([]ServiceMeta, len(svcMetas))
		copy(sortedMetas, svcMetas)
		slices.SortFunc(sortedMetas, func(a, b ServiceMeta) int { return cmp.Compare(a.Name, b.Name) })
		svcs := make([]map[string]any, 0, len(sortedMetas))
		for _, s := range sortedMetas {
			svcs = append(svcs, map[string]any{"name": s.Name, "state": s.State, "wire_name": s.WireName, "endpoints": s.Endpoints})
		}
		var endpoints []string
		seen := map[string]bool{}
		for _, s := range svcMetas {
			for _, ep := range s.Endpoints {
				if !seen[ep] {
					seen[ep] = true
					endpoints = append(endpoints, ep)
				}
			}
		}
		slices.Sort(endpoints)
		if endpoints == nil {
			endpoints = []string{}
		}
		id := eff.getIdentity()
		payload := map[string]any{
			"app": map[string]any{
				"name":           name,
				"version":        ver,
				"env":            env,
				"port":           port,
				"uptime":         uptime.String(),
				"uptime_seconds": int64(uptime.Seconds()),
				"started_at":     st.Format(time.RFC3339),
				"pid":            os.Getpid(),
			},
			"instance_id": id.InstanceID,
			"instance":    id,
			"resources": map[string]any{
				"cpu_percent":   cpuPct,
				"mem_percent":   memPct,
				"mem_used_mib":  memUsed,
				"mem_total_mib": memTotal,
				"cores":         runtime.NumCPU(),
				"goroutines":    runtime.NumGoroutine(),
				"app_mem_mib":   utils.GetMemSelf(),
				"hostname":      hostname,
				"cpu_model":     cpuModel,
				"pid":           os.Getpid(),
			},
			"services":       svcs,
			"infra":          infra,
			"infra_disabled": disabledInfra,
			"middleware":     mwOut,
			"endpoints":      endpoints,
		}
		result := marshalJSON(payload)
		eff.mu.Lock()
		eff.dashboardCache = result
		eff.dashboardExpiry = time.Now().Add(2 * time.Second)
		eff.mu.Unlock()
		return result, nil
	})
	return v.(string)
}

func (m *MCPServer) toolServices() string {
	eff := m.resolveEffective()
	eff.mu.RLock()
	svcs := eff.services
	eff.mu.RUnlock()
	if svcs == nil {
		svcs = []ServiceMeta{}
	}
	return marshalJSON(svcs)
}

func (m *MCPServer) toolInfra() string {
	comps := GetGlobalRegistry().GetAll()
	names := make([]string, 0, len(comps))
	for n := range comps {
		names = append(names, n)
	}
	slices.Sort(names)
	out := make([]map[string]any, 0, len(names))
	for _, n := range names {
		out = append(out, map[string]any{"name": n, "status": comps[n].GetStatus()})
	}
	return marshalJSON(out)
}

func (m *MCPServer) toolInfraDetail(name string) string {
	if name == "" {
		return `{"error":"param 'name' is required"}`
	}
	comps := GetGlobalRegistry().GetAll()
	comp, ok := comps[name]
	if !ok {
		return fmt.Sprintf(`{"error":"component not found: %s"}`, name)
	}
	b, err := json.Marshal(comp.GetStatus())
	if err != nil {
		return fmt.Sprintf(`{"error":"%v"}`, err)
	}
	return string(b)
}

func (m *MCPServer) toolEndpoints() string {
	eff := m.resolveEffective()
	eff.mu.RLock()
	svcs := eff.services
	eff.mu.RUnlock()
	seen := map[string]bool{}
	var eps []string
	for _, svc := range svcs {
		for _, ep := range svc.Endpoints {
			if !seen[ep] {
				seen[ep] = true
				eps = append(eps, ep)
			}
		}
	}
	slices.Sort(eps)
	return marshalJSON(eps)
}

func (m *MCPServer) toolIdentity() string {
	return marshalJSON(m.getIdentity())
}

func (m *MCPServer) toolCluster() string {
	id := m.getIdentity()
	return marshalJSON(map[string]any{
		"members": []InstanceIdentity{id},
		"count":   1,
		"self":    id,
	})
}

func (m *MCPServer) toolMemory() string {
	eff := m.resolveEffective()
	eff.mu.RLock()
	if eff.memoryCache != "" && time.Now().Before(eff.memoryExpiry) {
		cached := eff.memoryCache
		eff.mu.RUnlock()
		return cached
	}
	eff.mu.RUnlock()
	v, _, _ := eff.sfGroup.Do("toolMemory", func() (any, error) {
		eff.mu.RLock()
		if eff.memoryCache != "" && time.Now().Before(eff.memoryExpiry) {
			cached := eff.memoryCache
			eff.mu.RUnlock()
			return cached, nil
		}
		eff.mu.RUnlock()
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		result := marshalJSON(buildMemoryDetails(ms))
		eff.mu.Lock()
		eff.memoryCache = result
		eff.memoryExpiry = time.Now().Add(2 * time.Second)
		eff.mu.Unlock()
		return result, nil
	})
	return v.(string)
}

func (m *MCPServer) toolConfig() string {
	eff := m.resolveEffective()
	eff.mu.RLock()
	if eff.configCache != "" && time.Now().Before(eff.configExpiry) {
		cached := eff.configCache
		eff.mu.RUnlock()
		return cached
	}
	eff.mu.RUnlock()
	data, err := Read("config.yaml")
	if err != nil {
		if data2, err2 := Read("config"); err2 == nil {
			data = data2
			err = nil
		}
	}
	if err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "source": "afero:config.yaml"})
	}
	var parsed any
	if err := yaml.Unmarshal(data, &parsed); err == nil {
		result := marshalJSON(map[string]any{"source": "afero:config.yaml", "raw": string(data), "parsed": RedactConfig(parsed)})
		eff.mu.Lock()
		eff.configCache = result
		eff.configExpiry = time.Now().Add(5 * time.Second)
		eff.mu.Unlock()
		return result
	}
	result := marshalJSON(map[string]any{"source": "afero:config.yaml", "raw": string(data)})
	eff.mu.Lock()
	eff.configCache = result
	eff.configExpiry = time.Now().Add(5 * time.Second)
	eff.mu.Unlock()
	return result
}

func resolveBuildInfo(cfg *config.Config) map[string]any {
	info := map[string]any{
		"name":       cfg.App.Name,
		"version":    cfg.App.Version,
		"env":        cfg.App.Env,
		"go_version": runtime.Version(),
		"goos":       runtime.GOOS,
		"goarch":     runtime.GOARCH,
		"compiler":   runtime.Compiler,
		"num_cpu":    runtime.NumCPU(),
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		info["module"] = bi.Main.Path
		if bi.Main.Version != "" && bi.Main.Version != "(devel)" {
			info["module_version"] = bi.Main.Version
		}
		settings := map[string]string{}
		for _, s := range bi.Settings {
			settings[s.Key] = s.Value
		}
		if v, ok := settings["vcs.revision"]; ok && v != "" {
			info["vcs_revision"] = v
		}
		if v, ok := settings["vcs.time"]; ok && v != "" {
			info["vcs_time"] = v
		}
		if v, ok := settings["vcs.modified"]; ok {
			info["vcs_modified"] = v == "true"
		}
	}
	return info
}

func (m *MCPServer) toolCron() string {
	comp, ok := GetGlobalRegistry().Get("cron")
	if !ok {
		return marshalJSON(map[string]any{"enabled": false, "jobs": []any{}, "count": 0, "reason": "cron not registered"})
	}
	cm, ok := comp.(*CronManager)
	if !ok {
		return marshalJSON(map[string]any{"enabled": false, "error": "invalid cron manager type"})
	}
	jobs := cm.GetJobs()
	pool := cm.GetPoolStatus()
	return marshalJSON(map[string]any{"enabled": true, "count": len(jobs), "jobs": jobs, "pool": pool})
}

func (m *MCPServer) toolCronTrigger(args map[string]any) string {
	comp, ok := GetGlobalRegistry().Get("cron")
	if !ok {
		return `{"error":"cron not registered or disabled"}`
	}
	cm, ok := comp.(*CronManager)
	if !ok {
		return `{"error":"invalid cron manager type"}`
	}
	if v, ok := args["id"]; ok {
		var id int
		switch n := v.(type) {
		case float64:
			id = int(n)
		case int:
			id = n
		case int64:
			id = int(n)
		}
		if id != 0 {
			if err := cm.RunJobNow(id); err != nil {
				return marshalJSON(map[string]any{"error": err.Error(), "id": id})
			}
			return marshalJSON(map[string]any{"triggered": true, "id": id, "mode": "id"})
		}
	}
	name := strings.TrimSpace(argString(args, "name"))
	if name == "" {
		return `{"error":"param 'name' or 'id' is required"}`
	}
	jobs := cm.GetJobs()
	lower := strings.ToLower(name)
	var matched *CronJob
	for i := range jobs {
		if strings.EqualFold(jobs[i].Name, name) {
			matched = &jobs[i]
			break
		}
	}
	if matched == nil {
		for i := range jobs {
			if strings.Contains(strings.ToLower(jobs[i].Name), lower) {
				matched = &jobs[i]
				break
			}
		}
	}
	if matched == nil {
		return marshalJSON(map[string]any{"error": "job not found: " + name, "available": jobs})
	}
	if err := cm.RunJobNow(matched.ID); err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "name": matched.Name, "id": matched.ID})
	}
	return marshalJSON(map[string]any{"triggered": true, "name": matched.Name, "id": matched.ID, "mode": "name"})
}

func (m *MCPServer) toolBuild() string {
	eff := m.resolveEffective()
	eff.mu.RLock()
	bi := eff.buildInfo
	st := eff.StartTime
	appName, appVer, appEnv, port := eff.appName, eff.appVersion, eff.appEnv, eff.serverPort
	eff.mu.RUnlock()
	if bi == nil {
		bi = map[string]any{"version": appVer, "go_version": runtime.Version()}
	}
	out := make(map[string]any, len(bi)+5)
	for k, v := range bi {
		out[k] = v
	}
	out["app_name"] = appName
	out["app_version"] = appVer
	out["app_env"] = appEnv
	out["port"] = port
	if !st.IsZero() {
		out["started_at"] = st.Format(time.RFC3339)
		out["uptime"] = time.Since(st).Round(time.Second).String()
		out["uptime_seconds"] = int64(time.Since(st).Seconds())
	}
	out["pid"] = os.Getpid()
	out["instance"] = eff.getIdentity()
	return marshalJSON(out)
}

func (m *MCPServer) getCachedHostname() string {
	m.mu.RLock()
	if m.cachedHostname != "" && time.Now().Before(m.cachedHostExpiry) {
		h := m.cachedHostname
		m.mu.RUnlock()
		return h
	}
	m.mu.RUnlock()
	hostname := ""
	if info, err := utils.GetNetworkInfo(); err == nil {
		hostname = info["hostname"]
	}
	m.mu.Lock()
	m.cachedHostname = hostname
	m.cachedHostExpiry = time.Now().Add(30 * time.Second)
	m.mu.Unlock()
	return hostname
}

func (m *MCPServer) getCachedCPUModel() string {
	m.mu.RLock()
	if m.cachedCPUModel != "" && time.Now().Before(m.cachedCPUExpiry) {
		c := m.cachedCPUModel
		m.mu.RUnlock()
		return c
	}
	m.mu.RUnlock()
	cpuModel := ""
	if info, err := cpu.Info(); err == nil && len(info) > 0 {
		cpuModel = info[0].ModelName
	}
	m.mu.Lock()
	m.cachedCPUModel = cpuModel
	m.cachedCPUExpiry = time.Now().Add(30 * time.Second)
	m.mu.Unlock()
	return cpuModel
}

func parseGoroutineDump(filter string, limit int) map[string]any {
	bufPtr := goroutineBufPool.Get().(*[]byte)
	buf := *bufPtr
	n := runtime.Stack(buf, true)
	var dump string
	if n == len(buf) {
		goroutineBufPool.Put(bufPtr)
		size := len(buf) * 2
		buf = make([]byte, size)
		n = runtime.Stack(buf, true)
		for n == len(buf) {
			size *= 2
			if size > 8<<20 {
				break
			}
			buf = make([]byte, size)
			n = runtime.Stack(buf, true)
		}
		dump = string(buf[:n])
	} else {
		dump = string(buf[:n])
		goroutineBufPool.Put(bufPtr)
	}

	type goroutineInfo struct {
		ID       int    `json:"id"`
		Function string `json:"function"`
		State    string `json:"state"`
		Stack    string `json:"stack"`
	}

	goroutines := []goroutineInfo{}
	lines := strings.Split(dump, "\n")
	var current *goroutineInfo
	var stackLines []string
	flush := func() {
		if current == nil {
			return
		}
		if len(stackLines) > 0 {
			current.Stack = strings.Join(stackLines, "\n")
		}
		goroutines = append(goroutines, *current)
		current = nil
		stackLines = nil
	}

	for _, line := range lines {
		if strings.HasPrefix(line, "goroutine ") {
			flush()
			g := &goroutineInfo{}
			rest := strings.TrimPrefix(line, "goroutine ")
			if idx := strings.Index(rest, " ["); idx >= 0 {
				idStr := strings.TrimSpace(rest[:idx])
				if id, err := strconv.Atoi(idStr); err == nil {
					g.ID = id
				}
				statePart := rest[idx+2:]
				if end := strings.Index(statePart, "]"); end >= 0 {
					g.State = strings.TrimSpace(statePart[:end])
					if comma := strings.Index(g.State, ","); comma >= 0 {
						g.State = strings.TrimSpace(g.State[:comma])
					}
				}
			}
			current = g
		} else if current != nil {
			if strings.HasPrefix(line, "\t") {
				stackLines = append(stackLines, RedactPath(line))
			} else if line != "" && current.Function == "" {
				current.Function = RedactPath(strings.TrimSpace(line))
			}
		}
	}
	flush()

	filtered := []goroutineInfo{}
	f := strings.ToLower(filter)
	for _, g := range goroutines {
		if f != "" && !strings.Contains(strings.ToLower(g.Function), f) && !strings.Contains(strings.ToLower(g.State), f) {
			continue
		}
		filtered = append(filtered, g)
	}

	total := len(filtered)
	if limit > 0 && len(filtered) > limit {
		filtered = filtered[:limit]
	}

	states := map[string]int{}
	for _, g := range filtered {
		states[g.State]++
	}

	return map[string]any{
		"count":      total,
		"returned":   len(filtered),
		"truncated":  limit > 0 && total > limit,
		"filter":     filter,
		"states":     states,
		"goroutines": filtered,
	}
}

func (m *MCPServer) toolGoroutines() string {
	return m.toolGoroutinesFiltered("", 500)
}

func (m *MCPServer) toolGoroutinesFiltered(filter string, limit int) string {
	eff := m.resolveEffective()
	key := filter + "|" + strconv.Itoa(limit)
	eff.mu.RLock()
	if eff.goroutineCache != "" && eff.goroutineKey == key && time.Now().Before(eff.goroutineExpiry) {
		cached := eff.goroutineCache
		eff.mu.RUnlock()
		return cached
	}
	eff.mu.RUnlock()
	v, _, _ := eff.sfGroup.Do("goroutine:"+key, func() (any, error) {
		eff.mu.RLock()
		if eff.goroutineCache != "" && eff.goroutineKey == key && time.Now().Before(eff.goroutineExpiry) {
			cached := eff.goroutineCache
			eff.mu.RUnlock()
			return cached, nil
		}
		eff.mu.RUnlock()
		result := marshalJSON(parseGoroutineDump(filter, limit))
		eff.mu.Lock()
		eff.goroutineCache = result
		eff.goroutineKey = key
		eff.goroutineExpiry = time.Now().Add(2 * time.Second)
		eff.mu.Unlock()
		return result, nil
	})
	return v.(string)
}

func (m *MCPServer) toolSystemControl(args map[string]any) (string, bool) {
	eff := m.resolveEffective()
	action := strings.TrimSpace(argString(args, "action"))
	switch action {
	case "gc":
		var before runtime.MemStats
		runtime.ReadMemStats(&before)
		runtime.GC()
		var after runtime.MemStats
		runtime.ReadMemStats(&after)
		return marshalJSON(map[string]any{
			"action":            "gc",
			"goroutines":        runtime.NumGoroutine(),
			"heap_alloc_before": before.HeapAlloc,
			"heap_alloc_after":  after.HeapAlloc,
			"heap_objects":      after.HeapObjects,
			"num_gc":            after.NumGC,
			"instance_id":       eff.getIdentity().InstanceID,
		}), false
	case "clear_cache":
		eff.mu.Lock()
		eff.dashboardCache = ""
		eff.dashboardExpiry = time.Time{}
		eff.resourcesCache = ""
		eff.resourcesExpiry = time.Time{}
		eff.memoryCache = ""
		eff.memoryExpiry = time.Time{}
		eff.configCache = ""
		eff.configExpiry = time.Time{}
		eff.goroutineCache = ""
		eff.goroutineExpiry = time.Time{}
		eff.goroutineKey = ""
		eff.mu.Unlock()
		eff.proxyMu.Lock()
		eff.proxyCache = nil
		eff.proxyMu.Unlock()
		return marshalJSON(map[string]any{
			"action":  "clear_cache",
			"cleared": []string{"dashboard", "resources", "memory", "config", "goroutines", "proxy"},
		}), false
	default:
		return marshalJSON(map[string]any{"error": "unknown action: " + action, "allowed": []string{"gc", "clear_cache"}}), true
	}
}

func RedactPath(s string) string {
	home, _ := os.UserHomeDir()
	if home != "" {
		s = strings.ReplaceAll(s, home, "[redacted]")
	}
	s = strings.ReplaceAll(s, "/Users/", "[redacted]/")
	return s
}
