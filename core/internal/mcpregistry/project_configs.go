package mcpregistry

import (
	"context"
	"fmt"
	"path/filepath"
)

// syncConfiguredTargets writes MCP configs only for the AI clients the user
// selected. An empty selection writes nothing — DWYT never touches configs for
// clients that were left unchecked in setup.
func (r *Registry) syncConfiguredTargets(projectPath string, clients []string, names []string) []string {
	return r.syncConfiguredTargetsContext(context.Background(), projectPath, clients, names)
}

func (r *Registry) syncConfiguredTargetsContext(ctx context.Context, projectPath string, clients []string, names []string) []string {
	if ctx == nil {
		ctx = context.Background()
	}
	sel := clientSet(clients)
	errors := []string{}

	// Global (machine-level) client configs.
	if ctx.Err() == nil && sel["claude"] {
		if err := r.syncClaudeDesktop(names); err != nil {
			errors = append(errors, "claude: "+err.Error())
		}
	}
	if ctx.Err() == nil && sel["codex"] {
		if err := r.syncCodexGlobal(names); err != nil {
			errors = append(errors, "codex: "+err.Error())
		}
	}

	if err := ctx.Err(); err != nil {
		errors = append(errors, err.Error())
		return errors
	}
	if projectPath == "" {
		return errors
	}

	// .mcp.json at the project root is read by both Claude Code and Codex.
	if sel["claude"] || sel["codex"] {
		if err := r.syncProjectMCP(projectPath, names); err != nil {
			errors = append(errors, "project: "+err.Error())
		}
	}

	for _, target := range []struct {
		client string
		name   string
		sync   func(string, []string) error
	}{
		{"claude", "claude-project", r.syncClaudeProject},
		{"copilot", "vscode", r.syncVSCode},
		{"cursor", "cursor", r.syncCursor},
		{"kiro", "kiro", r.syncKiro},
		{"opencode", "opencode", r.syncOpenCodeProject},
		{"windsurf", "windsurf", r.syncWindsurf},
		{"continue", "continue", r.syncContinue},
	} {
		if err := ctx.Err(); err != nil {
			errors = append(errors, err.Error())
			break
		}
		if !sel[target.client] {
			continue
		}
		if err := target.sync(projectPath, names); err != nil {
			errors = append(errors, target.name+": "+err.Error())
		}
	}
	return errors
}

// SyncProjectMCP writes the root .mcp.json used by Codex, Claude Code, and
// other project-scoped MCP clients.
func (r *Registry) SyncProjectMCP(projectPath string) error {
	return r.syncProjectMCP(projectPath, nil)
}

func (r *Registry) syncProjectMCP(projectPath string, names []string) error {
	return writeMergedMCPJSON(filepath.Join(projectPath, ".mcp.json"), "mcpServers", r.projectStdioServersFor(names, false), canonicalNamesForSync(names), false)
}

// SyncClaudeProject writes Claude Code's project-scoped MCP config.
func (r *Registry) SyncClaudeProject(projectPath string) error {
	return r.syncClaudeProject(projectPath, nil)
}

func (r *Registry) syncClaudeProject(projectPath string, names []string) error {
	return writeMergedMCPJSON(filepath.Join(projectPath, ".claude", "mcp.json"), "mcpServers", r.projectStdioServersFor(names, false), canonicalNamesForSync(names), false)
}

// SyncWindsurf writes Windsurf's project-scoped MCP config.
func (r *Registry) SyncWindsurf(projectPath string) error {
	return r.syncWindsurf(projectPath, nil)
}

func (r *Registry) syncWindsurf(projectPath string, names []string) error {
	return writeMergedMCPJSON(filepath.Join(projectPath, ".windsurf", "mcp.json"), "mcpServers", r.projectStdioServersFor(names, false), canonicalNamesForSync(names), false)
}

// SyncContinue writes Continue's project-scoped MCP config.
func (r *Registry) SyncContinue(projectPath string) error {
	return r.syncContinue(projectPath, nil)
}

func (r *Registry) syncContinue(projectPath string, names []string) error {
	return writeMergedMCPJSON(filepath.Join(projectPath, ".continue", "mcp.json"), "mcpServers", r.projectStdioServersFor(names, false), canonicalNamesForSync(names), false)
}

// SyncOpenCodeProject writes OpenCode's project-scoped local MCP config.
func (r *Registry) SyncOpenCodeProject(projectPath string) error {
	return r.syncOpenCodeProject(projectPath, nil)
}

func (r *Registry) syncOpenCodeProject(projectPath string, names []string) error {
	path := filepath.Join(projectPath, "opencode.json")
	config, _, err := readJSONObject(path)
	if err != nil {
		return err
	}
	if _, ok := config["$schema"]; !ok {
		config["$schema"] = "https://opencode.ai/config.json"
	}
	if value, ok := config["instructions"]; ok {
		if _, ok := value.([]interface{}); !ok {
			return fmt.Errorf("invalid OpenCode instructions: expected an array")
		}
	}
	config["instructions"] = ensureStringListItem(config["instructions"], "AGENTS.md")

	mcp, err := jsonObjectField(config, "mcp")
	if err != nil {
		return fmt.Errorf("invalid OpenCode config: %w", err)
	}
	// Existing flat configurations belong to v1. New projects use v2.
	_, nested := mcp["servers"]
	_, legacyPermissions := config["permission"]
	v2 := nested || (!legacyPermissions && (len(mcp) == 0 || mcp["timeout"] != nil))
	servers := mcp
	if v2 {
		servers, err = jsonObjectField(mcp, "servers")
		if err != nil {
			return fmt.Errorf("invalid OpenCode config: %w", err)
		}
		mcp["servers"] = servers
	}
	previous := make(map[string]map[string]interface{})
	for _, name := range canonicalNamesForSync(names) {
		if old, ok := servers[name].(map[string]interface{}); ok {
			previous[name] = old
		}
	}
	removeLegacyServerKeysFor(servers, names)
	removeCanonicalDWYTMCPEntries(servers, canonicalNamesForSync(names))
	for name, entry := range r.entriesForSync(names) {
		server := map[string]interface{}{
			"type":    "local",
			"command": opencodeCommand(entry),
		}
		if v2 {
			server["protocol"] = "legacy"
		}
		for key, value := range previous[name] {
			switch key {
			case "cwd", "timeout", "disabled", "enabled", "codemode", "protocol", "pool", "environment":
				server[key] = value
			}
		}
		if env := mcpServerEnv(name, entry); len(env) > 0 {
			merged, err := jsonObjectField(server, "environment")
			if err != nil {
				return err
			}
			for k, v := range env {
				merged[k] = v
			}
			server["environment"] = merged
		}
		servers[name] = server
	}
	config["mcp"] = mcp

	return writeJSONFile(path, config)
}

func (r *Registry) projectStdioServersFor(names []string, includeType bool) map[string]interface{} {
	servers := make(map[string]interface{})
	for name, entry := range r.entriesForSync(names) {
		servers[name] = mcpServerConfig(entry, includeType)
	}
	return servers
}

func opencodeCommand(entry MCPServerEntry) []interface{} {
	command := []interface{}{entry.Command}
	for _, arg := range entry.Args {
		command = append(command, arg)
	}
	return command
}

func ensureStringListItem(value interface{}, item string) []interface{} {
	list := []interface{}{}
	if existing, ok := value.([]interface{}); ok {
		list = append(list, existing...)
	}
	for _, v := range list {
		if s, ok := v.(string); ok && s == item {
			return list
		}
	}
	return append(list, item)
}
