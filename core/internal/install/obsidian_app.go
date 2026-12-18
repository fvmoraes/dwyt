package install

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/fvmoraes/dwyt/internal/brain"
)

// InstallObsidianApp baixa e instala a aplicação desktop do Obsidian.
// Retorna o path do binário instalado, ou um existente caso o app já
// esteja presente no sistema.
//
// O fluxo macOS é grande o suficiente para morar em obsidian_app_macos.go.
// Linux e Windows ficam aqui — são curtos e raramente mudam.
// (Nota: nomes terminados em _linux.go/_windows.go ativariam build tags
// implícitos no Go, então mantemos tudo em obsidian_app.go.)
func InstallObsidianApp() (string, error) {
	switch runtime.GOOS {
	case "linux":
		return installObsidianLinux()
	case "darwin":
		return installObsidianMacOS()
	case "windows":
		return installObsidianWindows()
	default:
		return "", fmt.Errorf("unsupported OS: %s", runtime.GOOS)
	}
}

// ── Linux ────────────────────────────────────────────────────────────────────

func installObsidianLinux() (string, error) {
	if existing, ok := brain.FindObsidianBinary(); ok {
		return existing, nil
	}

	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return "", fmt.Errorf("obsidian: invalid home directory")
	}
	binDir := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		return "", err
	}
	appImagePath := filepath.Join(binDir, "Obsidian.AppImage")

	asset, err := latestObsidianAsset("linux", runtime.GOARCH)
	if err != nil {
		return "", err
	}
	if err := downloadObsidianAppImage(asset, appImagePath); err != nil {
		return "", err
	}
	createObsidianSymlink(binDir, appImagePath)
	return appImagePath, nil
}

func downloadObsidianAppImage(asset obsidianAsset, dest string) error {
	tmp, err := downloadObsidianAsset(asset, filepath.Dir(dest))
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	if err := os.Chmod(tmp, 0755); err != nil {
		return err
	}
	// Publish atomically without overwriting a file or following a symlink.
	return os.Link(tmp, dest)
}

func createObsidianSymlink(binDir, appImagePath string) {
	// Optional shortcut: an existing command belongs to the user.
	_ = os.Symlink(appImagePath, filepath.Join(binDir, "obsidian"))
}

// ── Windows ──────────────────────────────────────────────────────────────────

// installObsidianWindows installs the Obsidian desktop app. Preferred path is
// winget (per-user, silent, no admin, stays updatable); if winget is missing or
// fails it falls back to downloading the official Windows installer from the
// GitHub releases and running it silently. Returns the resolved binary path.
func installObsidianWindows() (string, error) {
	if existing, ok := brain.FindObsidianBinary(); ok {
		return existing, nil
	}

	if _, err := exec.LookPath("winget"); err == nil {
		fmt.Println("  → obsidian: instalando via winget (Obsidian.Obsidian)…")
		if err := runWingetInstall("Obsidian.Obsidian"); err != nil {
			fmt.Printf("  ⚠ obsidian: winget falhou (%v); tentando instalador oficial…\n", err)
		} else if loc, ok := waitForObsidianBinary(5, brain.FindObsidianBinary); ok {
			return loc, nil
		}
	}

	loc, err := installObsidianWindowsInstaller()
	if err != nil {
		return "", fmt.Errorf("obsidian: instalação automática falhou (%w); instale manualmente de https://obsidian.md/download", err)
	}
	return loc, nil
}

// installObsidianWindowsInstaller downloads the official Windows installer and
// runs it silently (electron-builder NSIS one-click installer honours "/S";
// older Squirrel builds install per-user regardless of the flag).
func installObsidianWindowsInstaller() (string, error) {
	asset, err := latestObsidianAsset("windows", runtime.GOARCH)
	if err != nil {
		return "", err
	}
	fmt.Printf("  → obsidian: baixando instalador de %s\n", asset.URL)
	exePath, err := downloadObsidianAsset(asset, "")
	if err != nil {
		return "", err
	}
	defer os.Remove(exePath)

	fmt.Println("  → obsidian: executando instalador silencioso…")
	if err := runObsidianInstaller(exePath); err != nil {
		fmt.Printf("  ⚠ obsidian: %v\n", err)
	}

	if loc, ok := waitForObsidianBinary(obsidianInstallWaitSeconds, brain.FindObsidianBinary); ok {
		return loc, nil
	}
	return "", fmt.Errorf("instalador executou mas o binário não foi encontrado em: %s",
		strings.Join(brain.ObsidianBinaryCandidates(), ", "))
}

// Obsidian installers are several hundred megabytes and unpack asynchronously
// after the installer process exits, so both budgets are larger than those of
// the smaller release downloads.
const (
	obsidianDownloadTimeout    = 30 * time.Minute
	obsidianInstallWaitSeconds = 120
)

// obsidianDownloadClient keeps the shared client's transport and redirect
// policy and only extends the time budget for large installer assets.
func obsidianDownloadClient() *http.Client {
	client := *httpClient
	client.Timeout = obsidianDownloadTimeout
	return &client
}

// runObsidianInstaller runs the official installer silently and falls back to
// a normal run when the silent flag is refused. Every failure is reported with
// the installer's own output instead of being discarded.
func runObsidianInstaller(exePath string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	silentOut, silentErr := exec.CommandContext(ctx, exePath, "/S").CombinedOutput()
	if silentErr == nil {
		return nil
	}
	fmt.Printf("  ⚠ obsidian: modo silencioso recusado (%v); executando no modo normal…\n", silentErr)
	plainOut, plainErr := exec.CommandContext(ctx, exePath).CombinedOutput()
	if plainErr == nil {
		return nil
	}
	return fmt.Errorf("instalador falhou (silencioso: %v; normal: %v): %s",
		silentErr, plainErr, firstNonEmptyLine(string(silentOut)+"\n"+string(plainOut)))
}

func firstNonEmptyLine(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return "sem saída"
}

// waitForObsidianBinary polls for the installed Obsidian binary, since the
// installer drops files asynchronously.
func waitForObsidianBinary(seconds int, find func() (string, bool)) (string, bool) {
	for i := 0; i < seconds; i++ {
		if loc, ok := find(); ok {
			return loc, true
		}
		time.Sleep(time.Second)
	}
	return "", false
}
