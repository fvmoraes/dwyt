package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/fvmoraes/dwyt/internal/db"
	"github.com/fvmoraes/dwyt/internal/health"
	"github.com/fvmoraes/dwyt/internal/log"
	"github.com/fvmoraes/dwyt/internal/status"
	"github.com/fvmoraes/dwyt/internal/telemetry"
	"github.com/gin-gonic/gin"
)

func (ds *DashboardServer) apiHealth(c *gin.Context) {
	tools := make(map[string]status.ServiceState)
	for _, tool := range status.PollAllWithPaths(ds.codebasePath(), ds.rtkPath(), ds.headroomPath(), ds.projectObsidian() != nil).Tools {
		tools[tool.Name] = tool.Status
	}
	c.JSON(200, gin.H{
		"status":  "ok",
		"project": ds.defaultStatusProject(),
		"tools":   tools,
		"version": ds.currentReleaseVersion(),
	})
}

func (ds *DashboardServer) apiStatus(c *gin.Context) {
	project, err := ds.statusProjectPath(c.Query("path"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "path": c.Query("path")})
		return
	}
	c.JSON(http.StatusOK, ds.statusSnapshotForProject(project))
}

// defaultStatusProject snapshots the daemon's active project. Callers that
// render another registered project pass that path explicitly instead.
func (ds *DashboardServer) defaultStatusProject() string {
	if ds == nil {
		return ""
	}
	ds.projectMu.RLock()
	defer ds.projectMu.RUnlock()
	return ds.DefaultProject
}

// statusProjectPath resolves a project requested by a dashboard view without
// changing the daemon's active project. Explicit paths must be registered so a
// status request cannot cause graph metadata to be created for an arbitrary
// local directory.
func (ds *DashboardServer) statusProjectPath(requested string) (string, error) {
	project := strings.TrimSpace(requested)
	if project == "" {
		return ds.defaultStatusProject(), nil
	}
	if !projectDirExists(project) {
		return "", fmt.Errorf("project path does not exist or is not a directory")
	}
	if ds.Store != nil {
		if _, err := ds.Store.GetProjectByPath(project); err != nil {
			return "", fmt.Errorf("project is not registered")
		}
	}
	return project, nil
}

// pollSystemStatus is the sole probe source for both REST and SSE. Using the
// configured tool paths here keeps an external/local source from oscillating
// between its real REST state and a launcher-derived SSE state.
func (ds *DashboardServer) pollSystemStatus() *status.SystemStatus {
	return status.PollAllWithPaths(ds.codebasePath(), ds.rtkPath(), ds.headroomPath(), ds.projectObsidian() != nil)
}

func (ds *DashboardServer) statusSnapshotForProject(project string) *status.SystemStatus {
	return ds.statusProjectionForProject(ds.pollSystemStatus(), project)
}

// statusProjectionForProject copies the global probe result before adding a
// project-scoped component projection. Runtime and lifecycle evidence remain
// global; only capability uses project.
func (ds *DashboardServer) statusProjectionForProject(all *status.SystemStatus, project string) *status.SystemStatus {
	return ds.enrichSystemStatusForProject(cloneSystemStatus(all), project)
}

func cloneSystemStatus(all *status.SystemStatus) *status.SystemStatus {
	if all == nil {
		return nil
	}
	clone := *all
	clone.Tools = append([]status.ToolStatus(nil), all.Tools...)
	if all.ToolErrors != nil {
		clone.ToolErrors = make(map[string]string, len(all.ToolErrors))
		for key, value := range all.ToolErrors {
			clone.ToolErrors[key] = value
		}
	}
	return &clone
}

// enrichSystemStatus overlays the reconciler's lifecycle states and MCP
// activity on the probe-derived status. The probes answer "is the HTTP
// health endpoint answering right now"; the reconciler answers "what phase
// of its lifecycle is the managed service in" — both facts travel together
// so the UI never has to collapse unknown into offline.
func (ds *DashboardServer) enrichSystemStatus(all *status.SystemStatus) *status.SystemStatus {
	return ds.enrichSystemStatusForProject(all, ds.defaultStatusProject())
}

