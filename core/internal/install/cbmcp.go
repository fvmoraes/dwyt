package install

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const cbmcpRepo = "DeusData/codebase-memory-mcp"

// CodebaseBinaryPath is where DWYT manages the codebase-memory-mcp executable.
func CodebaseBinaryPath(dwytBin string) string {
	return filepath.Join(dwytBin, codebaseBinaryName())
}

func codebaseBinaryName() string {
	binName := "codebase-memory-mcp"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	return binName
}

// CBMCP installs the codebase-memory-mcp UI binary into dwytBin by downloading
// the prebuilt release archive directly in Go (no bash/curl/tar needed), with
// SHA-256 checksum verification. This works natively on Linux, macOS, and
// Windows. The UI variant exposes the visualization HTTP server on :9749; the
// standard build is stdio-only. DWYT manages agent config itself, so the
// upstream "install -y" step is intentionally not run.
func CBMCP(dwytBin string) error {
	if runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
		return fmt.Errorf("cbmcp: unsupported architecture %s", runtime.GOARCH)
	}
	binPath := CodebaseBinaryPath(dwytBin)
	tag, err := resolveGitHubVersion(ToolRegistry["cbmcp"])
	if err != nil {
		return fmt.Errorf("cbmcp: %w", err)
	}
	base := "https://github.com/" + cbmcpRepo + "/releases/download/" + tag
	archive, isZip := cbmcpArchiveName()
	rb := releaseBinary{
		archiveURL:  base + "/" + archive,
		checksumURL: base + "/checksums.txt",
		archiveName: archive,
		destPath:    binPath,
		innerNames:  []string{"codebase-memory-mcp", "codebase-memory-mcp.exe"},
		isZip:       isZip,
		verify: func(path string) error {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if err := exec.CommandContext(ctx, path, "--version").Run(); err != nil {
				return fmt.Errorf("binário não executa: %w", err)
			}
			return nil
		},
	}
	if err := installReleaseBinary(rb, func() error {
		return RetireCodebaseSessions(binPath)
	}); err != nil {
		return fmt.Errorf("cbmcp: %w", err)
	}

	return nil
}

// CodebaseActivationWarning reports why the installed codebase-memory-mcp
// cannot serve yet. The tool refuses work while processes from another build
// or cache root are active — correct safety behaviour, but it means replacing
// the binary while agent sessions still run the previous build leaves every
// new call failing. The installer must say so instead of reporting a clean
// "ok". cacheDir must be the same CBM_CACHE_DIR the agent configurations use.
func CodebaseActivationWarning(binPath, cacheDir string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	env := append(os.Environ(), "CBM_CACHE_DIR="+cacheDir)
	version, err := exec.CommandContext(ctx, binPath, "--version").CombinedOutput()
	if err != nil {
		return "" // not runnable here; the installer's own verification reports that
	}
	probe := exec.CommandContext(ctx, binPath, "cli", "list_projects")
	probe.Env = env
	out, err := probe.CombinedOutput()
	if err == nil {
		return ""
	}
	detail := strings.TrimSpace(string(out))
	if runes, max := []rune(detail), 600; len(runes) > max {
		detail = string(runes[:max]) + "…"
	}
	return fmt.Sprintf("codebase-memory-mcp %s instalado, mas ainda não pode iniciar: %s Feche e reabra as sessões de agentes que usam a build anterior e reinicie os serviços do DWYT.",
		strings.TrimSpace(string(version)), detail)
}

// cbmcpArchiveName builds the release archive name for the current platform,
// mirroring the upstream install.sh naming scheme. Returns the name and whether
// it is a zip (Windows) vs tar.gz.
func cbmcpArchiveName() (string, bool) {
	goos := runtime.GOOS // linux | darwin | windows
	arch := runtime.GOARCH
	ext := "tar.gz"
	isZip := false
	if goos == "windows" {
		ext = "zip"
		isZip = true
	}
	// Linux ships a fully-static "-portable" build for old-glibc compatibility.
	portable := ""
	if goos == "linux" {
		portable = "-portable"
	}
	return fmt.Sprintf("codebase-memory-mcp-ui-%s-%s%s.%s", goos, arch, portable, ext), isZip
}
