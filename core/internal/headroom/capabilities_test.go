package headroom

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func writeFakeVenvPlugin(t *testing.T, venvDir string) string {
	t.Helper()
	dist := filepath.Join(venvDir, "lib", "python3.12", "site-packages", "headroom", "providers", "opencode", "_dist")
	if err := os.MkdirAll(dist, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dist, "index.js"), []byte("// plugin"), 0644); err != nil {
		t.Fatal(err)
	}
	return dist
}

func TestOpenCodePluginDirFromManagedVenv(t *testing.T) {
	t.Setenv("HEADROOM_OPENCODE_PLUGIN_PATH", "")
	home := t.TempDir()
	venv := filepath.Join(home, "headroom-venv-123")
	want := writeFakeVenvPlugin(t, venv)

	if got := OpenCodePluginDir("", home); got != want {
		t.Fatalf("plugin dir = %q, want %q", got, want)
	}
}

func TestOpenCodePluginDirFollowsLauncherSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink layout differs on Windows; covered by the venv glob path")
	}
	t.Setenv("HEADROOM_OPENCODE_PLUGIN_PATH", "")
	home := t.TempDir()
	venv := filepath.Join(home, "headroom-venv-123")
	dist := writeFakeVenvPlugin(t, venv)
	// macOS temp dirs live under /var, a symlink to /private/var; the
	// resolver returns the fully evaluated path, so the expectation must
	// be resolved the same way.
	if resolved, err := filepath.EvalSymlinks(dist); err == nil {
		dist = resolved
	}

	binDir := filepath.Join(venv, "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatal(err)
	}
	realBin := filepath.Join(binDir, "headroom-real")
	if err := os.WriteFile(realBin, []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	launcher := filepath.Join(home, "headroom")
	if err := os.Symlink(realBin, launcher); err != nil {
		t.Fatal(err)
	}

	if got := OpenCodePluginDir(launcher, ""); got != dist {
		t.Fatalf("plugin dir via launcher = %q, want %q", got, dist)
	}
}

func TestOpenCodePluginDirOverrideWins(t *testing.T) {
	override := t.TempDir()
	if err := os.WriteFile(filepath.Join(override, "index.js"), []byte("// plugin"), 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HEADROOM_OPENCODE_PLUGIN_PATH", override)
	if got := OpenCodePluginDir("", t.TempDir()); got != override {
		t.Fatalf("override = %q, want %q", got, override)
	}
}

func TestOpenCodePluginDirMissingDegradesToEmpty(t *testing.T) {
	t.Setenv("HEADROOM_OPENCODE_PLUGIN_PATH", "")
	if got := OpenCodePluginDir("", t.TempDir()); got != "" {
		t.Fatalf("expected empty plugin dir without a bundled plugin, got %q", got)
	}
}

func TestDiscoverInitTargetsParsesClickCommands(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake CLI is POSIX-only")
	}
	bin := filepath.Join(t.TempDir(), "headroom")
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = \"init\" ]; then\n" +
		"cat <<'EOF'\n" +
		"Usage: headroom init [OPTIONS] [COMMAND] [ARGS]...\n" +
		"\n" +
		"Options:\n" +
		"  --port INTEGER\n" +
		"\n" +
		"Commands:\n" +
		"  claude    Install Claude Code durable hooks.\n" +
		"  codex     Install Codex durable hooks.\n" +
		"  copilot   Install Copilot durable hooks.\n" +
		"  openclaw  Install the OpenClaw plugin.\n" +
		"EOF\n" +
		"fi\n"
	if err := os.WriteFile(bin, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	targets, ok := DiscoverInitTargets(bin)
	if !ok {
		t.Fatal("expected successful discovery")
	}
	for _, name := range []string{"claude", "codex", "copilot", "openclaw"} {
		if !targets[name] {
			t.Fatalf("missing discovered target %q in %v", name, targets)
		}
	}
}

func TestDiscoverInitTargetsFailureIsNotFatal(t *testing.T) {
	if _, ok := DiscoverInitTargets(filepath.Join(t.TempDir(), "absent")); ok {
		t.Fatal("missing binary must report discovery failure")
	}
	if _, ok := DiscoverInitTargets(""); ok {
		t.Fatal("empty binary must report discovery failure")
	}
}

func TestDetectMissingBinaryIsUnknown(t *testing.T) {
	if caps := Detect(filepath.Join(t.TempDir(), "absent")); caps.Known {
		t.Fatal("missing binary must yield unknown capabilities")
	}
}
