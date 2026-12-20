package env

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestUpstreamTargetsPreservesCustomEndpoints(t *testing.T) {
	targets := UpstreamTargets([]string{
		"OPENAI_BASE_URL=https://api.deepseek.com/v1",
		"ANTHROPIC_BASE_URL=https://gateway.example.com/anthropic",
	}, 8787)
	want := map[string]string{
		"OPENAI_TARGET_API_URL":    "https://api.deepseek.com/v1",
		"ANTHROPIC_TARGET_API_URL": "https://gateway.example.com/anthropic",
	}
	if !reflect.DeepEqual(targets, want) {
		t.Fatalf("targets = %v, want %v", targets, want)
	}
}

func TestUpstreamTargetsPreservesLocalInferenceServers(t *testing.T) {
	targets := UpstreamTargets([]string{
		"OPENAI_BASE_URL=http://127.0.0.1:11434/v1", // Ollama
	}, 8787)
	if targets["OPENAI_TARGET_API_URL"] != "http://127.0.0.1:11434/v1" {
		t.Fatalf("local inference upstream lost: %v", targets)
	}
}

func TestUpstreamTargetsSkipsProxyURLs(t *testing.T) {
	for _, base := range []string{
		"http://127.0.0.1:8787/v1",
		"http://127.0.0.1:8787",
		"http://localhost:8788/v1",
		"http://127.0.0.1:8791",
		"http://127.0.0.1:9000/v1", // effective fallback port passed below
	} {
		port := 8787
		if base == "http://127.0.0.1:9000/v1" {
			port = 9000
		}
		targets := UpstreamTargets([]string{"OPENAI_BASE_URL=" + base}, port)
		if len(targets) != 0 {
			t.Fatalf("proxy URL %q must not become an upstream target: %v", base, targets)
		}
	}
}

func TestUpstreamTargetsRespectsExplicitUserTarget(t *testing.T) {
	targets := UpstreamTargets([]string{
		"OPENAI_BASE_URL=https://api.deepseek.com/v1",
		"OPENAI_TARGET_API_URL=https://openrouter.ai/api/v1",
	}, 8787)
	if len(targets) != 0 {
		t.Fatalf("explicit user target must win: %v", targets)
	}
}

func TestUpstreamTargetsRejectsUnsafeValues(t *testing.T) {
	for _, base := range []string{
		"not-a-url",
		"ftp://example.com",
		"https://user:pass@example.com/v1",
		"",
	} {
		targets := UpstreamTargets([]string{"OPENAI_BASE_URL=" + base}, 8787)
		if len(targets) != 0 {
			t.Fatalf("unsafe base %q propagated: %v", base, targets)
		}
	}
}

func TestUnixEnvContentPreservesCustomUpstream(t *testing.T) {
	t.Setenv("OPENAI_BASE_URL", "https://api.deepseek.com/v1")
	t.Setenv("ANTHROPIC_BASE_URL", "http://127.0.0.1:8787")
	t.Setenv("OPENAI_TARGET_API_URL", "")
	t.Setenv("ANTHROPIC_TARGET_API_URL", "")
	content := unixEnvContent("/dwyt", "/dwyt/bin", "/dwyt/data", 8787)
	if !containsLine(content, "export OPENAI_TARGET_API_URL=https://api.deepseek.com/v1") {
		t.Fatalf("custom OpenAI upstream not preserved:\n%s", content)
	}
	if containsLine(content, "export ANTHROPIC_TARGET_API_URL=") {
		t.Fatalf("proxy base URL must not become a target:\n%s", content)
	}
}

func TestSetHeadroomPortPreservesCustomUpstreamAcrossFallback(t *testing.T) {
	dir := t.TempDir()
	// SetHeadroomPort updates the platform's managed env file: env.sh on
	// Unix, env.ps1 on Windows. The fixture must exercise the same file.
	windows := runtime.GOOS == "windows"
	name, content := "env.sh", unixEnvContent(dir, dir+"/bin", dir+"/data", 8787)
	if windows {
		name, content = "env.ps1", windowsEnvContent(dir, dir+`\bin`, dir+`\data`, 8787)
	}
	file := filepath.Join(dir, name)
	if err := os.WriteFile(file, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HEADROOM_PORT", "8787")
	t.Setenv("OPENAI_BASE_URL", "https://api.deepseek.com/v1")
	t.Setenv("ANTHROPIC_BASE_URL", "http://127.0.0.1:8787")
	t.Setenv("OPENAI_TARGET_API_URL", "")
	t.Setenv("ANTHROPIC_TARGET_API_URL", "")

	if err := SetHeadroomPort(dir, 8788); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	wantPort, wantTarget := "export OPENAI_BASE_URL=http://127.0.0.1:8788/v1", "export OPENAI_TARGET_API_URL=https://api.deepseek.com/v1"
	if windows {
		wantPort = "$env:OPENAI_BASE_URL = 'http://127.0.0.1:8788/v1'"
		wantTarget = "$env:OPENAI_TARGET_API_URL = 'https://api.deepseek.com/v1'"
	}
	if !containsLine(got, wantPort) {
		t.Fatalf("proxy port not propagated:\n%s", got)
	}
	if !containsLine(got, wantTarget) {
		t.Fatalf("custom upstream lost on port fallback:\n%s", got)
	}
}

func containsLine(content, line string) bool {
	for _, l := range strings.Split(content, "\n") {
		if strings.TrimRight(l, "\r") == line {
			return true
		}
	}
	return false
}
