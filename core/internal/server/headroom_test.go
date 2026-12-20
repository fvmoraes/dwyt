package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/fvmoraes/dwyt/internal/headroom"
)

func writeCodexAuth(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "auth.json"), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func chatgptCodexEnv(t *testing.T) {
	t.Helper()
	t.Setenv("OPENAI_API_KEY", "")
	codexHome := t.TempDir()
	t.Setenv("CODEX_HOME", codexHome)
	writeCodexAuth(t, codexHome, `{"auth_mode":"chatgpt","tokens":{"id_token":"redacted"}}`)
}

// A legacy upstream release cannot preserve ChatGPT subscription routing, so
// Codex ChatGPT-only selections still skip Headroom there.
func TestShouldInstallHeadroomSkipsCodexChatGPTOnLegacyRelease(t *testing.T) {
	chatgptCodexEnv(t)
	legacy := headroom.CapabilitiesFor(headroom.Version{Major: 0, Minor: 36, Patch: 4})

	cfg := Config{Tools: []string{"headroom", "obsidian"}, Ias: []string{"codex"}}
	if shouldInstallHeadroom(cfg, legacy) {
		t.Fatal("expected Codex ChatGPT login to skip Headroom install on a legacy release")
	}
}

// Modern releases route ChatGPT OAuth natively (requires_openai_auth and the
// ChatGPT backend), preserving the subscription endpoint: no skip.
func TestShouldInstallHeadroomAllowsCodexChatGPTOnModernRelease(t *testing.T) {
	chatgptCodexEnv(t)
	modern := headroom.CapabilitiesFor(headroom.Version{Major: 0, Minor: 46, Patch: 0})

	cfg := Config{Tools: []string{"headroom", "obsidian"}, Ias: []string{"codex"}}
	if !shouldInstallHeadroom(cfg, modern) {
		t.Fatal("expected Codex ChatGPT login to keep Headroom install on a modern release")
	}
}

// Before install there is no binary to detect; the release DWYT installs is
// current, so the subscription path must not be skipped.
func TestShouldInstallHeadroomAllowsCodexChatGPTWhenUndetected(t *testing.T) {
	chatgptCodexEnv(t)

	cfg := Config{Tools: []string{"headroom", "obsidian"}, Ias: []string{"codex"}}
	if !shouldInstallHeadroom(cfg, headroom.UnknownCapabilities()) {
		t.Fatal("expected fresh install to allow Codex ChatGPT login")
	}
}

func TestShouldInstallHeadroomAllowsCodexAPIKey(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	codexHome := t.TempDir()
	t.Setenv("CODEX_HOME", codexHome)
	writeCodexAuth(t, codexHome, `{"auth_mode":"api_key","OPENAI_API_KEY":"redacted"}`)

	cfg := Config{Tools: []string{"headroom", "obsidian"}, Ias: []string{"codex"}}
	if !shouldInstallHeadroom(cfg, headroom.UnknownCapabilities()) {
		t.Fatal("expected Codex API key login to allow Headroom install")
	}
}

func TestShouldInstallHeadroomKeepsOtherClients(t *testing.T) {
	chatgptCodexEnv(t)
	legacy := headroom.CapabilitiesFor(headroom.Version{Major: 0, Minor: 36, Patch: 4})

	cfg := Config{Tools: []string{"headroom", "obsidian"}, Ias: []string{"codex", "claude"}}
	if !shouldInstallHeadroom(cfg, legacy) {
		t.Fatal("expected non-Codex clients to keep Headroom install")
	}
}

// OpenCode joins through the upstream transport plugin on releases that ship
// it; older releases keep the previous behavior (no OpenCode integration).
func TestHeadroomEligibilityOpenCodeIsCapabilityDriven(t *testing.T) {
	cfg := Config{Tools: []string{"headroom"}, Ias: []string{"opencode"}}

	modern := headroom.CapabilitiesFor(headroom.Version{Major: 0, Minor: 46, Patch: 0})
	if !shouldInstallHeadroom(cfg, modern) {
		t.Fatal("expected OpenCode to be eligible on a release with the transport plugin")
	}
	if !shouldInstallHeadroom(cfg, headroom.UnknownCapabilities()) {
		t.Fatal("expected OpenCode to be eligible for a fresh install")
	}
	legacy := headroom.CapabilitiesFor(headroom.Version{Major: 0, Minor: 40, Patch: 0})
	if shouldInstallHeadroom(cfg, legacy) {
		t.Fatal("expected OpenCode to be excluded on a release without the transport plugin")
	}
}

// Eligibility is harness-based, never provider-based: any provider/model the
// user configured inside an eligible harness keeps Headroom available.
func TestHeadroomEligibilityIgnoresProviderSelection(t *testing.T) {
	caps := headroom.CapabilitiesFor(headroom.Version{Major: 0, Minor: 46, Patch: 0})
	for _, client := range []string{"claude", "codex", "cursor", "copilot", "opencode"} {
		cfg := Config{Tools: []string{"headroom"}, Ias: []string{client}}
		if !shouldInstallHeadroom(cfg, caps) {
			t.Fatalf("expected %s to stay eligible regardless of provider", client)
		}
	}
}
