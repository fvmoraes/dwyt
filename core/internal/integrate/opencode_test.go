package integrate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testPluginDir = "/opt/dwyt/headroom-venv-1/lib/python3.12/site-packages/headroom/providers/opencode/_dist"

func readConfig(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatalf("config is not valid JSON after write: %v\n%s", err, data)
	}
	return cfg
}

func pluginEntries(t *testing.T, cfg map[string]any) []any {
	t.Helper()
	entries, ok := cfg["plugin"].([]any)
	if !ok {
		t.Fatalf("plugin array missing: %v", cfg)
	}
	return entries
}

func TestEnsureOpenCodeTransportCreatesConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "opencode.json")
	if err := EnsureOpenCodeTransport(path, testPluginDir, 8787); err != nil {
		t.Fatal(err)
	}
	cfg := readConfig(t, path)
	entries := pluginEntries(t, cfg)
	if len(entries) != 1 {
		t.Fatalf("expected one plugin entry, got %v", entries)
	}
	tuple := entries[0].([]any)
	if tuple[0] != testPluginDir {
		t.Fatalf("plugin path = %v", tuple[0])
	}
	opts := tuple[1].(map[string]any)
	if opts["proxyUrl"] != "http://127.0.0.1:8787" {
		t.Fatalf("proxyUrl = %v", opts["proxyUrl"])
	}
	if port, ok := OpenCodeTransportPort(path, testPluginDir); !ok || port != 8787 {
		t.Fatalf("transport port = %d, %v", port, ok)
	}
}

func TestEnsureOpenCodeTransportPreservesUserContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "opencode.json")
	original := `{
  "$schema": "https://opencode.ai/config.json",
  "plugin": ["opencode-throughput"],
  "provider": {
    "ollama": {
      "npm": "@ai-sdk/openai-compatible",
      "options": {"baseURL": "http://192.168.1.50:11434/v1", "apiKey": "local-key"}
    }
  },
  "disabled_providers": ["ollama"]
}`
	if err := os.WriteFile(path, []byte(original), 0644); err != nil {
		t.Fatal(err)
	}
	if err := EnsureOpenCodeTransport(path, testPluginDir, 8788); err != nil {
		t.Fatal(err)
	}
	cfg := readConfig(t, path)

	// User plugin preserved, Headroom appended.
	entries := pluginEntries(t, cfg)
	if len(entries) != 2 || entries[0] != "opencode-throughput" {
		t.Fatalf("user plugin not preserved: %v", entries)
	}
	// Provider credentials and settings untouched.
	provider := cfg["provider"].(map[string]any)["ollama"].(map[string]any)
	opts := provider["options"].(map[string]any)
	if opts["baseURL"] != "http://192.168.1.50:11434/v1" || opts["apiKey"] != "local-key" {
		t.Fatalf("provider options modified: %v", opts)
	}
	if cfg["$schema"] != "https://opencode.ai/config.json" {
		t.Fatal("$schema lost")
	}
	// Backup holds the exact original bytes.
	backup, err := os.ReadFile(path + opencodeBackupSuffix)
	if err != nil || string(backup) != original {
		t.Fatalf("backup missing or altered: %v", err)
	}
}

func TestEnsureOpenCodeTransportIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "opencode.json")
	if err := EnsureOpenCodeTransport(path, testPluginDir, 8787); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	infoBefore, _ := os.Stat(path)
	if err := EnsureOpenCodeTransport(path, testPluginDir, 8787); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("second ensure rewrote an already-configured file")
	}
	infoAfter, _ := os.Stat(path)
	if !infoBefore.ModTime().Equal(infoAfter.ModTime()) {
		t.Fatal("second ensure touched the file mtime")
	}
}

func TestEnsureOpenCodeTransportUpdatesPortInPlace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "opencode.json")
	if err := EnsureOpenCodeTransport(path, testPluginDir, 8787); err != nil {
		t.Fatal(err)
	}
	if err := EnsureOpenCodeTransport(path, testPluginDir, 8790); err != nil {
		t.Fatal(err)
	}
	cfg := readConfig(t, path)
	entries := pluginEntries(t, cfg)
	if len(entries) != 1 {
		t.Fatalf("port update duplicated the entry: %v", entries)
	}
	if !OpenCodeTransportConfigured(path, testPluginDir, 8790) {
		t.Fatal("transport not configured for the fallback port")
	}
	if OpenCodeTransportConfigured(path, testPluginDir, 8787) {
		t.Fatal("stale port still reported as configured")
	}
}

func TestEnsureOpenCodeTransportReplacesLegacyWrapEntry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "opencode.json")
	legacy := `{"plugin": ["/old/venv/lib/python3.11/site-packages/headroom/providers/opencode/_dist", "other-plugin"]}`
	if err := os.WriteFile(path, []byte(legacy), 0644); err != nil {
		t.Fatal(err)
	}
	if err := EnsureOpenCodeTransport(path, testPluginDir, 8787); err != nil {
		t.Fatal(err)
	}
	entries := pluginEntries(t, readConfig(t, path))
	if len(entries) != 2 {
		t.Fatalf("legacy headroom entry not replaced: %v", entries)
	}
	if entries[1] != "other-plugin" {
		t.Fatalf("user plugin lost: %v", entries)
	}
}