func (ds *DashboardServer) enrichSystemStatusForProject(all *status.SystemStatus, project string) *status.SystemStatus {
	if all == nil {
		return nil
	}
	if ds.RuntimeState != nil {
		for i := range all.Tools {
			t := &all.Tools[i]
			proc := rsNameForTool(t.Name)
			if proc == "" {
				continue
			}
			if info, ok := ds.RuntimeState.GetProcess(proc); ok {
				if info.State != "" {
					t.RuntimeState = info.State
				}
				// RuntimeState holds the reconciler's observed effective port. It
				// must override a probe's requested/stale value so legacy tools
				// and v2 components describe the same endpoint after a fallback.
				if info.EffectivePort > 0 {
					t.Port = info.EffectivePort
				} else if info.Port > 0 {
					t.Port = info.Port
				}
				if t.Error == "" && info.LastError != "" && info.State != "" && info.State != "healthy" {
					t.Error = info.LastError
				}
			}
			// Activity is reported only after a DWYT-owned endpoint observed a
			// call. Client-owned stdio remains unknown/configured, never offline.
			t.MCPActivity = string(ds.componentMCPActivity(proc))
		}
		all.ToolErrors = ds.RuntimeState.ToolErrorsSnapshot()
	}
	// v2 is additive: legacy tools[] remains populated while components[] is
	// assembled server-side from probes, lifecycle state, configuration and the
	// selected project's capabilities. The UI receives no raw boolean heuristic.
	all.Components = ds.buildComponentStatusesForProject(all, project)
	all.Status = status.OverallState(all.Components)
	all.ProjectPath = project
	return all
}

// rsNameForTool maps a status tool name to the runtime-state process key.
func rsNameForTool(tool string) string {
	switch tool {
	case "codebase-memory-mcp":
		return "codebase"
	case "headroom":
		return "headroom"
	case "obsidian":
		return "obsidian"
	default:
		return ""
	}
}

func (ds *DashboardServer) apiMetrics(c *gin.Context) {
	projectPath := c.Query("path")
	if projectPath == "" {
		projectPath = ds.defaultStatusProject()
	}
	details := ds.toolDetails(projectPath, c.Query("window"))
	c.JSON(200, gin.H{
		"rtk":          details["rtk"],
		"headroom":     details["headroom"],
		"codebase":     details["codebase-memory-mcp"],
		"obsidian":     details["obsidian"],
		"tool_details": details,
		"global":       calculateGlobalTokenSavings(details),
	})
}

