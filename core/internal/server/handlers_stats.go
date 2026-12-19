package server

import (
	"net/http"

	"github.com/fvmoraes/dwyt/internal/db"
	"github.com/fvmoraes/dwyt/internal/log"
	"github.com/gin-gonic/gin"
)

// Statistics reset (POST /api/stats/reset).
//
// DWYT's usage statistics live in two ledgers of the same SQLite database:
// the activity ledger (tool metric events, MCP usage, Headroom savings) and
// the telemetry ledger (observed LLM request events, task outcomes). A reset
// clears both for one project — the dashboard's per-project button — or for
// every project at once — the `dwyt stats reset` CLI command. Project
// identity (registry rows, index metadata, vaults) is never touched: only
// usage numbers go away.

// statsResetRequest is the JSON body of POST /api/stats/reset. An empty
// project resets every project; a path resets only that project's ledgers.
type statsResetRequest struct {
	Project string `json:"project"`
}

// apiStatsReset wipes usage statistics. Destructive by definition, so the
// response reports exactly how many rows each ledger lost.
func (ds *DashboardServer) apiStatsReset(c *gin.Context) {
	if ds.Store == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "store not initialized"})
		return
	}
	var req statsResetRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		// An empty body means "reset everything" (the CLI's global scope).
		req = statsResetRequest{}
	}

	var (
		projectID string
		scope     = "all"
	)
	if req.Project != "" {
		projectID = db.HashPath(req.Project)
		scope = "project"
	}

	var (
		deleted          map[string]int64
		telemetryDeleted map[string]int64
		err              error
	)
	if projectID != "" {
		deleted, err = ds.Store.ResetProjectMetrics(projectID)
	} else {
		deleted, err = ds.Store.ResetAllMetrics()
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	telemetryDeleted = map[string]int64{}
	if ds.Telemetry != nil {
		telemetryDeleted, err = ds.Telemetry.Reset(projectID)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
	}

	log.Info("stats reset", log.Fields{
		"scope": scope, "project": req.Project, "deleted": len(deleted) + len(telemetryDeleted),
	})
	c.JSON(http.StatusOK, gin.H{
		"status":    "ok",
		"scope":     scope,
		"project":   req.Project,
		"deleted":   deleted,
		"telemetry": telemetryDeleted,
	})
}
