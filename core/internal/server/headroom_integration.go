package server

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/fvmoraes/dwyt/internal/codexauth"
	"github.com/fvmoraes/dwyt/internal/env"
	"github.com/fvmoraes/dwyt/internal/headroom"
	"github.com/fvmoraes/dwyt/internal/integrate"
	"github.com/fvmoraes/dwyt/internal/log"
)

// Headroom integration policy.
//
// Compatibility is capability-driven, not provider-driven: DWYT never
// restricts Headroom to a specific AI provider or model. The harness list
// below is DWYT's own client taxonomy (which harnesses have an integration
// path at all); provider, model, authentication and endpoint compatibility
// are determined by the installed upstream release and its transport.
//
// Integration modes:
//   - claude/codex/copilot: durable `headroom init` (targets discovered from
//     the installed CLI, with a known-good fallback).
//   - opencode: the upstream-bundled transparent transport plugin, which
//     preserves every provider's original authentication and base URL.
//   - cursor: manual base URL guidance (no durable init upstream).
//
// Codex authenticated through a ChatGPT subscription is only excluded when
// the installed Headroom predates native ChatGPT OAuth routing; modern
// releases preserve the subscription endpoint (no pay-as-you-go redirect).

var headroomEligibleClientMap = map[string]bool{
	"claude":   true,
	"codex":    true,
	"cursor":   true,
	"copilot":  true,
	"opencode": true,
}

type headroomInitTarget struct {
	name   string
	global bool
}

// fallbackHeadroomInitTargets is the known-good durable init set used when
// dynamic discovery from the installed CLI is unavailable.
var fallbackHeadroomInitTargets = map[string]headroomInitTarget{
	"claude":  {name: "claude"},
	"codex":   {name: "codex"},
	"copilot": {name: "copilot", global: true},
}

// headroomCapabilities detects (once per daemon lifetime, refreshed after an
// install) what the installed Headroom release supports. An undetectable
// binary yields Unknown capabilities; the install flow then assumes the
// release it is about to install is modern, while configuration of an
// existing binary stays conservative.
func (ds *DashboardServer) headroomCapabilities() headroom.Capabilities {
	ds.headroomMu.RLock()
	cached := ds.headroomCapsCache
	ds.headroomMu.RUnlock()
	if cached != nil {
		return *cached
	}
	caps := headroom.Detect(ds.headroomPath())
	ds.headroomMu.Lock()
	ds.headroomCapsCache = &caps
	ds.headroomMu.Unlock()
	return caps
}

// invalidateHeadroomCapabilities drops the cached detection after the
// managed binary changed (install/upgrade), so the next decision reflects
// the new release.
func (ds *DashboardServer) invalidateHeadroomCapabilities() {
	ds.headroomMu.Lock()
	ds.headroomCapsCache = nil
	ds.headroomInitTargetsCache = nil
	ds.headroomMu.Unlock()
}

// headroomInitTargets resolves the durable init targets supported by the
// installed CLI. Upstream additions are picked up without a DWYT change;
// discovery failure falls back to the last known-good set.
func (ds *DashboardServer) headroomInitTargets() map[string]headroomInitTarget {
	ds.headroomMu.RLock()
	cached := ds.headroomInitTargetsCache
	ds.headroomMu.RUnlock()
	if cached != nil {
		return cached
	}
	targets := make(map[string]headroomInitTarget, len(fallbackHeadroomInitTargets))
	for name, target := range fallbackHeadroomInitTargets {
		targets[name] = target
	}
	if discovered, ok := headroom.DiscoverInitTargets(ds.headroomPath()); ok {
		for name := range targets {
			if !discovered[name] {
				delete(targets, name)
			}
		}
		for name := range discovered {
			if _, known := targets[name]; !known {
				// A new upstream target: wire it with the default (local)
				// scope. Global scope stays an explicit per-client decision.
				targets[name] = headroomInitTarget{name: name}
			}
		}
	}
	ds.headroomMu.Lock()
	ds.headroomInitTargetsCache = targets
	ds.headroomMu.Unlock()
	return targets
}

func shouldInstallHeadroom(cfg Config, caps headroom.Capabilities) bool {
	return len(headroomEligibleClients(cfg, caps)) > 0
}

func headroomEligibleClients(cfg Config, caps headroom.Capabilities) []string {
	clientList := cfg.Ias
	if len(clientList) == 0 {
		clientList = cfg.Clients
	}
	// No selection means no eligible clients — Headroom is only relevant for
	// the clients the user actually chose.

	var result []string
	seen := make(map[string]bool)
	for _, c := range clientList {
		c = strings.TrimSpace(c)
		if c == "" || seen[c] {
			continue
		}
		if !headroomEligibleClientMap[c] {
			continue
		}
		// Capability gates only apply when a release was actually detected.
		// Unknown means "not installed yet": the install flow installs a
		// current release, which supports both paths.
		if caps.Known {
			if c == "codex" && !caps.ChatGPTOAuth && codexauth.UsesChatGPTLogin() {
				continue
			}
			if c == "opencode" && !caps.OpenCodeTransport {
				continue
			}
		}
		seen[c] = true
		result = append(result, c)
	}
	return result
}

// headroomInitArgs returns the safe, non-interactive durable setup command
// for a client. Its explicit port keeps a client from being configured for
// 8787 after ProcessManager selected a fallback.
func headroomInitArgs(client string, port int, targets map[string]headroomInitTarget) ([]string, bool) {
	target, ok := targets[client]
	if !ok || port < 1 || port > 65535 {
		return nil, false
	}
	args := []string{"init"}
	if target.global {
		args = append(args, "--global")
	}
	args = append(args, "--port", strconv.Itoa(port), target.name)
	return args, true
}

