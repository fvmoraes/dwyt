package integrate

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
)

// OpenCode transport integration.
//
// Headroom ships a transparent transport plugin for OpenCode
// (headroom/providers/opencode/_dist). Loaded as a local plugin, it reroutes
// every provider's traffic through the local proxy while preserving the
// user's original authentication and upstream base URL (tagged via
// x-headroom-base-url). DWYT only registers the plugin with the effective
// proxy port; it never touches provider credentials, model lists or billing
// endpoints.
//
// The config merge is idempotent, keeps a byte-exact backup of the user's
// pre-integration file, and refuses to rewrite a config it cannot parse.

const opencodeBackupSuffix = ".dwyt-backup"
const opencodeManagedSuffix = ".dwyt-managed.json"

// OpenCodeConfigPath resolves the user's OpenCode config the same way
// upstream does: OPENCODE_CONFIG override, then OPENCODE_HOME, then
// ~/.config/opencode, preferring an existing opencode.jsonc over
// opencode.json.
func OpenCodeConfigPath() string {
	if p := strings.TrimSpace(os.Getenv("OPENCODE_CONFIG")); p != "" {
		return expandHome(p)
	}
	base := filepath.Join(userHomeDir(), ".config", "opencode")
	if home := strings.TrimSpace(os.Getenv("OPENCODE_HOME")); home != "" {
		base = expandHome(home)
	}
	jsonc := filepath.Join(base, "opencode.jsonc")
	if _, err := os.Stat(jsonc); err == nil {
		return jsonc
	}
	return filepath.Join(base, "opencode.json")
}

func userHomeDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home := userHomeDir(); home != "" {
			return filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
	}
	return p
}

// OpenCodeProxyURL is the loopback proxy endpoint the plugin routes to.
func OpenCodeProxyURL(port int) string {
	return fmt.Sprintf("http://127.0.0.1:%d", port)
}

// isHeadroomPluginEntry reports whether a plugin array element belongs to
// Headroom: either the exact directory DWYT manages now, a bundled-plugin
// path from another install (wheel _dist or repo checkout dist), or a plain
// string path of the same shape written by `headroom wrap opencode`.
func isHeadroomPluginEntry(entry any, pluginDir string) bool {
	var path string
	switch e := entry.(type) {
	case string:
		path = e
	case []any:
		if len(e) == 0 {
			return false
		}
		s, ok := e[0].(string)
		if !ok {
			return false
		}
		path = s
	default:
		return false
	}
	if pluginDir != "" && path == pluginDir {
		return true
	}
	normalized := filepath.ToSlash(path)
	return strings.HasSuffix(normalized, "headroom/providers/opencode/_dist") ||
		strings.HasSuffix(normalized, "plugins/opencode/dist")
}

// EnsureOpenCodeTransport registers (or updates) the Headroom transport
// plugin in the user's OpenCode config with the effective proxy port.
// It preserves every other plugin and setting, creates a one-time backup of
// the original file, and is a no-op when the config already matches.
func EnsureOpenCodeTransport(configPath, pluginDir string, port int) error {
	if pluginDir == "" {
		return fmt.Errorf("headroom OpenCode plugin directory not found")
	}
	if port < 1 || port > 65535 {
		return fmt.Errorf("invalid headroom port %d", port)
	}

	data, created, err := readOpenCodeConfig(configPath)
	if err != nil {
		return err
	}

	merged, changed := mergeOpenCodeTransport(data, pluginDir, port)
	if !changed {
		return nil
	}

	if err := backupOpenCodeConfig(configPath, created); err != nil {
		return err
	}
	if created {
		if err := writeOpenCodeManagedState(configPath, true); err != nil {
			return err
		}
	}
	return writeOpenCodeConfig(configPath, merged)
}

