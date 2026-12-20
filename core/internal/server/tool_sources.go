package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/fvmoraes/dwyt/internal/log"
	"github.com/fvmoraes/dwyt/internal/mcpregistry"
	"github.com/fvmoraes/dwyt/internal/procman"
	"github.com/fvmoraes/dwyt/internal/state"
	"github.com/fvmoraes/dwyt/internal/toolsource"
)

// normalizeToolSources gives every Hub tool an explicit ownership mode. This
// keeps old setup records backward compatible: no recorded mode means the
// original DWYT-managed installer behavior.
func normalizeToolSources(config *Config) {
	if config == nil {
		return
	}
	config.ToolSources = toolsource.NormalizeAll(config.ToolSources)
}

// resolveExternalToolSources validates local selections before they are
// persisted or used. A missing external binary is an error rather than a
// reason to silently fall back to a DWYT-managed installation.
func resolveExternalToolSources(config *Config) error {
	if config == nil {
		return nil
	}
	normalizeToolSources(config)
	for _, tool := range toolsource.Tools() {
		source := config.ToolSources[tool]
		if !toolsource.IsExternal(source) {
			continue
		}
		path, err := toolsource.Detect(tool, source.Path)
		if err != nil {
			return fmt.Errorf("external %s: %w", tool, err)
		}
		source.Path = path
		config.ToolSources[tool] = source
	}
	return nil
}

func toolSourceFor(config Config, tool string) toolsource.Selection {
	return toolsource.Normalize(config.ToolSources[tool])
}

func toolIsExternal(config Config, tool string) bool {
	return toolsource.IsExternal(toolSourceFor(config, tool))
}

// configuredToolSources prefers the persisted runtime state so daemon routes
// continue using the same choice after the setup request has completed. The
// SQLite setup record is a fallback for old state.json files and tests.
func (ds *DashboardServer) configuredToolSources() map[string]toolsource.Selection {
	if ds.RuntimeState != nil {
		if sources := ds.RuntimeState.ToolSourcesSnapshot(); len(sources) > 0 {
			return toolsource.NormalizeAll(sources)
		}
	}
	if ds.Store != nil {
		if raw, err := ds.Store.GetConfig("setup"); err == nil {
			var config Config
			if json.Unmarshal([]byte(raw), &config) == nil {
				normalizeSetupConfig(&config)
				return config.ToolSources
			}
		}
	}
	return toolsource.NormalizeAll(nil)
}

// toolPath resolves only the selected owner. In external mode an unavailable
// path remains unavailable; it must never be replaced by DWYT's own launcher.
func (ds *DashboardServer) toolPath(tool string) string {
	return toolPathFor(ds.DwytBin, tool, ds.configuredToolSources())
}

func toolPathFor(dwytBin, tool string, sources map[string]toolsource.Selection) string {
	source := toolsource.NormalizeAll(sources)[tool]
	path, err := toolsource.Resolve(dwytBin, tool, source)
	if err == nil {
		return path
	}
	if toolsource.IsExternal(source) {
		// Retain the user's recorded path for status/error reporting. Returning
		// it (rather than a DWYT path) is the ownership safety boundary.
		return source.Path
	}
	return toolsource.ManagedPath(dwytBin, tool)
}

// configureRegistryToolSources points the Codebase MCP proxy at the exact
// selected executable. It changes DWYT's registry/config files only; it never
// changes the selected external executable.
func (ds *DashboardServer) configureRegistryToolSources(reg *mcpregistry.Registry) error {
	if reg == nil {
		return nil
	}
	sources := ds.configuredToolSources()
	source := sources[toolsource.ToolCodebase]
	path, err := toolsource.Resolve(ds.DwytBin, toolsource.ToolCodebase, source)
	if err != nil {
		return fmt.Errorf("resolve codebase source: %w", err)
	}
	return reg.SetCodebaseTarget(path)
}

type toolProcessSpec struct {
	service   string
	tool      string
	path      string
	healthURL string
	port      int
	args      []string
}

func (spec toolProcessSpec) equal(other toolProcessSpec) bool {
	return spec.service == other.service &&
		spec.tool == other.tool &&
		filepath.Clean(spec.path) == filepath.Clean(other.path) &&
		spec.healthURL == other.healthURL &&
		spec.port == other.port &&
		slices.Equal(spec.args, other.args)
}

func codebaseProcessArgs() []string {
	// ProcessManager substitutes port placeholders only when the complete
	// argument is {port}; embedding it in --port={port} passes the literal text.
	return []string{"--ui=true", "--port", "{port}"}
}

