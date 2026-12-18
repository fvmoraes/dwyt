//go:build integration && (linux || darwin)

package e2e_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestDashboardUI builds the current backend and serves its embedded frontend
// under a disposable HOME. Browser requests never reach the user's daemon.
func TestDashboardUI(t *testing.T) {
	if os.Getenv("DWYT_UI_TEST") != "1" {
		t.Skip("set DWYT_UI_TEST=1 with frontend test dependencies installed")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	s := newSandbox(t)
	project := s.project("ui project", "README.md", "# UI validation project\n")
	s.run(project, s.executable, "install", "--tools=obsidian-mcp")
	s.start(project)
	s.run(project, s.installed, ".")

	cmd := exec.CommandContext(s.ctx, node, "test/dashboard.mjs")
	cmd.Dir = filepath.Join("..", "web")
	cmd.Env = append(os.Environ(), "HOME="+s.root,
		"DWYT_TEST_URL="+strings.TrimSuffix(s.apiURL, "/api"))
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("browser validation: %v\n%s", err, output)
	} else {
		t.Log(string(output))
	}
}
