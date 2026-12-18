package integrate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSyncMemoryHooksIdempotentAndPreserving(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	user := map[string]interface{}{
		"model": "sonnet",
		"hooks": map[string]interface{}{
			"PreToolUse": []interface{}{
				map[string]interface{}{"hooks": []interface{}{map[string]interface{}{"type": "command", "command": "user-checker.sh"}}},
			},
		},
	}
	data, _ := json.MarshalIndent(user, "", "  ")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}

	if err := SyncMemoryHooks(dir); err != nil {
		t.Fatal(err)
	}
	var cfg map[string]interface{}
	raw, _ := os.ReadFile(path)
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg["model"] != "sonnet" {
		t.Fatal("user config lost")
	}
	hooks := cfg["hooks"].(map[string]interface{})
	for _, event := range []string{"SessionStart", "PreCompact", "Stop"} {
		list, ok := hooks[event].([]interface{})
		if !ok || len(list) != 1 {
			t.Fatalf("hook %s missing", event)
		}
	}
	pre := hooks["PreToolUse"].([]interface{})
	if len(pre) != 1 {
		t.Fatal("user hook removed")
	}

	// Idempotent: second sync changes nothing.
	before, _ := os.ReadFile(path)
	if err := SyncMemoryHooks(dir); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatalf("second sync rewrote the file:\n%s\n%s", before, after)
	}
	if !MemoryHooksStatus(dir) {
		t.Fatal("status false after sync")
	}

	// Refused rewrite: hooks replaced by a string is a user config error.
	broken := map[string]interface{}{"hooks": "oops"}
	data, _ = json.Marshal(broken)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := SyncMemoryHooks(dir); err == nil || !strings.Contains(err.Error(), "object") {
		t.Fatalf("non-object hooks not refused: %v", err)
	}
}

func TestRemoveMemoryHooksKeepsUserEntries(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := SyncMemoryHooks(dir); err != nil {
		t.Fatal(err)
	}
	// Add a user hook alongside.
	var cfg map[string]interface{}
	raw, _ := os.ReadFile(path)
	_ = json.Unmarshal(raw, &cfg)
	hooks := cfg["hooks"].(map[string]interface{})
	stopList := hooks["Stop"].([]interface{})
	stopList = append(stopList,
		map[string]interface{}{"hooks": []interface{}{map[string]interface{}{"type": "command", "command": "user-stop.sh"}}})
	hooks["Stop"] = stopList
	data, _ := json.MarshalIndent(cfg, "", "  ")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := RemoveMemoryHooks(dir); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(path)
	if strings.Contains(string(raw), "dwyt memory ingest") {
		t.Fatal("dwyt hook survived removal")
	}
	if !strings.Contains(string(raw), "user-stop.sh") {
		t.Fatal("user hook removed")
	}
	if MemoryHooksStatus(dir) {
		t.Fatal("status true after removal")
	}
}