func (ds *DashboardServer) apiRTKGain(c *gin.Context) {
	project, err := ds.statusProjectPath(c.Query("path"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, status.GetRTKMetricsForPathBinary(ds.rtkPath(), project))
}

func (ds *DashboardServer) apiServicesStatus(c *gin.Context) {
	all := status.PollAllWithPaths(ds.codebasePath(), ds.rtkPath(), ds.headroomPath(), ds.projectObsidian() != nil)
	c.JSON(200, all)
}

func (ds *DashboardServer) apiLogs(c *gin.Context) {
	service := c.Query("service")
	logs := make(map[string]string)

	pollLog := func(label, tool, procName, healthURL string, onDemand bool) string {
		binPath := ds.toolPath(tool)
		if _, err := os.Stat(binPath); err != nil {
			return fmt.Sprintf("%s: não instalado", label)
		}
		// Cross-platform: ask the process manager (PID tracked across OSes)
		// then fall back to an HTTP health probe for externally-started procs.
		if st := ds.ProcMan.Status(procName); st != nil && st.Running {
			return fmt.Sprintf("%s: rodando (PID %d)", label, st.PID)
		}
		if healthURL != "" && health.ProbeURL(healthURL) {
			return fmt.Sprintf("%s: online", label)
		}
		// On-demand stdio MCP servers are launched per-request by the AI
		// clients; they have no persistent HTTP endpoint, so "installed" means
		// "available", not "offline".
		if onDemand {
			return fmt.Sprintf("%s: disponível (sob demanda)", label)
		}
		return fmt.Sprintf("%s: offline", label)
	}

	if service == "" || service == "codebase" {
		logs["codebase-memory-mcp"] = pollLog("codebase-memory-mcp", "cbmcp", "codebase",
			fmt.Sprintf("http://127.0.0.1:%d%s", status.CodebasePort(), codebaseHealthPath), true)
	}
	if service == "" || service == "headroom" {
		logs["headroom"] = pollLog("headroom", "headroom", "headroom", fmt.Sprintf("http://127.0.0.1:%d/health", ds.headroomPort()), false)
	}
	if service == "" || service == "rtk" {
		if _, err := os.Stat(ds.rtkPath()); err == nil {
			logs["rtk"] = "rtk: disponível (ferramenta CLI)"
		} else {
			logs["rtk"] = "rtk: não instalado"
		}
	}
	if service == "" || service == "obsidian" {
		if ds.projectObsidian() == nil {
			logs["obsidian"] = "obsidian: inactive (no vault loaded)"
		} else {
			logs["obsidian"] = "obsidian: online (Obsidian vault)"
		}
	}

	c.JSON(200, gin.H{"logs": logs})
}

func (ds *DashboardServer) apiState(c *gin.Context) {
	if ds.RuntimeState == nil {
		c.JSON(200, gin.H{"error": "state not initialized"})
		return
	}
	c.JSON(200, ds.RuntimeState.Snapshot())
}

func (ds *DashboardServer) apiToolDetails(c *gin.Context) {
	projectPath := c.Query("path")
	if projectPath == "" {
		projectPath = ds.defaultStatusProject()
	}

	c.JSON(200, ds.toolDetails(projectPath, c.Query("window")))
}

func (ds *DashboardServer) toolDetails(projectPath, window string) map[string]*ToolDetail {
	details := map[string]*ToolDetail{
		"codebase-memory-mcp": ds.detailCBMCP(projectPath),
		"rtk":                 ds.detailRTK(projectPath),
		"headroom":            ds.detailHeadroom(),
		"obsidian":            ds.detailObsidian(projectPath),
	}
	for tool, d := range details {
		if d.Scope == "global" {
			// A daemon-wide proxy count has no project attribution.
			d.TokensSaved, d.Requests, d.CompressionPct = 0, 0, 0
		}
		d.Provenance = telemetry.MetricProvenance{"tokens_saved": telemetry.ProvenanceUnsupported}
		if projectPath == "" || d.Scope == "global" || d.UptimeSecs < 0 {
			continue
		}
		switch {
		case tool == "rtk" && d.Scope == "project":
			d.Provenance["tokens_saved"] = telemetry.ProvenanceObserved
			d.Provenance["total_commands"] = telemetry.ProvenanceObserved
		case d.EstimationSource != "":
			d.Scope = "project"
			d.Provenance["tokens_saved"] = telemetry.ProvenanceEstimated
		}
		if d.Requests > 0 {
			// Observed MCP traffic counts carry their own source.
			d.Provenance["requests"] = telemetry.ProvenanceObserved
		}
	}

	// Persist the cumulative metrics as timestamped deltas so the dashboard can
	// answer "how much did I save / run / index in the last hour / 24h / 7d?".
	// Recording is idempotent (only positive growth since the last poll).
	if ds.Store != nil && projectPath != "" && ds.lifecycleRunning() {
		ds.recordSavingsSnapshot(projectPath, details)
		// Memory engine maintenance rides the same poll cadence (A.08/A.04):
		// incremental sync + spool drain + hourly decay, all bounded.
		// Production serves requests only with the lifecycle running, so this
		// never spawns for a torn-down or direct-handler server whose store
		// and TempDir may already be going away.
		go ds.runMemoryMaintenance()
	}
	if since, ok := savingsWindowCutoff(window); ok {
		ds.applySavingsWindow(projectPath, details, since)
	}

	return details
}

// toolMetrics extracts the cumulative numeric counters of a tool that are
// meaningful to track over time, so the windowed view can scope every value
// on the card — not just tokens saved.
func toolMetrics(d *ToolDetail) map[string]int64 {
	saved, without := normalizeSavings(d)
	m := map[string]int64{"saved": saved, "without": without}
	if d.TotalCommands > 0 {
		m["commands"] = d.TotalCommands
	}
	if d.Requests > 0 {
		m["requests"] = d.Requests
	}
	if d.IndexedNodes > 0 {
		m["nodes"] = d.IndexedNodes
	}
	if d.IndexedEdges > 0 {
		m["edges"] = d.IndexedEdges
	}
	if d.MemoryCount > 0 {
		m["files"] = int64(d.MemoryCount)
	}
	if d.MemoryBytes > 0 {
		m["bytes"] = d.MemoryBytes
	}
	return m
}

// recordSavingsSnapshot stores the per-tool, per-metric delta since the
// previous poll, and prunes events past the largest supported window.
// lifecycleRunning reports whether the dashboard lifecycle is serving: in
// production, requests only arrive after the bind, so detached background
// work (memory maintenance) is spawned only in that state.
func (ds *DashboardServer) lifecycleRunning() bool {
	ds.lifecycleMu.Lock()
	defer ds.lifecycleMu.Unlock()
	return ds.lifecycleStarted && !ds.lifecycleStopping && !ds.shutdownStarted
}

// recordSavingsSnapshot persists the cumulative tool metrics as timestamped
// deltas so the dashboard can answer windowed questions.
func (ds *DashboardServer) recordSavingsSnapshot(projectPath string, details map[string]*ToolDetail) {
	pid := db.HashPath(projectPath)
	ds.savingsMu.Lock()
	defer ds.savingsMu.Unlock()
	for tool, d := range details {
		if d == nil || d.UptimeSecs == -1 {
			continue // tool not installed — skip
		}
		// Global-scope details (RTK without .rtk, the shared headroom proxy)
		// describe lifetime aggregates that are not this project's usage — and
		// a first poll would record the whole counter as one delta. Recording
		// them here would let global data resurface through windowed and
		// session sums, so the per-project ledger stays strictly project-scoped.
		if d.Scope == "global" || (tool == "rtk" && d.Provenance != nil && d.Provenance.For("tokens_saved") == telemetry.ProvenanceUnsupported) {
			continue
		}
		if err := ds.Store.RecordMetricDeltas(pid, tool, toolMetrics(d)); err != nil {
			log.Warn("status metric delta persistence failed", log.Fields{"project": projectPath, "tool": tool, "error": err.Error()})
		}
	}
	// Keep the event log bounded: nothing is queried beyond 7 days.
	if err := ds.Store.PruneMetricEvents(time.Now().Add(-8 * 24 * time.Hour).Unix()); err != nil {
		log.Warn("status metric event pruning failed", log.Fields{"project": projectPath, "error": err.Error()})
	}
}

// applySavingsWindow rewrites every counter on each card to reflect only the
// selected time window (and the selected project). Rate fields are recomputed
// from the windowed totals so the whole card stays internally consistent.
func (ds *DashboardServer) applySavingsWindow(projectPath string, details map[string]*ToolDetail, since int64) {
	pid := db.HashPath(projectPath)
	var sums map[string]map[string]int64
	if ds.Store != nil && projectPath != "" {
		if values, err := ds.Store.SumMetricsByTool(pid, since); err == nil {
			sums = values
		}
	}
	for tool, d := range details {
		if d == nil {
			continue
		}
		m := sums[tool]
		d.Provenance = telemetry.MetricProvenance{"tokens_saved": telemetry.ProvenanceUnsupported}
		if _, ok := m["saved"]; ok || m["without"] > 0 {
			source := telemetry.ProvenanceObserved
			if tool == "obsidian" || tool == "codebase-memory-mcp" {
				source = telemetry.ProvenanceEstimated
			}
			d.Provenance["tokens_saved"] = source
		}
		if _, ok := m["commands"]; ok {
			d.Provenance["total_commands"] = telemetry.ProvenanceObserved
		}
		if _, ok := m["requests"]; ok {
			d.Provenance["requests"] = telemetry.ProvenanceObserved
		}

		saved := m["saved"]
		without := m["without"]
		if without < saved {
			without = 0
		}
		with := without - saved
		if with < 0 {
			with = 0
		}

		d.TokensSaved = saved
		d.WithoutDWYTTokens = without
		d.WithDWYTTokens = with
		d.TokensUsed = with
		// Every rewritten counter is now a per-project ledger delta, so the
		// card must never render these values as a global fallback.
		d.Scope = "project"
		d.TotalCommands = m["commands"]
		d.Requests = m["requests"]
		d.IndexedNodes = m["nodes"]
		d.IndexedEdges = m["edges"]
		d.MemoryCount = int(m["files"])
		d.MemoryBytes = m["bytes"]

		// Rates are derived from the windowed totals, never lifetime.
		pct := 0.0
		if without > 0 {
			pct = float64(saved) / float64(without) * 100
		}
		if tool == "rtk" || d.PctSaved > 0 {
			d.PctSaved = pct
		}
		if tool == "headroom" || d.CompressionPct > 0 {
			d.CompressionPct = pct
		}
	}
}

// normalizeSavings mirrors calculateGlobalTokenSavings for a single tool,
// deriving the "without DWYT" baseline when the tool only reports savings.
func normalizeSavings(d *ToolDetail) (saved, without int64) {
	saved = d.TokensSaved
	if saved <= 0 {
		return 0, max(0, d.WithoutDWYTTokens)
	}
	without = d.WithoutDWYTTokens
	if without <= 0 {
		switch {
		case d.PctSaved > 0:
			without = int64(float64(saved) / (d.PctSaved / 100))
		case d.CompressionPct > 0:
			without = int64(float64(saved) / (d.CompressionPct / 100))
		case d.TokensUsed > 0:
			without = saved + d.TokensUsed
		default:
			return saved, 0
		}
	}
	if without < saved {
		without = 0
	}
	return saved, without
}

// savingsWindowCutoff maps a UI window label to a unix cutoff timestamp.
// An empty label or "all" means no window (use cumulative totals).
func savingsWindowCutoff(window string) (int64, bool) {
	var d time.Duration
	switch window {
	case "1h":
		d = time.Hour
	case "6h":
		d = 6 * time.Hour
	case "24h":
		d = 24 * time.Hour
	case "2d":
		d = 48 * time.Hour
	case "7d":
		d = 7 * 24 * time.Hour
	default:
		return 0, false
	}
	return time.Now().Add(-d).Unix(), true
}

type GlobalTokenSavings struct {
	Provenance        telemetry.MetricProvenance `json:"provenance"`
	WithoutDWYTTokens int64                      `json:"without_dwyt_tokens"`
	WithDWYTTokens    int64                      `json:"with_dwyt_tokens"`
	TokensSaved       int64                      `json:"tokens_saved"`
	EstimationSource  string                     `json:"estimation_source,omitempty"`
}

func calculateGlobalTokenSavings(details map[string]*ToolDetail) GlobalTokenSavings {
	var out GlobalTokenSavings
	hasLocalEstimates := false
	complete := true
	source := telemetry.ProvenanceUnsupported
	for _, d := range details {
		if d == nil || d.Scope == "global" || (d.Provenance != nil && d.Provenance.For("tokens_saved") == telemetry.ProvenanceUnsupported) {
			continue
		}
		saved, without := normalizeSavings(d)
		if saved == 0 && without == 0 && d.Provenance == nil {
			continue
		}
		source = telemetry.ProvenanceObserved
		out.TokensSaved += saved
		complete = complete && without >= saved
		out.WithoutDWYTTokens += without
		out.WithDWYTTokens += max(0, without-saved)
		if d.EstimationSource != "" || d.Provenance.For("tokens_saved") == telemetry.ProvenanceEstimated {
			hasLocalEstimates = true
		}
	}
	if hasLocalEstimates {
		source = telemetry.ProvenanceEstimated
		out.EstimationSource = "includes project MCP estimates"
	}
	baseline := source
	if !complete || out.WithoutDWYTTokens == 0 {
		out.WithoutDWYTTokens, out.WithDWYTTokens = 0, 0
		baseline = telemetry.ProvenanceUnsupported
	}
	out.Provenance = telemetry.MetricProvenance{"tokens_saved": source, "without_dwyt_tokens": baseline, "with_dwyt_tokens": baseline}
	return out
}

// Context handler and helpers moved to handlers_context.go

func isPortOpen(port int) bool {
	client := &http.Client{Timeout: 1 * time.Second}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d", port))
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return true
}

func fmtUptime(secs int64) string {
	if secs < 0 {
		return ""
	}
	if secs < 60 {
		return fmt.Sprintf("%ds", secs)
	}
	if secs < 3600 {
		return fmt.Sprintf("%dm %ds", secs/60, secs%60)
	}
	h := secs / 3600
	m := (secs % 3600) / 60
	return fmt.Sprintf("%dh %dm", h, m)
}

func installedSince(binPath string) (int64, string) {
	info, err := os.Stat(binPath)
	if err != nil {
		return -1, ""
	}
	secs := int64(time.Since(info.ModTime()).Seconds())
	return secs, fmtUptime(secs)
}

func (ds *DashboardServer) loadedRepos() []string {
	if ds.Store != nil {
		if pj, err := ds.Store.GetProjectByPath(ds.defaultStatusProject()); err == nil {
			return []string{pj.Path}
		}
	}
	return nil
}

func (ds *DashboardServer) detailCBMCP(projectPath string) *ToolDetail {
	d := &ToolDetail{Repos: ds.loadedRepos()}
	if projectPath != "" {
		d.Repos = []string{projectPath}
	}
	bin := ds.codebasePath()
	if _, err := os.Stat(bin); err != nil {
		d.UptimeSecs = -1
		return d
	}
	cs := ds.ProcMan.Status("codebase")
	if cs != nil && cs.Running {
		d.UptimeSecs = 0
		d.UptimeLabel = cs.Uptime
	} else {
		d.UptimeSecs = 0
		d.UptimeLabel = "installed"
	}
	if nodes, edges := ds.codebaseGraphStats(projectPath); nodes > 0 || edges > 0 {
		d.IndexedNodes = int64(nodes)
		d.IndexedEdges = int64(edges)
	}
	// Savings accrue only from real MCP usage, never from a freshly indexed but
	// unused graph. The ledger is credited when the dashboard observes a
	// codebase MCP call (graph UI opened, (re)index run).
	if ds.Store != nil && projectPath != "" {
		if calls, saved, without, err := ds.Store.GetMCPUsage(db.HashPath(projectPath), "codebase"); err == nil && calls > 0 && saved > 0 {
			applyTokenEstimate(d, saved, without-saved, "usage_ledger:codebase_mcp_calls", "estimated from code graph lookups actually performed via the MCP")
		}
	}
	return d
}

func (ds *DashboardServer) detailRTK(projectPath string) *ToolDetail {
	d := &ToolDetail{}
	bin := ds.rtkPath()
	if _, err := os.Stat(bin); err != nil {
		d.UptimeSecs = -1
		return d
	}
	secs, label := installedSince(bin)
	d.UptimeSecs = secs
	d.UptimeLabel = label

	var m *status.RTKMetrics
	if projectPath != "" {
		// Strictly project-scoped first.
		m = status.GetRTKMetricsForPathBinary(ds.rtkPath(), projectPath)
	}
	if m != nil {
		d.TokensSaved = m.TokensSaved
		d.TotalCommands = m.TotalCommands
		d.PctSaved = m.PctSaved
		d.Scope = "project"
		d.WithoutDWYTTokens = m.TotalInput
		d.WithDWYTTokens = max(0, m.TotalInput-m.TokensSaved)
	}
	if projectPath != "" {
		d.Repos = []string{projectPath}
	}
	return d
}

func (ds *DashboardServer) detailHeadroom() *ToolDetail {
	port := ds.headroomPort()
	d := &ToolDetail{ProxyPort: port, Scope: "global"}
	bin := ds.headroomPath()
	if _, err := os.Stat(bin); err != nil {
		d.UptimeSecs = -1
		return d
	}
	if caps := ds.headroomCapabilities(); caps.Known {
		d.Version = caps.Version.String()
	}
	hs := ds.ProcMan.Status("headroom")
	if hs != nil && hs.Running {
		d.UptimeSecs = 0
		d.UptimeLabel = hs.Uptime
	} else {
		d.UptimeSecs = 0
		d.UptimeLabel = "installed"
	}

	// Headroom is a single shared proxy; its /stats counters are global.
	statsURL := fmt.Sprintf("http://127.0.0.1:%d/stats", port)
	client := &http.Client{Timeout: 2 * time.Second}
	if resp, err := client.Get(statsURL); err == nil {
		defer func() { _ = resp.Body.Close() }()
		var stats map[string]interface{}
		if json.NewDecoder(resp.Body).Decode(&stats) == nil {
			d.TokensSaved = headroomTokensSaved(stats)
			d.Requests = headroomRequests(stats)
			d.CompressionPct = headroomCompressionPct(stats)
			if sm, ok := stats["summary"].(map[string]interface{}); ok {
				if mode, ok := sm["mode"].(string); ok && mode != "" {
					d.Mode = mode
				}
			}
			// A daemon-wide proxy counter has no project attribution: the raw
			// values stay in the global detail, but the project projection
			// exposes them only through scope "global" (never as project data).
			d.Provenance = telemetry.MetricProvenance{"tokens_saved": telemetry.ProvenanceUnsupported}
		}
	}

	d.Repos = nil
	return d
}

// headroomTokensSaved digs the savings out of the headroom /stats payload,
// tolerating schema differences across headroom versions:
//   - persistent_savings.lifetime.tokens_saved (older)
//   - summary.compression.total_tokens_saved_with_cli_filtering / _with_rtk
//   - top-level tokens_saved
func headroomTokensSaved(stats map[string]interface{}) int64 {
	if ps, ok := stats["persistent_savings"].(map[string]interface{}); ok {
		if lt, ok := ps["lifetime"].(map[string]interface{}); ok {
			if v, ok := lt["tokens_saved"].(float64); ok && v > 0 {
				return int64(v)
			}
		}
	}
	if sm, ok := stats["summary"].(map[string]interface{}); ok {
		if cp, ok := sm["compression"].(map[string]interface{}); ok {
			for _, key := range []string{
				"total_tokens_saved_with_cli_filtering",
				"total_tokens_saved_with_rtk",
				"total_tokens_removed",
			} {
				if v, ok := cp[key].(float64); ok && v > 0 {
					return int64(v)
				}
			}
		}
	}
	if v, ok := stats["tokens_saved"].(float64); ok {
		return int64(v)
	}
	return 0
}

func headroomRequests(stats map[string]interface{}) int64 {
	if sm, ok := stats["summary"].(map[string]interface{}); ok {
		if v, ok := sm["api_requests"].(float64); ok && v > 0 {
			return int64(v)
		}
	}
	if rq, ok := stats["requests"].(map[string]interface{}); ok {
		if v, ok := rq["total"].(float64); ok {
			return int64(v)
		}
	}
	if v, ok := stats["requests"].(float64); ok {
		return int64(v)
	}
	return 0
}

func headroomCompressionPct(stats map[string]interface{}) float64 {
	if sm, ok := stats["summary"].(map[string]interface{}); ok {
		if cp, ok := sm["compression"].(map[string]interface{}); ok {
			if v, ok := cp["avg_compression_pct"].(float64); ok {
				return v
			}
		}
	}
	if v, ok := stats["compression_pct"].(float64); ok {
		return v
	}
	return 0
}

func (ds *DashboardServer) detailObsidian(projectPath string) *ToolDetail {
	d := &ToolDetail{Repos: []string{projectPath}}
	if projectPath != ds.defaultStatusProject() {
		d.UptimeSecs = -1
		return d
	}
	pb := ds.projectObsidian()
	if pb == nil || pb.ProjectPath != projectPath {
		d.UptimeSecs = -1
		return d
	}
	stats := pb.Stats()
	if files, ok := stats["total_files"].(int); ok {
		d.MemoryCount = files
	}
	if totalBytes, ok := stats["total_bytes"].(int64); ok {
		d.MemoryBytes = totalBytes
	}
	// Savings accrue only from real Obsidian MCP calls (search / summarize /
	// save-context). A vault that exists but is never queried stays at zero.
	if ds.Store != nil && projectPath != "" {
		if calls, saved, without, err := ds.Store.GetMCPUsage(db.HashPath(projectPath), "obsidian"); err == nil && calls > 0 {
			if saved > 0 {
				applyTokenEstimate(d, saved, without-saved, "usage_ledger:obsidian_mcp_calls", "estimated from vault retrievals actually performed via the MCP")
			}
			// Retrieval counts are observed traffic, not estimates.
			d.Requests = calls
		}
	}
	if lu, ok := stats["last_updated"].(string); ok {
		d.LastUpdated = lu
		if t, err := time.Parse(time.RFC3339, lu); err == nil {
			d.UptimeSecs = int64(time.Since(t).Seconds())
			d.UptimeLabel = fmtUptime(d.UptimeSecs)
		}
	}
	if d.UptimeLabel == "" {
		d.UptimeSecs = 0
		d.UptimeLabel = "online"
	}
	return d
}

func applyTokenEstimate(d *ToolDetail, saved, used int64, source, basis string) {
	d.TokensSaved = saved
	d.TokensUsed = used
	d.WithDWYTTokens = used
	d.WithoutDWYTTokens = saved + used
	d.EstimationSource = source
	if saved > 0 {
		d.SavingsBasis = basis
	}
}

func estimateCodebaseTokenSavings(nodes, edges int) (saved, used int64) {
	if nodes <= 0 && edges <= 0 {
		return 0, 0
	}
	manualTokens := int64(nodes)*72 + int64(edges)*12
	mcpTokens := int64(1200 + nodes/10)
	if manualTokens <= mcpTokens {
		return 0, mcpTokens
	}
	return manualTokens - mcpTokens, mcpTokens
}

func estimateObsidianTokenSavings(files int, totalBytes int64) (saved, used int64) {
	if files <= 0 || totalBytes < 512 {
		return 0, 0
	}
	manualTokens := totalBytes / 4
	mcpTokens := int64(300 + files*60)
	if manualTokens <= mcpTokens {
		return 0, mcpTokens
	}
	return manualTokens - mcpTokens, mcpTokens
}

// codebaseCallEstimate approximates the tokens a single codebase MCP lookup
// (search_graph, trace_path, get_code_snippet, ...) saves versus exploring the
// code by hand. One lookup surfaces only a bounded slice of the graph, so the
// per-call saving scales with graph size but is capped — it must never claim
// the whole graph's worth of tokens per call.
// codebaseCallEstimate prices one observed codebase graph lookup, not one
// indexed repository. A compact graph query resolves a handful of relevant
// symbols; the manual alternative it avoids is locating and skimming those
// definitions. The cap reflects that: eight symbol-level reads (~64 tokens
// each) minus the ~120-token cost of the query itself — a deliberately
// conservative net figure. Earlier constants (25 nodes × 72 tokens) assumed
// every lookup replaced a full multi-file exploration and inflated the
// ledger ~4×; per-lookup savings are now bounded near 400 tokens.
func codebaseCallEstimate(nodes, edges int) (saved, used int64) {
	if nodes <= 0 && edges <= 0 {
		return 0, 0
	}
	avoided := int64(nodes)
	if avoided > 8 {
		avoided = 8
	}
	used = 120
	saved = avoided*64 - used
	if saved < 0 {
		saved = 0
	}
	return saved, used
}

// obsidianCallEstimate approximates the tokens a single Obsidian MCP retrieval
// (search / summarize / save-context) saves versus re-reading the vault by
// hand. A retrieval surfaces a handful of notes, not the whole vault, so the
// per-call saving is bounded by a few average-sized notes.
func obsidianCallEstimate(files int, totalBytes int64) (saved, used int64) {
	if files <= 0 || totalBytes < 512 {
		return 0, 0
	}
	avg := totalBytes / int64(files)
	notes := int64(files)
	if notes > 4 {
		notes = 4
	}
	used = 60
	saved = (avg*notes)/4 - used
	if saved < 0 {
		saved = 0
	}
	return saved, used
}

// recordMCPCall credits one observed MCP tool call to the viewing project's usage
// ledger. Legacy/UI callers use it; request-bound callers pass their own project
// via recordMCPCallForProject.
func (ds *DashboardServer) recordMCPCall(server, tool string) {
	ds.projectMu.RLock()
	project := ds.DefaultProject
	ds.projectMu.RUnlock()
	ds.recordMCPCallForProject(server, tool, project)
}

// recordMCPCallForProject credits one observed MCP tool call to the given
// project's usage ledger. The savings magnitude is per-call and bounded; the call
// is the unit, so "savings only after the MCP is called" holds for every server.
func (ds *DashboardServer) recordMCPCallForProject(server, tool, project string) {
	_ = tool
	if ds.Store == nil {
		return
	}
	if project == "" {
		return
	}
	pid := db.HashPath(project)
	switch server {
	case "codebase":
		nodes, edges := ds.codebaseGraphStats(project)
		saved, used := codebaseCallEstimate(nodes, edges)
		without := int64(0)
		if saved > 0 {
			without = saved + used
		}
		_ = ds.Store.AddMCPUsage(pid, "codebase", 1, saved, without)
	case "obsidian":
		ds.creditObsidianUsage()
	default:
		// Unknown server: count the call, attribute no savings.
		_ = ds.Store.AddMCPUsage(pid, server, 1, 0, 0)
	}
}
