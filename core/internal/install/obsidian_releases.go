package install

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const obsidianReleasesAPI = "https://api.github.com/repos/obsidianmd/obsidian-releases/releases/latest"

type obsidianAsset struct {
	Name   string `json:"name"`
	URL    string `json:"browser_download_url"`
	Digest string `json:"digest"`
	Size   int64  `json:"size"`
}

// The unsuffixed AppImage is x86-64. The DMG is universal; Windows also
// publishes a single installer, with architecture-specific builds preferred.
func obsidianAssetSuffixes(goos, arch string) []string {
	switch goos + "/" + arch {
	case "linux/amd64":
		return []string{".AppImage", "-amd64.AppImage", "-x64.AppImage", "-x86_64.AppImage"}
	case "linux/arm64":
		return []string{"-arm64.AppImage", "-aarch64.AppImage"}
	case "darwin/amd64":
		return []string{"-universal.dmg", ".dmg", "-x64.dmg", "-amd64.dmg", "-intel.dmg"}
	case "darwin/arm64":
		return []string{"-universal.dmg", ".dmg", "-arm64.dmg"}
	case "windows/amd64":
		return []string{"-x64.exe", "-amd64.exe", "-universal.exe", ".exe"}
	case "windows/arm64":
		return []string{"-arm64.exe", "-universal.exe", ".exe"}
	}
	return nil
}

func latestObsidianAsset(goos, arch string) (obsidianAsset, error) {
	data, err := fetchBytes(obsidianReleasesAPI, maxMetadataBytes)
	if err != nil {
		return obsidianAsset{}, fmt.Errorf("obsidian release lookup: %w", err)
	}
	var release struct {
		Tag    string          `json:"tag_name"`
		Assets []obsidianAsset `json:"assets"`
	}
	if err := json.Unmarshal(data, &release); err != nil {
		return obsidianAsset{}, fmt.Errorf("obsidian release decode: %w", err)
	}
	if !releaseTag.MatchString(release.Tag) {
		return obsidianAsset{}, fmt.Errorf("obsidian: invalid release tag")
	}
	base := "https://github.com/obsidianmd/obsidian-releases/releases/download/" + release.Tag + "/"
	prefix := "Obsidian-" + strings.TrimPrefix(release.Tag, "v")
	for _, suffix := range obsidianAssetSuffixes(goos, arch) {
		for _, a := range release.Assets {
			if !strings.EqualFold(a.Name, prefix+suffix) {
				continue
			}
			if a.URL != base+a.Name || a.Size < 10_000_000 || a.Size > 512<<20 {
				return obsidianAsset{}, fmt.Errorf("obsidian: unexpected URL or size for %s", a.Name)
			}
			digest, ok := strings.CutPrefix(a.Digest, "sha256:")
			sum, err := hex.DecodeString(digest)
			if !ok || err != nil || len(sum) != sha256.Size {
				return obsidianAsset{}, fmt.Errorf("obsidian: missing or invalid SHA-256 for %s", a.Name)
			}
			return a, nil
		}
	}
	return obsidianAsset{}, fmt.Errorf("obsidian: no release asset for %s/%s", goos, arch)
}

// Download into a private, unique file. The caller owns it only after the
// entire response matches both the size and digest from the GitHub API.
func downloadObsidianAsset(asset obsidianAsset, dir string) (string, error) {
	resp, err := openDownloadWith(asset.URL, asset.Size, obsidianDownloadClient())
	if err != nil {
		return "", fmt.Errorf("obsidian download: %w", err)
	}
	defer resp.Body.Close()
	if resp.ContentLength >= 0 && resp.ContentLength != asset.Size {
		return "", fmt.Errorf("obsidian: unexpected Content-Length for %s", asset.Name)
	}
	f, err := os.CreateTemp(dir, ".dwyt-obsidian-*"+filepath.Ext(asset.Name))
	if err != nil {
		return "", err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, asset.Size+1))
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil && n != asset.Size {
		err = fmt.Errorf("size mismatch: got %d, expected %d", n, asset.Size)
	}
	if err == nil && !strings.EqualFold(asset.Digest, "sha256:"+hex.EncodeToString(h.Sum(nil))) {
		err = fmt.Errorf("SHA-256 mismatch")
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", fmt.Errorf("obsidian download %s: %w", asset.Name, err)
	}
	return f.Name(), nil
}
