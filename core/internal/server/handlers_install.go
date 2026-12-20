package server

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/fvmoraes/dwyt/internal/brain"
	"github.com/fvmoraes/dwyt/internal/install"
	"github.com/fvmoraes/dwyt/internal/integrate"
	"github.com/fvmoraes/dwyt/internal/kiropow"
	"github.com/fvmoraes/dwyt/internal/log"
	"github.com/fvmoraes/dwyt/internal/mcpregistry"
	"github.com/fvmoraes/dwyt/internal/toolsource"
	"github.com/gin-gonic/gin"
)

func (ds *DashboardServer) apiSetupInstall(c *gin.Context) {
	var config Config
	if err := c.BindJSON(&config); err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	normalizeSetupConfig(&config)
	if err := resolveExternalToolSources(&config); err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	headroomSkipped := contains(config.Tools, "headroom") && !toolIsExternal(config, toolsource.ToolHeadroom) && !shouldInstallHeadroom(config, ds.headroomCapabilities())

	ds.installMu.Lock()
	if ds.installing {
		ds.installMu.Unlock()
		c.JSON(200, gin.H{"status": "already_running"})
		return
	}
	ds.installing = true
	ds.installStatus = make(map[string]string)
	for _, t := range config.Tools {
		if t != "obsidian" && toolIsExternal(config, t) {
			ds.installStatus[t] = "external: " + toolSourceFor(config, t).Path
		} else if t == "headroom" && headroomSkipped {
			ds.installStatus[t] = "skipped: Codex ChatGPT login"
		} else {
			ds.installStatus[t] = "pending"
		}
	}
	if contains(config.Tools, "obsidian") {
		ds.installStatus["obsidian-mcp"] = "pending"
		if toolIsExternal(config, toolsource.ToolObsidian) {
			ds.installStatus["obsidian-app"] = "external: " + toolSourceFor(config, toolsource.ToolObsidian).Path
		} else {
			ds.installStatus["obsidian-app"] = "pending"
		}
	}
	ds.installMu.Unlock()

	c.JSON(200, gin.H{"status": "installing", "message": "Instalação iniciada. Acompanhe em /api/install/status."})

	go ds.runInstall(config, headroomSkipped)
}

func (ds *DashboardServer) apiInstallStatus(c *gin.Context) {
	ds.installMu.Lock()
	defer ds.installMu.Unlock()
	c.JSON(200, gin.H{
		"installing": ds.installing,
		"tools":      ds.installStatus,
	})
}

// runInstall executa o install em goroutine. setStatus mantém o map em
// memória (que o wizard consulta) e mirrora errors/skips no dwyt.log —
// sem o log persistente, fechar o wizard ou reiniciar o daemon perdia a
// causa de uma falha (foi como o bug do headroom passou despercebido).
func (ds *DashboardServer) runInstall(config Config, headroomSkipped bool) {
	normalizeSetupConfig(&config)
	defer func() {
		ds.installMu.Lock()
		ds.installing = false
		ds.installMu.Unlock()
	}()

	setStatus := func(tool, s string) {
		ds.installMu.Lock()
		ds.installStatus[tool] = s
		ds.installMu.Unlock()
		switch {
		case strings.HasPrefix(s, "error"):
			log.Error("install step failed", log.Fields{"tool": tool, "status": s})
		case strings.HasPrefix(s, "warning"):
			log.Warn("install step needs attention", log.Fields{"tool": tool, "status": s})
		case strings.HasPrefix(s, "skipped"):
			log.Info("install step skipped", log.Fields{"tool": tool, "status": s})
		}
	}
	// apiSetupInstall resolves sources before launching this goroutine. Keep the
	// state in sync here as well because tests and future callers may invoke
	// runInstall directly.
	if err := resolveExternalToolSources(&config); err != nil {
		setStatus("setup", "error: "+err.Error())
		return
	}
	previousSources := ds.configuredToolSources()
	ds.installTools(config, headroomSkipped, setStatus)
	if err := ds.applyToolSourceProcesses(previousSources, config); err != nil {
		setStatus("services", "error: "+err.Error())
		return
	}
	ds.syncSetupClients(config)
	if config.ProjectPath != "" {
		ds.integrateProject(config, setStatus)
	}

	config.Configured = true
	config.LastSetup = time.Now().Format(time.RFC3339)
	data, _ := json.Marshal(config)
	if ds.Store != nil {
		ds.Store.SetConfig("setup", string(data))
	}
}

func (ds *DashboardServer) installTools(config Config, headroomSkipped bool, setStatus func(string, string)) {
	for _, t := range config.Tools {
		if t == toolsource.ToolObsidian && toolIsExternal(config, t) {
			ds.installExternalObsidianBundle(toolSourceFor(config, t).Path, setStatus)
			continue
		}
		if toolIsExternal(config, t) {
			setStatus(t, "external: "+toolSourceFor(config, t).Path)
			continue
		}
		if t == "headroom" && headroomSkipped {
			setStatus(t, "skipped: Codex ChatGPT login")
			continue
		}
		setStatus(t, "installing")
		var err error
		switch t {
		case "cbmcp":
			err = install.CBMCP(ds.DwytBin)
			if err == nil {
				// A replaced binary cannot coordinate with agent sessions that
				// still run the previous build; report that instead of "ok".
				if w := install.CodebaseActivationWarning(install.CodebaseBinaryPath(ds.DwytBin),
					filepath.Join(ds.DwytHome, "codebase")); w != "" {
					setStatus(t, "warning: "+w)
					continue
				}
			}
		case "rtk":
			err = install.RTK(ds.DwytBin)
		case "headroom":
			err = install.Headroom(ds.DwytBin, ds.DwytHome)
			if err == nil {
				// The managed binary changed: re-detect capabilities before
				// the next eligibility/configuration decision.
				ds.invalidateHeadroomCapabilities()
			}
		case "obsidian":
			err = ds.installObsidianBundle(setStatus)
		case "obsidian-mcp":
			err = install.ObsidianMCP(ds.DwytBin)
		}
		if err != nil {
			setStatus(t, "error: "+err.Error())
		} else {
			setStatus(t, "ok")
		}
	}
}

