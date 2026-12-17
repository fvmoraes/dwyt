package integrate

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/fvmoraes/dwyt/internal/log"
)

// Hook integration (Phase A / A.05): registers DWYT's memory ingestion into
// the hooks that agents officially expose. The design rules:
//   - only officially supported hook surfaces are touched;
//   - user hooks are preserved verbatim — DWYT appends its own entries and
//     never rewrites or removes anything else;
//   - agents without hook support get nothing (documented in the matrix);
//   - the base flow never depends on hooks existing.
//
// The ingest command is local-only: it writes the event into DWYT's offline
// spool and returns immediately, so a hook can never slow an agent down.
const memoryHookCommand = "dwyt memory ingest"

// hookEntry is the minimal shape Claude Code writes into settings.json hooks.
// The command receives the event JSON on stdin.
type claudeHookEntry struct {
	Matcher  string                 `json:"matcher,omitempty"`
	Hooks    []map[string]any       `json:"hooks"`
	Extra    map[string]interface{} `json:"-"`
}

// SyncMemoryHooks wires DWYT memory capture into Claude Code's project hooks
// (settings.json): SessionStart, PreCompact and Stop. Idempotent by command
// match — a second sync adds nothing. Other agents are documented in the
// compatibility matrix instead of being guessed at.
func SyncMemoryHooks(projectPath string) error {
	if strings.TrimSpace(projectPath) == "" {
		return fmt.Errorf("memory hooks: project path required")
	}
	path := filepath.Join(projectPath, ".claude", "settings.json")
	config, err := readHookJSON(path)
	if err != nil {
		return fmt.Errorf("memory hooks: %w", err)
	}

	hooks, err := hookObjectField(config, "hooks")
	if err != nil {
		return fmt.Errorf("memory hooks: invalid hooks field: %w", err)
	}

	changed := false
	for _, event := range []struct{ name, matcher string }{
		{"SessionStart", ""},
		{"PreCompact", ""},
		{"Stop", ""},
	} {
		list, err := hookEventList(hooks, event.name)
		if err != nil {
			return fmt.Errorf("memory hooks: %w", err)
		}
		if hookListContains(*list, memoryHookCommand) {
			continue
		}
		entry := map[string]interface{}{
			"hooks": []map[string]interface{}{{
				"type":    "command",
				"command": memoryHookCommand + " --agent claude --kind " + strings.ToLower(event.name),
			}},
		}
		if event.matcher != "" {
			entry["matcher"] = event.matcher
		}
		*list = append(*list, entry)
		hooks[event.name] = *list // append may reallocate: write the grown slice back
		changed = true
	}

	if !changed {
		return nil // already registered — idempotent, no file rewrite
	}
	config["hooks"] = hooks
	if err := writeHookJSON(path, config); err != nil {
		return fmt.Errorf("memory hooks: %w", err)
	}
	log.Info("memory hooks registered", log.Fields{"agent": "claude", "path": path})
	return nil
}

// hookEventList returns a pointer to the matcher array for one hook event,
// creating it only when absent. A non-array value is the user's config error
// and is refused rather than replaced.
func hookEventList(hooks map[string]interface{}, event string) (*[]interface{}, error) {
	raw, exists := hooks[event]
	if !exists {
		list := []interface{}{}
		hooks[event] = list
		return &list, nil
	}
	list, ok := raw.([]interface{})
	if !ok {
		return nil, fmt.Errorf("%s must be an array, got %T", event, raw)
	}
	hooks[event] = list
	return &list, nil
}

// hookListContains reports whether the event list already carries a DWYT
// memory ingest command (any --kind), making the sync idempotent.
func hookListContains(list []interface{}, commandPrefix string) bool {
	for _, item := range list {
		entry, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		inner, ok := entry["hooks"].([]interface{})
		if !ok {
			continue
		}
		for _, h := range inner {
			hook, ok := h.(map[string]interface{})
			if !ok {
				continue
			}
			if cmd, ok := hook["command"].(string); ok && strings.HasPrefix(cmd, commandPrefix) {
				return true
			}
		}
	}
	return false
}

