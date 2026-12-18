//go:build integration && (linux || darwin)

package e2e_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const decision = "DWYT_E2E_VAULT_ISOLATION"

func TestDWYTE2E(t *testing.T) {
	s := newSandbox(t)
	first := s.project("project one", "index.js", "console.log('test')\n")
	second := s.project("project two", "main.py", "print('test')\n")
	writeFile(t, filepath.Join(first, "README.md"), "# Test Project\n")
	ignore := filepath.Join(first, ".gitignore")
	const userRules = "# Project rules\r\nvendor/\r\n"
	writeFile(t, ignore, userRules)

	t.Log("Install the embedded MCP into an empty profile")
	s.run(first, s.executable, "install", "--tools=obsidian-mcp")
	if got := readFile(t, ignore); got != userRules {
		t.Fatalf("install changed .gitignore: %q", got)
	}

	t.Log("Start the installed daemon with an unregistered project")
	stop := s.start(first)
	s.expect("/setup/status", "configured", false)
	s.expect("/context", "active_project", first)
	s.expect("/obsidian/status", "active", false)
	tools, _ := s.api("/status", nil)["tools"].([]any)
	if len(tools) == 0 {
		t.Fatal("empty tool status")
	}

	t.Log("Register via dwyt . and check repeated startup and installation")
	s.run(first, s.installed, ".")
	managed := readFile(t, ignore)
	if !strings.HasPrefix(managed, userRules) {
		t.Fatalf("lost user rules: %q", managed)
	}
	for _, line := range []string{"# dwyt start", "*mcp.json", "*opencode.json", "# dwyt end"} {
		if strings.Count(managed, line) != 1 {
			t.Fatalf("want one %q in .gitignore, got %q", line, managed)
		}
	}
	// Backdate the file so a rewrite is observable even with coarse timestamps.
	stamp := time.Unix(1_700_000_000, 0)
	if err := os.Chtimes(ignore, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	checkUnchanged := func() {
		t.Helper()
		info, err := os.Stat(ignore)
		if err != nil {
			t.Fatal(err)
		}
		if got := readFile(t, ignore); got != managed || !info.ModTime().Equal(stamp) {
			t.Fatalf(".gitignore rewritten: mtime=%v, content=%q", info.ModTime(), got)
		}
	}
	s.run(first, s.installed, ".")
	checkUnchanged()

	t.Log("Save, search and summarize a decision; reinstall and search via MCP stdio")
	save := s.api("/obsidian/save", map[string]string{"type": "decision", "content": decision})
	if save["status"] != "saved" {
		t.Fatalf("save: %v", save)
	}
	vault := s.checkProject(first, 1)
	summary := s.api("/obsidian/summarize", map[string]string{})
	text, _ := summary["summary"].(string)
	if summary["status"] != "summarized" || !strings.Contains(text, filepath.Base(first)) {
		t.Fatalf("summary: %v", summary)
	}
	s.run(first, s.executable, "install", "--tools=obsidian-mcp")
	checkUnchanged()
	s.checkMCP(first)

	t.Log("Switch projects, check vault isolation and switch back")
	s.api("/project/switch", map[string]string{"path": second})
	if s.checkProject(second, 0) == vault {
		t.Fatal("both projects share a vault")
	}
	s.api("/project/switch", map[string]string{"path": first})
	if s.checkProject(first, 1) != vault {
		t.Fatal("switch did not restore the first vault")
	}
	stop()

	// A missing start directory forces recovery from persisted state. Passing
	// first again would mask a lost current_project on restart.
	t.Log("Restart, recover the project and decision, and read metrics and the project list")
	stop = s.start(filepath.Join(s.root, "removed"))
	if s.checkProject(first, 1) != vault {
		t.Fatal("restart did not restore the first vault")
	}
	if s.api("/metrics", nil)["tool_details"] == nil || s.api("/tool-details", nil)["obsidian"] == nil {
		t.Fatal("missing tool metrics")
	}
	projects, _ := s.api("/projects", nil)["projects"].([]any)
	active := map[string]any{}
	for _, item := range projects {
		project, _ := item.(map[string]any)
		path, _ := project["path"].(string)
		active[path] = project["active"]
	}
	if len(projects) != 2 || active[first] != true || active[second] != false {
		t.Fatalf("unexpected projects after restart: %v", projects)
	}
	stop()
}

func (s *sandbox) checkProject(path string, count int) string {
	s.t.Helper()
	current, _ := s.api("/projects/current", nil)["project"].(map[string]any)
	if current["path"] != path || current["active"] != true {
		s.t.Fatalf("expected active project %q, got %v", path, current)
	}
	s.expect("/state", "current_project", path)
	status := s.api("/obsidian/status", nil)
	vault, _ := status["vault_path"].(string)
	rel, err := filepath.Rel(s.dwytHome, vault)
	if status["active"] != true || err != nil || !filepath.IsLocal(rel) {
		s.t.Fatalf("expected active vault under %q, got %v", s.dwytHome, status)
	}
	search := s.api("/obsidian/search?q="+url.QueryEscape(decision), nil)
	results, ok := search["results"].([]any)
	// Restart may also surface the canonical copy of the legacy decision log.
	// Check both paths and count the saved decision only once per log.
	if !ok || search["count"] != float64(len(results)) || (count == 0 && len(results) != 0) {
		s.t.Fatalf("unexpected search results in %q: %v", path, search)
	}
	seen := map[string]bool{}
	for _, result := range results {
		note, _ := result.(map[string]any)
		content, _ := note["content"].(string)
		file, _ := note["file_path"].(string)
		rel, err := filepath.Rel(vault, file)
		if err != nil || (rel != "decisions/index.md" && rel != "20-decisions/index.md") || seen[rel] || strings.Count(content, decision) != 1 {
			s.t.Fatalf("missing decision in %v", note)
		}
		seen[rel] = true
	}
	if count == 1 && len(seen) == 0 {
		s.t.Fatal("missing saved decision")
	}
	return vault
}

func (s *sandbox) checkMCP(project string) {
	s.t.Helper()
	cmd := s.command(project, s.installed, "obsidian-mcp")
	cmd.Stdin = strings.NewReader(fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"obsidian_search","arguments":{"query":%q}}}
`, decision))
	out, err := cmd.Output()
	if err != nil {
		s.t.Fatalf("obsidian-mcp: %v", err)
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	for id := 1; id <= 2; id++ {
		var reply struct {
			ID     int
			Error  any
			Result struct {
				ServerInfo struct{ Name string }
				IsError    bool
				Content    []struct{ Text string }
			}
		}
		if err := dec.Decode(&reply); err != nil || reply.ID != id || reply.Error != nil || reply.Result.IsError {
			s.t.Fatalf("MCP response %d: %v: %s", id, err, out)
		}
		if id == 1 && reply.Result.ServerInfo.Name != "dwyt_obsidian" {
			s.t.Fatalf("unexpected MCP server: %s", out)
		}
		content := reply.Result.Content
		if id == 2 && (len(content) != 1 || !strings.Contains(content[0].Text, decision)) {
			s.t.Fatalf("MCP search did not return the saved decision: %s", out)
		}
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		s.t.Fatalf("unexpected output on MCP stdout: %s", out)
	}
}

func (s *sandbox) expect(path, key string, want any) {
	s.t.Helper()
	if got := s.api(path, nil)[key]; got != want {
		s.t.Fatalf("%s: %s = %v, want %v", path, key, got, want)
	}
}

func (s *sandbox) api(path string, payload map[string]string) map[string]any {
	s.t.Helper()
	for attempts := 0; ; attempts++ {
		result := s.request(path, payload)
		if result != nil {
			return result
		}
		if attempts >= 100 {
			s.t.Fatalf("vault did not become ready for %s", path)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func (s *sandbox) request(path string, payload map[string]string) map[string]any {
	s.t.Helper()
	method := http.MethodGet
	var body bytes.Buffer
	if payload != nil {
		method = http.MethodPost
		if err := json.NewEncoder(&body).Encode(payload); err != nil {
			s.t.Fatal(err)
		}
	}
	req, err := http.NewRequestWithContext(s.ctx, method, s.apiURL+path, &body)
	if err != nil {
		s.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err == nil && resp.StatusCode == http.StatusServiceUnavailable {
		var state struct {
			Retryable bool
			State     string
		}
		if json.Unmarshal(data, &state) == nil && state.Retryable && state.State == "migrating" {
			return nil
		}
	}
	if err != nil || resp.StatusCode != http.StatusOK {
		s.t.Fatalf("%s %s: %s: %v: %s", method, path, resp.Status, err, data)
	}
	result := map[string]any{}
	err = json.Unmarshal(data, &result)
	noVault := path == "/obsidian/status" && result["active"] == false && result["error"] == "no Obsidian vault loaded"
	if err != nil || (result["error"] != nil && !noVault) {
		s.t.Fatalf("%s %s: %v: %s", method, path, err, data)
	}
	return result
}