// headroomProcessArgs returns the proxy launch arguments shared by the initial
// registration (server.New) and every tool-source re-registration.
//
// --no-ccr-response-handling disables Headroom's server-side "buffered CCR"
// path: with the headroom_retrieve tool present, the OpenAI handler otherwise
// forces stream:false on the upstream request to resolve retrievals server-side
// and re-synthesizes a stream. The OpenAI Responses API authenticated via
// ChatGPT OAuth (Codex plan) rejects non-streaming requests with
// 400 "Stream must be set to true", which broke GPT-6.x (ChatGPT login) in
// OpenCode. Passing the flag on the command line — rather than relying on
// HEADROOM_NO_CCR_RESPONSE_HANDLING being inherited from the daemon's
// environment — keeps the fix durable across reinstall/sync and independent of
// how the daemon was started. Retrieval is then resolved client-side by the
// headroom_retrieve tool the OpenCode plugin exposes (upstream issue #3082).
func headroomProcessArgs() []string {
	// {port} must be a whole argument for ProcessManager's placeholder
	// substitution (see codebaseProcessArgs).
	return []string{"proxy", "--port", "{port}", "--no-ccr-response-handling"}
}

// applyToolSourceProcesses changes the launch target of long-lived Hub
// services in an already-running daemon. previousSources must be captured
// before the new setup is persisted so an unchanged save can remain a no-op
// and a failed handoff can restore the exact previous launch target.
func (ds *DashboardServer) applyToolSourceProcesses(previousSources map[string]toolsource.Selection, config Config) error {
	if ds.ProcMan == nil {
		return nil
	}
	normalizeSetupConfig(&config)
	previousSources = toolsource.NormalizeAll(previousSources)

	port := ds.headroomPort()
	if port <= 0 {
		port = configuredHeadroomPort()
	}
	codebaseArgs := codebaseProcessArgs()
	headroomArgs := headroomProcessArgs()

	plans := []struct {
		previous toolProcessSpec
		next     toolProcessSpec
	}{
		{
			previous: ds.toolProcessSpec("codebase", toolsource.ToolCodebase, previousSources, codebaseHealthPath, 9749, codebaseArgs...),
			next:     ds.toolProcessSpec("codebase", toolsource.ToolCodebase, config.ToolSources, codebaseHealthPath, 9749, codebaseArgs...),
		},
		{
			previous: ds.toolProcessSpec("headroom", toolsource.ToolHeadroom, previousSources, "/health", port, headroomArgs...),
			next:     ds.toolProcessSpec("headroom", toolsource.ToolHeadroom, config.ToolSources, "/health", port, headroomArgs...),
		},
	}

	// Resolve every destination before touching either process. In particular,
	// an external executable disappearing after request validation must not
	// stop a healthy service or leave a half-applied two-service transition.
	for i := range plans {
		path, err := toolsource.Resolve(ds.DwytBin, plans[i].next.tool, config.ToolSources[plans[i].next.tool])
		if err != nil {
			return fmt.Errorf("resolve replacement for %s: %w", plans[i].next.service, err)
		}
		if path == "" {
			return fmt.Errorf("no executable path resolved for %s", plans[i].next.tool)
		}
		plans[i].next.path = path
	}

	rollbacks := make([]func() error, 0, len(plans))
	for _, plan := range plans {
		rollback, err := ds.replaceToolProcess(plan.previous, plan.next)
		if err == nil {
			if rollback != nil {
				rollbacks = append(rollbacks, rollback)
			}
			continue
		}

		errs := []error{err}
		for i := len(rollbacks) - 1; i >= 0; i-- {
			if rollbackErr := rollbacks[i](); rollbackErr != nil {
				errs = append(errs, fmt.Errorf("rollback prior tool source transition: %w", rollbackErr))
			}
		}
		return errors.Join(errs...)
	}
	return nil
}

func (ds *DashboardServer) toolProcessSpec(service, tool string, sources map[string]toolsource.Selection, healthURL string, port int, args ...string) toolProcessSpec {
	return toolProcessSpec{
		service:   service,
		tool:      tool,
		path:      toolPathFor(ds.DwytBin, tool, sources),
		healthURL: healthURL,
		port:      port,
		args:      append([]string(nil), args...),
	}
}

