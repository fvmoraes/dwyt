package headroom

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const detectTimeout = 15 * time.Second

// Detect runs `<bin> --version` and maps the output to capabilities. Any
// failure (missing binary, timeout, unparseable output) yields
// UnknownCapabilities: a detection problem must never block the original AI
// workflow, only narrow the optional integration.
func Detect(bin string) Capabilities {
	if bin == "" {
		return UnknownCapabilities()
	}
	ctx, cancel := context.WithTimeout(context.Background(), detectTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "--version").CombinedOutput()
	if err != nil {
		return UnknownCapabilities()
	}
	return VersionFromOutput(string(out))
}

// OpenCodePluginDir resolves the directory of the bundled OpenCode transport
// plugin shipped inside the Headroom wheel
// (headroom/providers/opencode/_dist). OpenCode loads local plugins from a
// directory, and the plugin self-configures from the proxyUrl option DWYT
// passes in the config, so no environment mutation of a running harness is
// required.
//
// Resolution order mirrors upstream:
//  1. HEADROOM_OPENCODE_PLUGIN_PATH override (must exist).
//  2. The venv the headroom launcher points at (symlink resolution).
//  3. Any DWYT-managed headroom venv under dwytHome, newest first.
//
// Returns "" when no bundled plugin is found; callers must then degrade
// gracefully instead of inventing a transport mechanism.
func OpenCodePluginDir(headroomBin, dwytHome string) string {
	if override := strings.TrimSpace(os.Getenv("HEADROOM_OPENCODE_PLUGIN_PATH")); override != "" {
		if pluginDirValid(override) {
			return override
		}
		return ""
	}

	var candidates []string
	if headroomBin != "" {
		if resolved, err := filepath.EvalSymlinks(headroomBin); err == nil {
			// <venv>/bin/headroom(.exe) → <venv>
			venvDir := filepath.Dir(filepath.Dir(resolved))
			candidates = append(candidates, venvDir)
		}
	}
	if dwytHome != "" {
		if matches, err := filepath.Glob(filepath.Join(dwytHome, "headroom-venv-*")); err == nil {
			// Newest mtime first: reinstallations create fresh venvs and the
			// launcher may still point at a stale one during a repair.
			sort.Slice(matches, func(i, j int) bool {
				infoI, errI := os.Stat(matches[i])
				infoJ, errJ := os.Stat(matches[j])
				if errI != nil || errJ != nil {
					return matches[i] > matches[j]
				}
				return infoI.ModTime().After(infoJ.ModTime())
			})
			candidates = append(candidates, matches...)
		}
	}

	for _, venvDir := range candidates {
		if dir := pluginDirInVenv(venvDir); dir != "" {
			return dir
		}
	}
	return ""
}

// pluginDirInVenv globs the site-packages layout across Python versions and
// platforms (lib/pythonX.Y/site-packages on POSIX, Lib/site-packages on
// Windows).
func pluginDirInVenv(venvDir string) string {
	patterns := []string{
		filepath.Join(venvDir, "lib", "python*", "site-packages", "headroom", "providers", "opencode", "_dist"),
		filepath.Join(venvDir, "Lib", "site-packages", "headroom", "providers", "opencode", "_dist"),
	}
	for _, pattern := range patterns {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			continue
		}
		for _, dir := range matches {
			if pluginDirValid(dir) {
				return dir
			}
		}
	}
	return ""
}

func pluginDirValid(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, "index.js"))
	return err == nil && !info.IsDir()
}

// DiscoverInitTargets asks the installed CLI which durable `init` targets it
// supports, so new upstream targets are accommodated without a DWYT code
// change. It parses the "Commands:" section of `headroom init --help`.
// Returns false when discovery is unavailable; callers fall back to the
// last known-good target set.
func DiscoverInitTargets(bin string) (map[string]bool, bool) {
	if bin == "" {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), detectTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "init", "--help").CombinedOutput()
	if err != nil {
		return nil, false
	}
	targets := make(map[string]bool)
	inCommands := false
	for _, line := range strings.Split(string(out), "\n") {
		trimmed := strings.TrimSpace(line)
		if !inCommands {
			if trimmed == "Commands:" {
				inCommands = true
			}
			continue
		}
		if trimmed == "" {
			break
		}
		// Click renders "  name   description"; the name is the first field.
		fields := strings.Fields(trimmed)
		if len(fields) == 0 {
			break
		}
		name := fields[0]
		if isInitTargetName(name) {
			targets[name] = true
		}
	}
	if len(targets) == 0 {
		return nil, false
	}
	return targets, true
}

func isInitTargetName(name string) bool {
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return name != ""
}
