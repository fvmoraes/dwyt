package install

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

const cbmcpRepo = "DeusData/codebase-memory-mcp"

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
	binName := "codebase-memory-mcp"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(dwytBin, binName)
	tag, err := latestGitHubTag(cbmcpRepo)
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
	if err := installReleaseBinary(rb); err != nil {
		return fmt.Errorf("cbmcp: %w", err)
	}

	return nil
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
