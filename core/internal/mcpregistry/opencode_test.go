package mcpregistry

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOpenCodePreservesConfigurationAndScope(t *testing.T) {
	for _, tc := range []struct {
		name, config string
		v2           bool
	}{
		{"fresh", `{}`, true},
		{"legacy", `{"mcp":{"other":{"type":"remote","url":"https://example.test"}},"permission":"ask"}`, false},
		{"v2", `{"mcp":{"servers":{"other":{"disabled":true},"dwyt_optimizer":{"disabled":true,"cwd":"project"}}},"permissions":[]}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "opencode.json")
			if err := os.WriteFile(path, []byte(tc.config), 0600); err != nil {
				t.Fatal(err)
			}
			reg := Registry{MCPServers: map[string]MCPServerEntry{"dwyt_optimizer": {Command: os.Args[0], Enabled: true}}}
			if err := reg.SyncOpenCodeProject(dir); err != nil {
				t.Fatal(err)
			}
			var cfg map[string]any
			readJSONFile(t, path, &cfg)
			servers := cfg["mcp"].(map[string]any)
			if tc.v2 {
				if servers["dwyt_optimizer"] != nil || servers["servers"] == nil {
					t.Fatalf("flat V2 config: %v", servers)
				}
				servers = servers["servers"].(map[string]any)
				if cfg["permission"] != nil {
					t.Fatalf("unexpected permissions: %v", cfg)
				}
			} else if cfg["permission"] != "ask" {
				t.Fatal("authorization policy changed")
			}
			managed := servers["dwyt_optimizer"].(map[string]any)
			if tc.name != "fresh" && servers["other"] == nil {
				t.Fatal("lost third-party server")
			}
			if tc.name == "v2" && (managed["disabled"] != true || managed["cwd"] != "project") {
				t.Fatal("lost user overrides")
			}
			if tc.v2 && managed["protocol"] != "legacy" {
				t.Fatal("missing stdio protocol")
			}
		})
	}
}
