package server

import (
	"fmt"

	"github.com/gin-gonic/gin"
)

// localOriginGuard protects the loopback API from two browser-based attacks
// that a localhost daemon is otherwise exposed to:
//   - DNS rebinding: the Host header must resolve to the loopback daemon.
//   - CSRF: browser cross-origin requests carry an Origin header; only the
//     daemon's own origin is allowed. Non-browser callers (CLI, MCP server)
//     send no Origin and are unaffected.
func localOriginGuard(port int) gin.HandlerFunc {
	allowedHosts := map[string]bool{
		fmt.Sprintf("localhost:%d", port): true,
		fmt.Sprintf("127.0.0.1:%d", port): true,
	}
	allowedOrigins := map[string]bool{
		fmt.Sprintf("http://localhost:%d", port): true,
		fmt.Sprintf("http://127.0.0.1:%d", port): true,
	}
	return func(c *gin.Context) {
		if !allowedHosts[c.Request.Host] {
			c.AbortWithStatusJSON(403, gin.H{"error": "forbidden host"})
			return
		}
		if origin := c.GetHeader("Origin"); origin != "" && !allowedOrigins[origin] {
			c.AbortWithStatusJSON(403, gin.H{"error": "forbidden origin"})
			return
		}
		c.Next()
	}
}

