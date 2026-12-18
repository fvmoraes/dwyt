package server

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/fvmoraes/dwyt/internal/brain"
	"github.com/fvmoraes/dwyt/internal/db"
	"github.com/fvmoraes/dwyt/internal/log"
	"github.com/fvmoraes/dwyt/internal/memory"
	"github.com/gin-gonic/gin"
)

// ── Native Memory Engine wiring (Phase A) ───────────────────────────────────
//
// The engine is constructed lazily on first use, never in the critical boot
// path (the spec forbids slowing startup). One engine serves every registered
// project: the vault resolver maps a project hash to its vault directory via
// the registration store, with a small cache for the current vault.

var (
	memoryMu        sync.RWMutex
	memoryVaultDirs = map[string]string{} // project hash → vault dir
)

// MemoryEngine returns the lazily-built engine (nil when storage is absent or
// the server is shutting down — constructing one over a closed store is what
// left "database is closed" warnings and vault writes racing test cleanup).
func (ds *DashboardServer) MemoryEngine() *memory.Engine {
	if ds.Store == nil {
		return nil
	}
	ds.lifecycleMu.Lock()
	stopping := ds.lifecycleStopping || ds.shutdownStarted
	ds.lifecycleMu.Unlock()
	if stopping {
		return nil
	}
	ds.memoryOnce.Do(func() {
		store, err := memory.New(ds.Store.DB())
		if err != nil {
			log.Warn("memory engine unavailable", log.Fields{"error": err.Error()})
			return
		}
		vault := memory.NewVaultIO(func(projectID string) (string, bool) {
			if dir, ok := memoryVaultDir(ds, projectID); ok {
				return dir, true
			}
			return "", false
		})
		engine := memory.NewEngine(store, vault, memory.DefaultOptions())
		// Level 3 (dreaming) is opt-in: the stored config decides.
		if cfg, ok := loadDreamConfig(ds.DwytHome); ok {
			if err := engine.ConfigureDreaming(cfg); err != nil {
				log.Warn("memory dreaming config rejected", log.Fields{"error": err.Error()})
			}
		}
		memoryMu.Lock()
		ds.Memory = engine
		memoryMu.Unlock()
	})
	memoryMu.RLock()
	defer memoryMu.RUnlock()
	return ds.Memory
}

// memoryVaultDir resolves (and caches) the vault directory for a project hash.
func memoryVaultDir(ds *DashboardServer, projectID string) (string, bool) {
	memoryMu.RLock()
	dir, ok := memoryVaultDirs[projectID]
	memoryMu.RUnlock()
	if ok {
		return dir, true
	}
	proj, err := ds.Store.GetProjectByID(projectID)
	if err != nil || proj == nil || proj.Path == "" {
		return "", false
	}
	// Adopting through NewProjectObsidian also migrates legacy layouts; the
	// result is cached so repeated calls stay cheap.
	pb, err := brain.NewProjectObsidian(ds.DwytHome, proj.Path)
	if err != nil {
		return "", false
	}
	dir = pb.GetBrainDir()
	memoryMu.Lock()
	memoryVaultDirs[projectID] = dir
	memoryMu.Unlock()
	return dir, true
}

// loadDreamConfig reads the user's Level 3 opt-in from DWYT_HOME. The file is
// absent unless the user explicitly created it — dreaming is off by default.
func loadDreamConfig(dwytHome string) (memory.DreamConfig, bool) {
	data, err := os.ReadFile(memoryDreamConfigPath(dwytHome))
	if err != nil {
		return memory.DefaultDreamConfig(), false
	}
	var cfg memory.DreamConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return memory.DefaultDreamConfig(), false
	}
	return cfg, true
}

func saveDreamConfig(dwytHome string, cfg memory.DreamConfig) error {
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	path := memoryDreamConfigPath(dwytHome)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0600)
}

func memoryDreamConfigPath(dwytHome string) string {
	return dwytHome + "/config/memory-dreaming.json"
}

// projectHashForPath resolves the stable hash of a registered project path.
func (ds *DashboardServer) projectHashForPath(path string) string {
	if path == "" {
		return ""
	}
	if ds.Store == nil {
		return db.HashPath(path)
	}
	if proj, err := ds.Store.GetProjectByPath(path); err == nil && proj != nil {
		return proj.ID
	}
	return ""
}