// RemoveOpenCodeTransport undoes EnsureOpenCodeTransport. When a pre-
// integration backup exists it is restored byte-for-byte; otherwise only the
// Headroom-owned plugin entry is removed and user content is preserved.
func RemoveOpenCodeTransport(configPath string) error {
	backup := configPath + opencodeBackupSuffix
	if _, err := os.Stat(backup); err == nil {
		data, readErr := os.ReadFile(backup)
		if readErr != nil {
			return fmt.Errorf("read OpenCode backup: %w", readErr)
		}
		if err := os.WriteFile(configPath, data, 0644); err != nil {
			return fmt.Errorf("restore OpenCode backup: %w", err)
		}
		if err := os.Remove(backup); err != nil {
			return fmt.Errorf("remove consumed OpenCode backup: %w", err)
		}
		_ = os.Remove(configPath + opencodeManagedSuffix)
		return nil
	}

	data, _, err := readOpenCodeConfig(configPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	cleaned, changed := stripOpenCodeTransport(data)
	if !changed {
		return nil
	}
	if openCodeManagedCreated(configPath) && len(cleaned) == 0 {
		// DWYT created this file and nothing user-owned remains.
		if err := os.Remove(configPath); err != nil && !os.IsNotExist(err) {
			return err
		}
		_ = os.Remove(configPath + opencodeManagedSuffix)
		return nil
	}
	if err := writeOpenCodeConfig(configPath, cleaned); err != nil {
		return err
	}
	// The file now carries user-owned history; it is no longer purely
	// DWYT-created, so a later removal must not delete it wholesale.
	_ = os.Remove(configPath + opencodeManagedSuffix)
	return nil
}

// openCodeManagedCreated reports whether the managed-state sidecar records
// that DWYT created the config file (no pre-integration user content).
func openCodeManagedCreated(configPath string) bool {
	raw, err := os.ReadFile(configPath + opencodeManagedSuffix)
	if err != nil {
		return false
	}
	var state struct {
		CreatedFile bool `json:"created_file"`
	}
	return json.Unmarshal(raw, &state) == nil && state.CreatedFile
}

// OpenCodeTransportConfigured reports whether the config currently carries a
// Headroom transport entry pointing at the given port. Used by diagnostics
// and by port-fallback propagation.
func OpenCodeTransportConfigured(configPath, pluginDir string, port int) bool {
	data, _, err := readOpenCodeConfig(configPath)
	if err != nil {
		return false
	}
	entries, ok := data["plugin"].([]any)
	if !ok {
		return false
	}
	wantURL := OpenCodeProxyURL(port)
	for _, entry := range entries {
		if !isHeadroomPluginEntry(entry, pluginDir) {
			continue
		}
		tuple, ok := entry.([]any)
		if !ok || len(tuple) < 2 {
			return false
		}
		opts, ok := tuple[1].(map[string]any)
		if !ok {
			return false
		}
		return opts["proxyUrl"] == wantURL
	}
	return false
}

// OpenCodeTransportPort reports the proxy port currently registered in the
// config's Headroom transport entry, and whether such an entry exists.
func OpenCodeTransportPort(configPath, pluginDir string) (int, bool) {
	data, _, err := readOpenCodeConfig(configPath)
	if err != nil {
		return 0, false
	}
	entries, ok := data["plugin"].([]any)
	if !ok {
		return 0, false
	}
	for _, entry := range entries {
		if !isHeadroomPluginEntry(entry, pluginDir) {
			continue
		}
		tuple, ok := entry.([]any)
		if !ok || len(tuple) < 2 {
			return 0, true
		}
		opts, ok := tuple[1].(map[string]any)
		if !ok {
			return 0, true
		}
		raw, _ := opts["proxyUrl"].(string)
		u, err := url.Parse(raw)
		if err != nil {
			return 0, true
		}
		port, err := strconv.Atoi(u.Port())
		if err != nil {
			return 0, true
		}
		return port, true
	}
	return 0, false
}

// readOpenCodeConfig loads the config as a JSON object. JSONC comments and
// trailing commas are tolerated for parsing (the file is rewritten as plain
// JSON; the backup preserves the original bytes). A non-empty file that
// cannot be parsed is never treated as empty — that would delete user
// settings. created reports that the file does not exist yet.
func readOpenCodeConfig(configPath string) (map[string]any, bool, error) {
	raw, err := os.ReadFile(configPath)
	if os.IsNotExist(err) {
		return map[string]any{}, true, nil
	}
	if err != nil {
		return nil, false, err
	}
	text := strings.TrimPrefix(string(raw), "\ufeff")
	if strings.TrimSpace(text) == "" {
		return map[string]any{}, false, nil
	}
	var data map[string]any
	if json.Unmarshal([]byte(text), &data) == nil {
		return data, false, nil
	}
	cleaned := stripJSONCTrailingCommas(stripJSONCComments(text))
	if json.Unmarshal([]byte(cleaned), &data) == nil {
		return data, false, nil
	}
	return nil, false, fmt.Errorf("cannot parse OpenCode config %s; leaving it unchanged", configPath)
}

func writeOpenCodeConfig(configPath string, data map[string]any) error {
	if err := os.MkdirAll(filepath.Dir(configPath), 0755); err != nil {
		return err
	}
	out, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(configPath, append(out, '\n'), 0644)
}

// backupOpenCodeConfig snapshots the user's file once, before the first
// mutation. A file DWYT created itself holds no user content to preserve.
func backupOpenCodeConfig(configPath string, created bool) error {
	if created {
		return nil
	}
	backup := configPath + opencodeBackupSuffix
	if _, err := os.Stat(backup); err == nil {
		return nil
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		return err
	}
	return os.WriteFile(backup, data, 0644)
}

func writeOpenCodeManagedState(configPath string, created bool) error {
	state, _ := json.Marshal(map[string]any{"version": 1, "created_file": created})
	return os.WriteFile(configPath+opencodeManagedSuffix, state, 0644)
}

// mergeOpenCodeTransport upserts the Headroom plugin tuple
// [pluginDir, {"proxyUrl": ...}] into the plugin array, preserving all other
// entries. It returns whether anything changed.
func mergeOpenCodeTransport(data map[string]any, pluginDir string, port int) (map[string]any, bool) {
	entry := []any{pluginDir, map[string]any{"proxyUrl": OpenCodeProxyURL(port)}}

	plugins, hasPlugins := data["plugin"]
	if !hasPlugins {
		next := cloneConfig(data)
		next["plugin"] = []any{entry}
		return next, true
	}
	entries, ok := plugins.([]any)
	if !ok {
		// An invalid plugin shape is user territory: never rewrite it.
		return data, false
	}

	next := cloneConfig(data)
	replaced := false
	out := make([]any, 0, len(entries)+1)
	for _, existing := range entries {
		if isHeadroomPluginEntry(existing, pluginDir) {
			if !replaced {
				out = append(out, entry)
				replaced = true
			}
			// Drop duplicate Headroom entries.
			continue
		}
		out = append(out, existing)
	}
	if !replaced {
		out = append(out, entry)
	}
	next["plugin"] = out
	if reflect.DeepEqual(data, next) {
		return data, false
	}
	return next, true
}

// stripOpenCodeTransport removes every Headroom-owned plugin entry.
func stripOpenCodeTransport(data map[string]any) (map[string]any, bool) {
	plugins, ok := data["plugin"].([]any)
	if !ok {
		return data, false
	}
	out := make([]any, 0, len(plugins))
	for _, existing := range plugins {
		if isHeadroomPluginEntry(existing, "") {
			continue
		}
		out = append(out, existing)
	}
	if len(out) == len(plugins) {
		return data, false
	}
	next := cloneConfig(data)
	if len(out) == 0 {
		delete(next, "plugin")
	} else {
		next["plugin"] = out
	}
	return next, true
}

func cloneConfig(data map[string]any) map[string]any {
	next := make(map[string]any, len(data)+1)
	for k, v := range data {
		next[k] = v
	}
	return next
}

// stripJSONCComments removes // and /* */ comments while preserving quoted
// strings (URLs contain //). Newlines inside comments are kept so error
// positions stay meaningful.
func stripJSONCComments(text string) string {
	var b strings.Builder
	inString, escaped := false, false
	for i := 0; i < len(text); i++ {
		c := text[i]
		if inString {
			b.WriteByte(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		switch {
		case c == '"':
			inString = true
			b.WriteByte(c)
		case c == '/' && i+1 < len(text) && text[i+1] == '/':
			for i < len(text) && text[i] != '\n' {
				i++
			}
			if i < len(text) {
				b.WriteByte('\n')
			}
		case c == '/' && i+1 < len(text) && text[i+1] == '*':
			i += 2
			for i+1 < len(text) && !(text[i] == '*' && text[i+1] == '/') {
				if text[i] == '\n' {
					b.WriteByte('\n')
				}
				i++
			}
			i++ // skip the closing '/' (loop increment handles the second char)
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// stripJSONCTrailingCommas removes commas before closing delimiters without
// touching string contents.
func stripJSONCTrailingCommas(text string) string {
	var b strings.Builder
	inString, escaped := false, false
	for i := 0; i < len(text); i++ {
		c := text[i]
		if inString {
			b.WriteByte(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			b.WriteByte(c)
			continue
		}
		if c == ',' {
			j := i + 1
			for j < len(text) && (text[j] == ' ' || text[j] == '\t' || text[j] == '\n' || text[j] == '\r') {
				j++
			}
			if j < len(text) && (text[j] == '}' || text[j] == ']') {
				continue
			}
		}
		b.WriteByte(c)
	}
	return b.String()
}