// headroomCommandEnv replaces all proxy endpoint variables in an inherited
// environment. This is required even though `init` receives --port: helpers
// invoked by Headroom and client-specific setup read these variables too.
// Custom upstreams behind the base URL variables are preserved through the
// Headroom forwarding variables so no request is silently redirected to a
// different provider or billing endpoint.
func headroomCommandEnv(base []string, port int) []string {
	values := map[string]string{
		"DWYT_HEADROOM_PORT": strconv.Itoa(port),
		"HEADROOM_PORT":      strconv.Itoa(port),
		"OPENAI_BASE_URL":    fmt.Sprintf("http://127.0.0.1:%d/v1", port),
		"ANTHROPIC_BASE_URL": fmt.Sprintf("http://127.0.0.1:%d", port),
	}
	for key, value := range env.UpstreamTargets(base, port) {
		values[key] = value
	}
	result := make([]string, 0, len(base)+len(values))
	for _, entry := range base {
		key, _, ok := strings.Cut(entry, "=")
		if ok {
			if _, replaced := values[strings.ToUpper(key)]; replaced {
				continue
			}
		}
		result = append(result, entry)
	}
	for _, key := range []string{"DWYT_HEADROOM_PORT", "HEADROOM_PORT", "OPENAI_BASE_URL", "ANTHROPIC_BASE_URL"} {
		result = append(result, key+"="+values[key])
	}
	for _, key := range env.SortedTargetKeys(env.UpstreamTargets(base, port)) {
		result = append(result, key+"="+values[key])
	}
	return result
}

func (ds *DashboardServer) configureHeadroomClients(projectPath string) {
	headroomBin := ds.headroomPath()
	if _, err := os.Stat(headroomBin); err != nil {
		return
	}
	port := ds.headroomPort()
	caps := ds.headroomCapabilities()
	targets := ds.headroomInitTargets()
	seen := make(map[string]bool)
	for _, c := range splitClients(ds.clientsString()) {
		if seen[c] {
			continue
		}
		seen[c] = true
		if c == "opencode" {
			ds.configureOpenCodeTransport(port)
			continue
		}
		if c == "codex" && codexauth.UsesChatGPTLogin() && !caps.ChatGPTOAuth {
			log.Info("headroom init skipped: installed Headroom predates ChatGPT OAuth routing", log.Fields{"client": c, "version": caps.Version.String()})
			continue
		}
		args, ok := headroomInitArgs(c, port, targets)
		if !ok {
			if c == "cursor" {
				log.Info("Headroom Cursor setup requires manual base URL", log.Fields{"client": c, "url": fmt.Sprintf("http://127.0.0.1:%d/v1", port)})
			}
			continue
		}
		cmd := launcherCommand(headroomBin, args...)
		cmd.Dir = projectPath
		cmd.Env = headroomCommandEnv(os.Environ(), port)
		if out, err := cmd.CombinedOutput(); err != nil {
			log.Warn("headroom durable init failed", log.Fields{"client": c, "port": port, "error": err.Error(), "output": string(out)})
		} else {
			log.Info("headroom durable init", log.Fields{"client": c, "port": port})
		}
	}
}

// configureOpenCodeTransport registers the upstream-bundled transport plugin
// in the user's OpenCode config. The plugin routes every provider through
// the proxy while preserving original authentication and upstream endpoints;
// DWYT never rewrites provider credentials or base URLs for OpenCode.
// Failure degrades to the original workflow: it is logged and surfaced in
// diagnostics, never fatal.
func (ds *DashboardServer) configureOpenCodeTransport(port int) {
	pluginDir := headroom.OpenCodePluginDir(ds.headroomPath(), ds.DwytHome)
	if pluginDir == "" {
		ds.setOpenCodeTransportError("bundled OpenCode transport plugin not found in the installed Headroom")
		return
	}
	configPath := integrate.OpenCodeConfigPath()
	if err := integrate.EnsureOpenCodeTransport(configPath, pluginDir, port); err != nil {
		ds.setOpenCodeTransportError(err.Error())
		return
	}
	ds.setOpenCodeTransportError("")
	log.Info("headroom OpenCode native transport configured", log.Fields{"port": port, "config": configPath, "mode": "native-transport"})
}

func (ds *DashboardServer) setOpenCodeTransportError(msg string) {
	if ds.RuntimeState == nil {
		return
	}
	ds.RuntimeState.SetToolError("headroom_opencode_transport", msg)
	if msg != "" {
		log.Warn("headroom OpenCode transport unavailable; original workflow preserved", log.Fields{"error": msg})
	}
}

// propagateOpenCodeTransportPort keeps an already-registered transport entry
// pointed at the effective proxy port after a fallback. It only updates an
// existing Headroom entry — it never creates a config the user does not have.
func (ds *DashboardServer) propagateOpenCodeTransportPort(port int) {
	if !containsString(splitClients(ds.clientsString()), "opencode") {
		return
	}
	pluginDir := headroom.OpenCodePluginDir(ds.headroomPath(), ds.DwytHome)
	if pluginDir == "" {
		return
	}
	configPath := integrate.OpenCodeConfigPath()
	current, present := integrate.OpenCodeTransportPort(configPath, pluginDir)
	if !present || current == port {
		return
	}
	if err := integrate.EnsureOpenCodeTransport(configPath, pluginDir, port); err != nil {
		ds.setOpenCodeTransportError(err.Error())
		return
	}
	log.Info("headroom OpenCode transport port updated", log.Fields{"port": port, "config": configPath})
}

func containsString(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}