// apiMemoryStats serves the dashboard's Memory Intelligence panel (A.29) with
// real engine counters only.
func (ds *DashboardServer) apiMemoryStats(c *gin.Context) {
	engine := ds.MemoryEngine()
	if engine == nil {
		c.JSON(http.StatusOK, gin.H{"available": false, "reason": "memory engine unavailable"})
		return
	}
	project := c.Query("project")
	if project == "" {
		project = ds.defaultStatusProject()
	}
	pid := ds.projectHashForPath(project)
	if pid == "" {
		c.JSON(http.StatusOK, gin.H{"available": false, "reason": "no registered project"})
		return
	}
	stats, err := engine.Stats(pid)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"available": true, "stats": stats})
}

// apiMemoryEvent ingests one hook event over HTTP (the CLI path writes the
// spool directly). The response returns immediately: hooks must never block.
func (ds *DashboardServer) apiMemoryEvent(c *gin.Context) {
	engine := ds.MemoryEngine()
	if engine == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "memory engine unavailable"})
		return
	}
	var ev memory.CaptureEvent
	if err := c.ShouldBindJSON(&ev); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	// A registered project only: an arbitrary cwd from an agent must never
	// phantom-project a vault. The payload keeps the original path so the
	// spool can re-resolve the registration at processing time.
	pid := ds.projectHashForPath(ev.Project)
	if pid == "" {
		c.JSON(http.StatusAccepted, gin.H{"status": "dropped", "reason": "project not registered"})
		return
	}
	queued, err := engine.EnqueueSpool(ev)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	// Process what is due right away; bounded work, still fast.
	if _, err := engine.ProcessSpool(c.Request.Context(), func(p string) string { return ds.projectHashForPath(p) }, 8); err != nil {
		log.Warn("memory spool partial", log.Fields{"error": err.Error()})
	}
	c.JSON(http.StatusOK, gin.H{"status": map[bool]string{true: "queued", false: "duplicate"}[queued]})
}

// apiMemoryDream exposes the Level 3 configuration and run endpoints. Enabled
// stays false unless the user opted in via the config file or this endpoint.
func (ds *DashboardServer) apiMemoryDream(c *gin.Context) {
	engine := ds.MemoryEngine()
	if engine == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "memory engine unavailable"})
		return
	}
	switch c.Query("action") {
	case "", "status":
		c.JSON(http.StatusOK, gin.H{"config": memory.DreamConfigOf(engine)})
	case "configure":
		var cfg memory.DreamConfig
		if err := c.ShouldBindJSON(&cfg); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if err := engine.ConfigureDreaming(cfg); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if err := saveDreamConfig(ds.DwytHome, cfg); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"config": cfg})
	case "run":
		var body struct {
			Kind  string `json:"kind"`
			Topic string `json:"topic"`
		}
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		project := ds.defaultStatusProject()
		pid := ds.projectHashForPath(project)
		proposal, err := engine.Dream(c.Request.Context(), pid, memory.DreamAction{Kind: body.Kind, Topic: body.Topic})
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, proposal)
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "unknown action"})
	}
}

// processMemorySpool drains due captures. Called from the status poll so a
// daemon restart alone never loses queued events (A.08).
func (ds *DashboardServer) processMemorySpool() {
	engine := ds.MemoryEngine()
	if engine == nil {
		return
	}
	start := time.Now()
	n, err := engine.ProcessSpool(context.Background(), func(p string) string { return ds.projectHashForPath(p) }, 16)
	if err != nil {
		log.Warn("memory spool drain failed", log.Fields{"error": err.Error()})
		return
	}
	if n > 0 {
		log.Info("memory spool processed", log.Fields{"events": n, "ms": time.Since(start).Milliseconds()})
	}
}

// memoryProjectID resolves the active project's hash, or "" when unregistered.
func (ds *DashboardServer) memoryProjectID() string {
	return ds.projectHashForPath(ds.defaultStatusProject())
}

