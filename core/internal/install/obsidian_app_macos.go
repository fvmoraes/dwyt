package install

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/fvmoraes/dwyt/internal/brain"
)

func installObsidianMacOS() (string, error) {
	if existing, ok := brain.FindObsidianBinary(); ok {
		return existing, nil
	}

	if path, ok := tryHomebrewCask(); ok {
		return path, nil
	}
	return installObsidianMacOSDMG()
}

// tryHomebrewCask é o caminho preferido em macOS: brew cuida de Gatekeeper,
// quarantine e atualizações automáticas. Retorna ok=false se brew não está
// instalado ou se o cask falhou — chamadores devem cair pro DMG.
func tryHomebrewCask() (string, bool) {
	brewPath, err := exec.LookPath("brew")
	if err != nil {
		return "", false
	}
	fmt.Printf("  → obsidian via homebrew cask...\n")
	out, bErr := exec.Command(brewPath, "install", "--cask", "obsidian").CombinedOutput()
	if bErr != nil {
		fmt.Printf("  ⚠ homebrew falhou, tentando DMG: %s\n", strings.TrimSpace(string(out)))
		return "", false
	}
	if loc, ok := brain.FindObsidianBinary(); ok {
		return loc, true
	}
	return "", false
}

func installObsidianMacOSDMG() (string, error) {
	asset, err := latestObsidianAsset("darwin", runtime.GOARCH)
	if err != nil {
		return "", fmt.Errorf("obsidian: %w (instale manualmente: https://obsidian.md/download)", err)
	}
	fmt.Printf("  → obsidian: baixando DMG de %s\n", asset.URL)
	dmgPath, err := downloadObsidianAsset(asset, "")
	if err != nil {
		return "", err
	}
	defer os.Remove(dmgPath)
	mount, detach, err := mountDMG(dmgPath)
	if err != nil {
		return "", err
	}
	defer detach()

	src := filepath.Join(mount, "Obsidian.app")
	if fi, err := os.Lstat(src); err != nil || !fi.IsDir() {
		return "", fmt.Errorf("obsidian: Obsidian.app não encontrado em %s", mount)
	}
	target, err := chooseObsidianTargetDir()
	if err != nil {
		return "", err
	}
	return copyObsidianApp(src, target)
}

// mountDMG monta o DMG e retorna o mount point com uma função detach que o
// chamador deve invocar (defer) pra liberar o volume.
func mountDMG(dmgPath string) (mount string, detach func(), err error) {
	fmt.Printf("  → obsidian: montando DMG...\n")
	mount, err = os.MkdirTemp("", "dwyt-obsidian-mount-*")
	if err != nil {
		return "", nil, err
	}
	// Set the mount point explicitly; hdiutil's tabular output can be empty.
	args := []string{"attach", "-readonly", "-nobrowse", "-noautoopen", "-mountpoint", mount, dmgPath}
	if err := exec.Command("hdiutil", args...).Run(); err != nil {
		_ = os.Remove(mount)
		return "", nil, fmt.Errorf("obsidian: hdiutil attach: %w", err)
	}
	detach = func() {
		_ = exec.Command("hdiutil", "detach", "-quiet", mount).Run()
		_ = os.Remove(mount)
	}
	return mount, detach, nil
}

// chooseObsidianTargetDir escolhe /Applications quando gravável (caso
// comum em macOS modernos), senão cai pra ~/Applications.
func chooseObsidianTargetDir() (string, error) {
	if canWriteDir("/Applications") {
		return "/Applications", nil
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return "", fmt.Errorf("obsidian: /Applications não é gravável e $HOME é inválido")
	}
	target := filepath.Join(home, "Applications")
	if err := os.MkdirAll(target, 0755); err != nil {
		return "", fmt.Errorf("obsidian: criar %s: %w", target, err)
	}
	return target, nil
}

func copyObsidianApp(src, targetDir string) (string, error) {
	target := filepath.Join(targetDir, "Obsidian.app")
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		return "", fmt.Errorf("obsidian: destino indisponível: %s", target)
	}
	stage, err := os.MkdirTemp(targetDir, ".dwyt-obsidian-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	fmt.Printf("  → obsidian: copiando para %s...\n", target)
	if out, err := exec.Command("cp", "-R", src, stage).CombinedOutput(); err != nil {
		return "", fmt.Errorf("obsidian: cp: %w\n%s", err, string(out))
	}
	bundle := filepath.Join(stage, "Obsidian.app")
	binary := filepath.Join("Contents", "MacOS", "Obsidian")
	fi, err := os.Lstat(filepath.Join(bundle, binary))
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0111 == 0 {
		return "", fmt.Errorf("obsidian: invalid app bundle")
	}
	if err := os.Rename(bundle, target); err != nil {
		return "", err
	}
	return filepath.Join(target, binary), nil
}