func registerRoutes(r *gin.Engine, ds *DashboardServer) {
	api := r.Group("/api")
	api.Use(localOriginGuard(ds.Port))
	api.Use(vaultLeaseGuard(ds))
	{
		api.GET("/health", ds.apiHealth)
		api.POST("/shutdown", ds.apiShutdown)
		api.GET("/status", ds.apiStatus)
		api.GET("/metrics", ds.apiMetrics)
		api.GET("/events", ds.apiSSE)
		api.POST("/headroom/start", ds.apiHeadroomStartPM)
		api.POST("/headroom/stop", ds.apiHeadroomStopPM)
		api.GET("/rtk/gain", ds.apiRTKGain)
		api.POST("/codebase/index", ds.apiCodebaseIndex)
		api.GET("/codebase/index/status", ds.apiCodebaseIndexStatus)
		api.POST("/setup/save", ds.apiSetupSave)
		api.POST("/tool-source/detect", ds.apiToolSourceDetect)
		api.GET("/setup/load", ds.apiSetupLoad)
		api.GET("/setup/status", ds.apiSetupStatus)
		api.GET("/fs/browse", ds.apiFsBrowse)
		api.POST("/services/start-all", ds.apiServicesStartAll)
		api.POST("/services/stop-all", ds.apiServicesStopAll)
		api.GET("/services/status", ds.apiServicesStatus)
		api.GET("/logs", ds.apiLogs)
		api.POST("/setup/install", ds.apiSetupInstall)
		api.GET("/install/status", ds.apiInstallStatus)
		api.GET("/cwd", ds.apiCwd)
		api.GET("/tool-details", ds.apiToolDetails)
		api.GET("/context", ds.apiContext)
		api.GET("/version/check", ds.apiVersionCheck)
		api.POST("/codebase/open-ui", ds.apiCodebaseOpenUI)
		api.GET("/headroom/stats-url", ds.apiHeadroomStatsURL)
		api.POST("/project/switch", ds.apiProjectSwitch)
		api.POST("/project/remove", ds.apiProjectRemove)
		api.GET("/projects", ds.apiProjectsList)
		api.GET("/projects/current", ds.apiProjectsCurrent)
		api.GET("/vault/migration-report", ds.apiVaultMigrationReport)
		api.POST("/vault/migrate", ds.apiVaultMigrate)
		// DWYT MCP Optimizer (v5). The stdio MCP shim is a thin client of these
		// endpoints so every AI client shares one optimizer state.
		api.POST("/optimizer/plan", ds.apiOptimizerPlan)
		api.GET("/optimizer/status", ds.apiOptimizerStatus)
		api.POST("/optimizer/register", ds.apiOptimizerRegister)
		api.GET("/optimizer/output-profile", ds.apiOptimizerOutputProfile)
		api.GET("/optimizer/cache-guidance", ds.apiOptimizerCacheGuidance)
		api.POST("/optimizer/compact", ds.apiOptimizerCompact)
		api.GET("/optimizer/raw", ds.apiOptimizerRaw)
		api.POST("/optimizer/usage", ds.apiOptimizerUsage)
		api.GET("/optimizer/housekeeper", ds.apiOptimizerHousekeeper)
		api.GET("/optimizer/memory-health", ds.apiOptimizerMemoryHealth)
		api.POST("/optimizer/route", ds.apiOptimizerRoute)
		// MCP Startup Tax diagnostics (Fine-Tuning §8): schema overhead,
		// measured and labeled estimated.
		api.GET("/diagnostics/startup-tax", ds.apiStartupTax)
		// Net savings derivation (Fine-Tuning §12.4): gross avoided minus
		// measurable overheads; unknown stays unknown, never zero.
		api.GET("/diagnostics/net-savings", ds.apiNetSavings)
		api.GET("/optimizer/policy", ds.apiOptimizerPolicy)
		// Brain v5: canonical memory, the Memory Compiler and the Housekeeper.
		api.GET("/housekeeper/status", ds.apiHousekeeperStatus)
		api.POST("/housekeeper/run", ds.apiHousekeeperRun)
		api.GET("/memory/canonical", ds.apiCanonicalList)
		api.POST("/memory/canonical", ds.apiCanonicalUpsert)
		api.POST("/memory/compile", ds.apiMemoryCompile)
		api.POST("/memory/migrate-v5", ds.apiBrainMigrateV5)
		api.GET("/config/v5", ds.apiV5Config)
		// Telemetry: the request/task ledger behind cost-per-completed-task.
		api.GET("/telemetry/summary", ds.apiTelemetrySummary)
		api.GET("/telemetry/timeseries", ds.apiTelemetryTimeseries)

		// Native Memory Engine (Phase A): real counters, hook ingestion and the
		// opt-in Level 3 (dreaming) surface. Routes are local-only like the rest.
		api.GET("/memory/stats", ds.apiMemoryStats)
		api.POST("/memory/events", ds.apiMemoryEvent)
		api.GET("/memory/dream", ds.apiMemoryDream)
		api.POST("/memory/dream", ds.apiMemoryDream)
		api.GET("/memory/briefing", ds.apiMemoryBriefing)
		api.GET("/memory/handoff", ds.apiMemoryHandoff)
		api.POST("/memory/handoff", ds.apiMemoryHandoff)
		api.GET("/memory/lint", ds.apiMemoryLint)
		api.GET("/telemetry/requests", ds.apiTelemetryRequests)
		api.POST("/telemetry/task/complete", ds.apiTelemetryTaskComplete)
		// Session: the per-sitting view of savings and observed LLM throughput.
		api.GET("/session/summary", ds.apiSessionSummary)
		api.POST("/stats/reset", ds.apiStatsReset)
		api.GET("/obsidian/status", ds.apiObsidianStatus)
		api.GET("/obsidian/search", ds.apiObsidianSearch)
		api.POST("/obsidian/save", ds.apiObsidianSave)
		api.POST("/obsidian/context", ds.apiObsidianSaveContext)
		api.POST("/obsidian/summarize", ds.apiObsidianSummarize)
		api.POST("/obsidian/open", ds.apiObsidianOpen)
		api.POST("/obsidian/open-dir", ds.apiObsidianOpenDir)
		api.POST("/obsidian/install", ds.apiObsidianInstall)
		api.GET("/obsidian/install-status", ds.apiObsidianInstallStatus)
		api.POST("/services/codebase/start", ds.apiCodebaseStart)
		api.POST("/services/codebase/stop", ds.apiCodebaseStop)
		api.GET("/services/codebase/status", ds.apiCodebaseStatus)
		api.GET("/services/codebase/logs", ds.apiCodebaseLogs)
		api.POST("/services/headroom/start", ds.apiHeadroomStartPM)
		api.POST("/services/headroom/stop", ds.apiHeadroomStopPM)
		api.GET("/services/headroom/status", ds.apiHeadroomStatusPM)
		api.GET("/services/headroom/logs", ds.apiHeadroomLogsPM)
		api.GET("/state", ds.apiState)
		api.GET("/mcp/registry", ds.apiMCPRegistry)
		api.POST("/mcp/configure", ds.apiMCPConfigure)
		api.POST("/mcp/services/start", ds.apiMCPStart)
		api.POST("/mcp/services/stop", ds.apiMCPStop)
		api.POST("/mcp/services/restart", ds.apiMCPRestart)
		api.GET("/mcp/services/status", ds.apiMCPStatus)
		api.GET("/mcp/services/logs", ds.apiMCPLogs)
		api.POST("/mcp/usage", ds.apiMCPUsage)
		api.GET("/kiro/power/status", ds.apiKiroPowerStatus)
		api.POST("/kiro/power/refresh", ds.apiKiroPowerRefresh)
	}
}