// apiMemoryBriefing serves the Session Briefing to the dwyt_obsidian MCP
// (A.10): compact, budgeted, real knowledge with references.
func (ds *DashboardServer) apiMemoryBriefing(c *gin.Context) {
	engine := ds.MemoryEngine()
	if engine == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "memory engine unavailable"})
		return
	}
	pid := ds.projectHashForPath(ds.defaultStatusProject())
	if pid == "" {
		c.JSON(http.StatusOK, gin.H{"available": false, "reason": "no registered project"})
		return
	}
	budget, _ := strconv.Atoi(c.Query("budget_tokens"))
	briefing, err := engine.Briefing(c.Request.Context(), pid, c.Query("goal"), budget*3/4)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, briefing)
}

// apiMemoryHandoff creates or reads cross-agent handoffs (A.12).
func (ds *DashboardServer) apiMemoryHandoff(c *gin.Context) {
	engine := ds.MemoryEngine()
	if engine == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "memory engine unavailable"})
		return
	}
	pid := ds.projectHashForPath(ds.defaultStatusProject())
	if pid == "" {
		c.JSON(http.StatusOK, gin.H{"available": false, "reason": "no registered project"})
		return
	}
	switch c.Query("action") {
	case "latest", "":
		m, err := engine.LatestHandoff(pid)
		if err != nil {
			c.JSON(http.StatusOK, gin.H{"available": false, "reason": "no handoff yet"})
			return
		}
		body, _ := engine.ReadNote(pid, m.Path)
		c.JSON(http.StatusOK, gin.H{"available": true, "memory": m, "body": body})
	case "create":
		var h memory.Handoff
		if err := c.ShouldBindJSON(&h); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		m, err := engine.SaveHandoff(pid, h)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "saved", "memory": m})
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "unknown action"})
	}
}

// apiMemoryLint exposes the consistency report (A.23). Read-only: lint flags,
// it never auto-fixes.
func (ds *DashboardServer) apiMemoryLint(c *gin.Context) {
	engine := ds.MemoryEngine()
	if engine == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "memory engine unavailable"})
		return
	}
	pid := ds.projectHashForPath(ds.defaultStatusProject())
	if pid == "" {
		c.JSON(http.StatusOK, gin.H{"available": false, "reason": "no registered project"})
		return
	}
	findings, err := engine.Lint(pid)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"available": true, "findings": findings})
}

// runMemoryMaintenance performs the periodic engine work: incremental vault
// sync, spool drain and (hourly) lifecycle decay. All bounded, all skippable
// when the engine is absent.
func (ds *DashboardServer) runMemoryMaintenance() {
	// Track from the very start so shutdown can wait for this goroutine
	// before the store and the test environment disappear underneath it.
	ds.memoryMaintWG.Add(1)
	defer ds.memoryMaintWG.Done()
	ds.lifecycleMu.Lock()
	stopping := ds.lifecycleStopping || ds.shutdownStarted
	lifecycleCtx := ds.lifecycleCtx
	ds.lifecycleMu.Unlock()
	if stopping {
		return
	}
	engine := ds.MemoryEngine()
	if engine == nil {
		return
	}
	// Cancellation derives from the lifecycle context: Shutdown cancels it,
	// so an in-flight pass aborts instead of writing after teardown.
	ctx := context.Background()
	if lifecycleCtx != nil {
		ctx = lifecycleCtx
	}
	ds.memoryMaintMu.Lock()
	defer ds.memoryMaintMu.Unlock()
	// A new cycle cancels the previous goroutine: maintenance never piles up
	// and never outlives the poll that started it.
	if ds.memoryMaintCancel != nil {
		ds.memoryMaintCancel()
	}
	maintCtx, cancel := context.WithCancel(ctx)
	ds.memoryMaintCancel = cancel
	project := ds.defaultStatusProject()
	pid := ds.projectHashForPath(project)
	if pid == "" {
		return
	}
	if _, err := engine.Sync(maintCtx, pid); err != nil {
		log.Warn("memory sync failed", log.Fields{"error": err.Error()})
	}
	if _, err := engine.ProcessSpool(maintCtx, func(p string) string { return ds.projectHashForPath(p) }, 16); err != nil {
		log.Warn("memory spool drain failed", log.Fields{"error": err.Error()})
	}
	if now := time.Now().Unix(); now-ds.memoryLastDecay > 3600 {
		if _, err := engine.RunDecay(pid); err != nil {
			log.Warn("memory decay failed", log.Fields{"error": err.Error()})
		} else {
			ds.memoryLastDecay = now
		}
	}
}