// RemoveMemoryHooks unregisters DWYT's hook entries (used by uninstall).
func RemoveMemoryHooks(projectPath string) error {
	path := filepath.Join(projectPath, ".claude", "settings.json")
	config, exists, err := readHookJSONExists(path)
	if err != nil || !exists {
		return err
	}
	hooks, ok := config["hooks"].(map[string]interface{})
	if !ok {
		return nil
	}
	changed := false
	for event, raw := range hooks {
		list, ok := raw.([]interface{})
		if !ok {
			continue
		}
		kept := make([]interface{}, 0, len(list))
		for _, item := range list {
			entry, ok := item.(map[string]interface{})
			if !ok {
				kept = append(kept, item)
				continue
			}
			inner, ok := entry["hooks"].([]interface{})
			if !ok {
				kept = append(kept, item)
				continue
			}
			filtered := make([]interface{}, 0, len(inner))
			for _, h := range inner {
				hook, ok := h.(map[string]interface{})
				if !ok {
					filtered = append(filtered, h)
					continue
				}
				if cmd, ok := hook["command"].(string); ok && strings.HasPrefix(cmd, memoryHookCommand) {
					changed = true
					continue // DWYT's entry: removed
				}
				filtered = append(filtered, h)
			}
			if len(filtered) == 0 {
				continue
			}
			entry["hooks"] = filtered
			kept = append(kept, entry)
		}
		if len(kept) == 0 {
			delete(hooks, event)
			changed = true
		} else if changed {
			hooks[event] = kept
		}
	}
	if !changed {
		return nil
	}
	return writeHookJSON(path, config)
}

// hookObjectField returns an object-valued field, creating it only when the
// field is absent. A present non-object is the user's configuration error and
// is refused rather than replaced.
func hookObjectField(config map[string]interface{}, key string) (map[string]interface{}, error) {
	raw, exists := config[key]
	if !exists {
		out := make(map[string]interface{})
		config[key] = out
		return out, nil
	}
	value, ok := raw.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("field %q must be a JSON object, got %T", key, raw)
	}
	return value, nil
}

// readHookJSON reads a JSON object file; a missing file yields an empty config.
func readHookJSON(path string) (map[string]interface{}, error) {
	out, _, err := readHookJSONExists(path)
	return out, err
}

// readHookJSONExists also reports whether the file existed.
func readHookJSONExists(path string) (map[string]interface{}, bool, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return make(map[string]interface{}), false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var out map[string]interface{}
	if err := json.Unmarshal(data, &out); err != nil || out == nil {
		return nil, false, fmt.Errorf("invalid JSON in %s", path)
	}
	return out, true, nil
}

// writeHookJSON writes the settings file atomically, preserving the file mode
// and skipping identical content (no mtime churn).
func writeHookJSON(path string, value map[string]interface{}) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	mode := os.FileMode(0600)
	if info, err := os.Lstat(path); err == nil {
		mode = info.Mode().Perm()
		if existing, err := os.ReadFile(path); err == nil && string(existing) == string(data) {
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".dwyt-hook-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
// MemoryHooksStatus reports whether the hook registration exists.
func MemoryHooksStatus(projectPath string) bool {
	path := filepath.Join(projectPath, ".claude", "settings.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var cfg struct {
		Hooks map[string]json.RawMessage `json:"hooks"`
	}
	if json.Unmarshal(data, &cfg) != nil {
		return false
	}
	for _, raw := range cfg.Hooks {
		var list []struct {
			Hooks []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		}
		if json.Unmarshal(raw, &list) == nil {
			for _, entry := range list {
				for _, h := range entry.Hooks {
					if strings.HasPrefix(h.Command, memoryHookCommand) {
						return true
					}
				}
			}
		}
	}
	return false
}