// installExternalObsidianBundle retains DWYT's embedded stdio MCP (needed by
// the generated client configs) while explicitly leaving the selected desktop
// application untouched. In particular, InstallObsidianApp is never called in
// external mode.
func (ds *DashboardServer) installExternalObsidianBundle(path string, setStatus func(string, string)) {
	setStatus("obsidian", "external: "+path)
	setStatus("obsidian-app", "external: "+path)
	setStatus("obsidian-mcp", "installing")
	if err := install.ObsidianMCP(ds.DwytBin); err != nil {
		setStatus("obsidian-mcp", "error: "+err.Error())
		return
	}
	setStatus("obsidian-mcp", "ok: embedded DWYT MCP")
}

// installObsidianBundle agrupa MCP + app desktop sob a tool "obsidian".
// Retorna o erro do MCP (mais crítico) — o app é "best-effort": se falhar,
// reporta no status mas não derruba o bundle inteiro.
func (ds *DashboardServer) installObsidianBundle(setStatus func(string, string)) error {
	setStatus("obsidian-mcp", "installing")
	var mcpErr error
	if err := install.ObsidianMCP(ds.DwytBin); err != nil {
		setStatus("obsidian-mcp", "error: "+err.Error())
		mcpErr = err
	} else {
		setStatus("obsidian-mcp", "ok")
	}
	if isObsidianAppInstalled() {
		setStatus("obsidian-app", "ok")
	} else {
		setStatus("obsidian-app", "installing")
		if _, err := install.InstallObsidianApp(); err != nil {
			setStatus("obsidian-app", "error: "+err.Error())
		} else {
			setStatus("obsidian-app", "ok")
		}
	}
	return mcpErr
}

func (ds *DashboardServer) integrateProject(config Config, setStatus func(string, string)) {
	setStatus("integrate", "installing")
	clients := strings.Join(config.Ias, ",")
	if clients == "" {
		clients = strings.Join(config.Clients, ",")
	}
	integrate.Project(config.ProjectPath, clients, ds.DwytBin)
	if reg, err := mcpregistry.Load(); err == nil {
		if err := ds.configureRegistryToolSources(reg); err != nil {
			setStatus("mcp-config", "error: "+err.Error())
		} else if err := reg.ConfigureMCP(config.ProjectPath, splitClients(clients)); err != nil {
			setStatus("mcp-config", "error: "+err.Error())
		} else {
			setStatus("mcp-config", "ok")
		}
	}
	if ds.Store != nil {
		ds.Store.TouchProject(config.ProjectPath)
		ds.Store.SetConfig("project_path", config.ProjectPath)
	}
	if pb, err := brain.NewProjectObsidian(ds.DwytHome, config.ProjectPath); err == nil {
		pb.SetConfig(config.Ias, config.Tools)
		ds.projectMu.Lock()
		ds.DefaultProject = config.ProjectPath
		ds.StartCwd = config.ProjectPath
		ds.ProjectObsidian = pb
		ds.projectMu.Unlock()
		stats := pb.Stats()
		if c, ok := stats["total_files"].(int); ok {
			ds.RuntimeState.UpdateProjectObsidian(config.ProjectPath, c)
		}
	} else {
		setStatus("obsidian-vault", "error: "+err.Error())
	}
	ds.RuntimeState.SetCurrentProject(config.ProjectPath, filepath.Base(config.ProjectPath))
	setStatus("integrate", "ok")

	if contains(config.Tools, "cbmcp") {
		ds.indexCodebase(config, setStatus)
	}
	if contains(config.Ias, "kiro") || contains(config.Clients, "kiro") {
		setStatus("kiro-power", "installing")
		if _, err := kiropow.EnsurePower(ds.DwytHome, ds.DwytBin, config.ProjectPath); err != nil {
			setStatus("kiro-power", "error: "+err.Error())
		} else {
			setStatus("kiro-power", "ok")
		}
	}
}

func (ds *DashboardServer) indexCodebase(config Config, setStatus func(string, string)) {
	setStatus("index", "installing")
	argJSON, _ := json.Marshal(map[string]string{"repo_path": config.ProjectPath})
	indexCmd := exec.Command(toolPathFor(ds.DwytBin, toolsource.ToolCodebase, config.ToolSources), "cli", "index_repository", string(argJSON))
	indexCmd.Env = append(os.Environ(), "CBM_CACHE_DIR="+filepath.Join(ds.DwytHome, "codebase"))
	if err := indexCmd.Run(); err != nil {
		setStatus("index", "error: "+err.Error())
		return
	}
	if ds.Store != nil {
		nodes, edges := countCodebaseGraph(ds.DwytHome, config.ProjectPath)
		ds.Store.MarkIndexed(config.ProjectPath, nodes, edges)
	}
	setStatus("index", "ok")
}
