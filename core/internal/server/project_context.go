package server

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/fvmoraes/dwyt/internal/brain"
	"github.com/fvmoraes/dwyt/internal/db"
	"github.com/gin-gonic/gin"
)

// Multi-project context isolation.
//
// The daemon keeps ONE viewing project (DefaultProject / ProjectObsidian) for the
// dashboard. Operational MCP requests must NOT inherit it: a session bound to
// project B must read/write B's vault even while the UI shows project A. The MCP
// client therefore sends its bound project on every request (ProjectHeader); the
// helpers below resolve and validate that identity and serve a per-project vault.
//
// Guardrail (fail-open): an explicit but invalid/unregistered project rejects only
// the affected operation with an explicit error — it never falls back to another
// project's vault. Requests with no explicit project keep the legacy viewing
// behavior, so the UI and older clients are unchanged.

// projectHeader carries the request-bound project path. It matches
// mcp.ProjectHeader; it is duplicated here to avoid a server→mcp dependency.
const projectHeader = "X-Dwyt-Project"

// requestProjectPath resolves the operational project for a request: explicit
// header, then "project" query parameter, then the viewing default.
func (ds *DashboardServer) requestProjectPath(c *gin.Context) string {
	if p := strings.TrimSpace(c.GetHeader(projectHeader)); p != "" {
		return p
	}
	if p := strings.TrimSpace(c.Query("project")); p != "" {
		return p
	}
	ds.projectMu.RLock()
	defer ds.projectMu.RUnlock()
	return ds.DefaultProject
}

// requestHasExplicitProject reports whether the caller bound a specific project
// (header or query). The UI sends neither, so this distinguishes MCP sessions from
// dashboard calls without comparing paths.
func requestHasExplicitProject(c *gin.Context) bool {
	return strings.TrimSpace(c.GetHeader(projectHeader)) != "" ||
		strings.TrimSpace(c.Query("project")) != ""
}

// requestProjectID resolves the request-bound project's stable hash for telemetry
// attribution. It never consults the UI selection when the caller bound a project.
func (ds *DashboardServer) requestProjectID(c *gin.Context) string {
	project := ds.requestProjectPath(c)
	if project == "" {
		return "unknown"
	}
	return db.HashPath(project)
}

// requestObsidian returns the vault for the request's project. With no explicit
// project it returns the viewing vault (legacy/UI behavior). With an explicit
// project it validates the identity and returns that project's vault, rejecting an
// invalid or unregistered project for this operation only — never substituting a
// different project's vault.
func (ds *DashboardServer) requestObsidian(c *gin.Context) (*brain.ProjectObsidian, error) {
	explicit := strings.TrimSpace(c.GetHeader(projectHeader))
	if explicit == "" {
		explicit = strings.TrimSpace(c.Query("project"))
	}
	if explicit == "" {
		return ds.projectObsidian(), nil
	}

	path := filepath.Clean(explicit)
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return nil, fmt.Errorf("project path does not exist or is not a directory: %s", path)
	}
	// Only registered projects get a vault: this is the anti-ghost-vault rule.
	// An unregistered path is rejected, not silently scaffolded.
	if ds.Store != nil {
		if _, err := ds.Store.GetProjectByID(db.HashPath(path)); err != nil {
			return nil, fmt.Errorf("project is not registered in DWYT: %s", path)
		}
	}
	return ds.obsidianForProject(path)
}

// obsidianForProject returns the cached vault for a project path, constructing it
// lazily. The viewing project reuses the already-loaded ProjectObsidian so UI and
// request-bound operations on the same project share one instance. Other projects
// get their own vault and never swap the viewing pointer.
func (ds *DashboardServer) obsidianForProject(path string) (*brain.ProjectObsidian, error) {
	ds.projectMu.RLock()
	if path == ds.DefaultProject && ds.ProjectObsidian != nil &&
		db.HashPath(ds.ProjectObsidian.ProjectPath) == db.HashPath(path) {
		pb := ds.ProjectObsidian
		ds.projectMu.RUnlock()
		return pb, nil
	}
	ds.projectMu.RUnlock()

	ds.projectVaultsMu.Lock()
	defer ds.projectVaultsMu.Unlock()
	if ds.projectVaults == nil {
		ds.projectVaults = make(map[string]*brain.ProjectObsidian)
	}
	if pb, ok := ds.projectVaults[path]; ok {
		return pb, nil
	}
	pb, err := brain.NewProjectObsidian(ds.DwytHome, path)
	if err != nil {
		return nil, err
	}
	ds.projectVaults[path] = pb
	return pb, nil
}