func TestEnsureOpenCodeTransportAcceptsJSONC(t *testing.T) {
	path := filepath.Join(t.TempDir(), "opencode.jsonc")
	jsonc := `{
  // user comment with a URL: https://opencode.ai
  "plugin": ["keep-me",],
  "theme": "dark", /* block comment */
}`
	if err := os.WriteFile(path, []byte(jsonc), 0644); err != nil {
		t.Fatal(err)
	}
	if err := EnsureOpenCodeTransport(path, testPluginDir, 8787); err != nil {
		t.Fatal(err)
	}
	cfg := readConfig(t, path)
	if cfg["theme"] != "dark" {
		t.Fatal("user setting lost during JSONC normalization")
	}
	entries := pluginEntries(t, cfg)
	if len(entries) != 2 || entries[0] != "keep-me" {
		t.Fatalf("JSONC plugins not preserved: %v", entries)
	}
	// Original bytes survive in the backup.
	backup, err := os.ReadFile(path + opencodeBackupSuffix)
	if err != nil || string(backup) != jsonc {
		t.Fatalf("JSONC backup missing or altered: %v", err)
	}
}

func TestEnsureOpenCodeTransportRefusesUnparseableConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "opencode.json")
	broken := `{"plugin": [this is not json`
	if err := os.WriteFile(path, []byte(broken), 0644); err != nil {
		t.Fatal(err)
	}
	if err := EnsureOpenCodeTransport(path, testPluginDir, 8787); err == nil {
		t.Fatal("expected refusal to rewrite an unparseable config")
	}
	data, _ := os.ReadFile(path)
	if string(data) != broken {
		t.Fatal("unparseable config was modified")
	}
}

func TestRemoveOpenCodeTransportRestoresBackup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "opencode.json")
	original := `{"plugin":["user-plugin"],"custom":true}` + "\n"
	if err := os.WriteFile(path, []byte(original), 0644); err != nil {
		t.Fatal(err)
	}
	if err := EnsureOpenCodeTransport(path, testPluginDir, 8787); err != nil {
		t.Fatal(err)
	}
	if err := RemoveOpenCodeTransport(path); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != original {
		t.Fatalf("original config not restored byte-for-byte: %q %v", data, err)
	}
	if _, err := os.Stat(path + opencodeBackupSuffix); !os.IsNotExist(err) {
		t.Fatal("consumed backup must be removed")
	}
}

func TestRemoveOpenCodeTransportWithoutBackupKeepsUserContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "opencode.json")
	if err := EnsureOpenCodeTransport(path, testPluginDir, 8787); err != nil {
		t.Fatal(err)
	}
	// Simulate a user edit after integration: backup is gone, content grew.
	if err := os.Remove(path + opencodeBackupSuffix); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	cfg := readConfig(t, path)
	cfg["theme"] = "light"
	out, _ := json.Marshal(cfg)
	if err := os.WriteFile(path, out, 0644); err != nil {
		t.Fatal(err)
	}
	if err := RemoveOpenCodeTransport(path); err != nil {
		t.Fatal(err)
	}
	cfg = readConfig(t, path)
	if cfg["theme"] != "light" {
		t.Fatal("user content lost on removal")
	}
	if _, has := cfg["plugin"]; has {
		t.Fatalf("headroom-only plugin array must be removed: %v", cfg)
	}
}

func TestRemoveOpenCodeTransportDeletesFileItCreated(t *testing.T) {
	path := filepath.Join(t.TempDir(), "opencode.json")
	if err := EnsureOpenCodeTransport(path, testPluginDir, 8787); err != nil {
		t.Fatal(err)
	}
	if err := RemoveOpenCodeTransport(path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("a config DWYT created and nobody edited must be deleted on removal")
	}
}

func TestRemoveOpenCodeTransportAbsentFileIsNoop(t *testing.T) {
	if err := RemoveOpenCodeTransport(filepath.Join(t.TempDir(), "absent.json")); err != nil {
		t.Fatal(err)
	}
}

func TestOpenCodeConfigPathHonorsEnvironment(t *testing.T) {
	custom := filepath.Join(t.TempDir(), "my-opencode.json")
	t.Setenv("OPENCODE_CONFIG", custom)
	if got := OpenCodeConfigPath(); got != custom {
		t.Fatalf("OPENCODE_CONFIG override ignored: %q", got)
	}

	home := t.TempDir()
	t.Setenv("OPENCODE_CONFIG", "")
	t.Setenv("OPENCODE_HOME", home)
	if got := OpenCodeConfigPath(); got != filepath.Join(home, "opencode.json") {
		t.Fatalf("OPENCODE_HOME ignored: %q", got)
	}
	jsonc := filepath.Join(home, "opencode.jsonc")
	if err := os.WriteFile(jsonc, []byte("{}"), 0644); err != nil {
		t.Fatal(err)
	}
	if got := OpenCodeConfigPath(); got != jsonc {
		t.Fatalf("existing jsonc must win: %q", got)
	}
}

func TestStripJSONCCommentsPreservesURLsInStrings(t *testing.T) {
	in := `{"url": "https://example.com//path", // comment
  "x": 1 /* block */ }`
	out := stripJSONCComments(in)
	if !strings.Contains(out, `"https://example.com//path"`) {
		t.Fatalf("URL inside string was damaged: %s", out)
	}
	if strings.Contains(out, "comment") || strings.Contains(out, "block") {
		t.Fatalf("comments survived: %s", out)
	}
}