// replaceToolProcess updates one ProcessManager registration while all process
// transitions remain serialized by ServiceReconciler. desired=stopped blocks a
// periodic pass from restarting the old spec in the stop/register window.
func (ds *DashboardServer) replaceToolProcess(previous, next toolProcessSpec) (func() error, error) {
	current := ds.ProcMan.Status(next.service)
	wasRunning := current != nil && current.Running
	// The spec's port is the durable REQUESTED port. A running instance may have
	// been moved to an effective fallback port, but that observation must not
	// overwrite the requested configuration on either spec: doing so would make
	// a transient fallback the next boot's request. Both specs keep their
	// original requested port so equality (no-op detection) and re-registration
	// remain in terms of configuration, not observation.
	if previous.equal(next) {
		return nil, nil
	}

	ctx := ds.lifecycleOperationContext()
	if wasRunning {
		if _, err := ds.stopManagedService(ctx, next.service); err != nil {
			return nil, fmt.Errorf("stop %s before changing its source: %w", next.service, err)
		}
	}

	ds.registerToolProcess(next)
	if wasRunning {
		status, err := ds.startToolProcess(next.service)
		if err != nil || status == nil || !status.Running {
			startErr := err
			if startErr == nil {
				startErr = fmt.Errorf("service did not report a running state")
			}
			rollbackErr := ds.restoreToolProcess(previous, true)
			if rollbackErr != nil {
				return nil, errors.Join(
					fmt.Errorf("start %s with its new source: %w", next.service, startErr),
					fmt.Errorf("restore previous %s source: %w", next.service, rollbackErr),
				)
			}
			return nil, fmt.Errorf("start %s with its new source (previous source restored): %w", next.service, startErr)
		}
		ds.recordToolProcess(next.service, status)
	}

	log.Info("tool source applied", log.Fields{"tool": next.tool, "service": next.service, "path": next.path})
	return func() error {
		return ds.restoreToolProcess(previous, wasRunning)
	}, nil
}

func (ds *DashboardServer) registerToolProcess(spec toolProcessSpec) {
	ds.ProcMan.Register(spec.service, spec.path, spec.healthURL, spec.port, spec.args...)
	// Register resets per-process flags; re-apply the session-keeper stdin
	// contract so a tool-source transition cannot silently break the
	// codebase daemon's lifetime binding.
	if spec.service == "codebase" {
		ds.ProcMan.SetKeepStdin(spec.service, true)
	}
}

func (ds *DashboardServer) startToolProcess(service string) (*procman.ServiceStatus, error) {
	return ds.startManagedService(ds.lifecycleOperationContext(), service)
}

func (ds *DashboardServer) restoreToolProcess(previous toolProcessSpec, wasRunning bool) error {
	ctx := ds.lifecycleOperationContext()
	if current := ds.ProcMan.Status(previous.service); current != nil && current.Running {
		if _, err := ds.stopManagedService(ctx, previous.service); err != nil {
			return fmt.Errorf("stop replacement %s: %w", previous.service, err)
		}
	}

	ds.registerToolProcess(previous)
	if !wasRunning {
		return nil
	}
	status, err := ds.startManagedService(ctx, previous.service)
	if err != nil {
		ds.recordToolProcessFailure(previous.service, err)
		return fmt.Errorf("restart previous %s: %w", previous.service, err)
	}
	if status == nil || !status.Running {
		err := fmt.Errorf("previous service did not report a running state")
		ds.recordToolProcessFailure(previous.service, err)
		return fmt.Errorf("restart previous %s: %w", previous.service, err)
	}
	ds.recordToolProcess(previous.service, status)
	return nil
}

// recordToolProcess records the observed result of a tool-source handoff
// without erasing the durable lifecycle projection the reconciler owns.
// SetProcessLifecycle preserves DesiredState, Ownership, RequestedPort and
// Identity (they are omitted here, so previous values survive) while updating
// only the freshly observed PID, effective port and health.
func (ds *DashboardServer) recordToolProcess(service string, status *procman.ServiceStatus) {
	if ds.RuntimeState == nil || status == nil {
		return
	}
	lifecycleState := svcStarting
	if status.Healthy {
		lifecycleState = svcHealthy
	}
	ds.RuntimeState.SetProcessLifecycle(stateProcessInfo(service, status, lifecycleState))
}

// recordToolProcessFailure records a failed handoff as an unhealthy
// observation. It must NOT remove the process: doing so would discard the
// operator's DesiredState, the RequestedPort and the reconciler-owned
// ownership/identity. The observation is invalidated (PID/effective cleared)
// and the error is surfaced, while the durable configuration is preserved.
func (ds *DashboardServer) recordToolProcessFailure(service string, err error) {
	if ds.RuntimeState == nil {
		return
	}
	ds.RuntimeState.InvalidateProcessObservation(service)
	ds.RuntimeState.SetProcessState(service, svcFailed, err.Error())
}

// stateProcessInfo maps an observed ServiceStatus into the lifecycle
// projection, leaving durable fields (DesiredState/Ownership/RequestedPort/
// Identity) unset so SetProcessLifecycle preserves them.
func stateProcessInfo(service string, status *procman.ServiceStatus, lifecycleState string) state.ProcessInfo {
	errMessage := status.Error
	if !status.Healthy && errMessage == "" {
		errMessage = "service state: " + lifecycleState
	}
	return state.ProcessInfo{
		Name: service, PID: status.PID,
		Port: status.Port, EffectivePort: status.Port,
		Healthy: status.Healthy, State: lifecycleState, LastError: errMessage,
	}
}
