package install

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const obsidianTestBase = "https://github.com/obsidianmd/obsidian-releases/releases/download/v1.15.1/"

func obsidianReleaseJSON(name, url, digest string, size int) string {
	return fmt.Sprintf(`{"tag_name":"v1.15.1","assets":[{"name":%q,"browser_download_url":%q,"digest":%q,"size":%d}]}`,
		name, url, digest, size)
}

func TestObsidianAssetMetadata(t *testing.T) {
	const name = "Obsidian-1.15.1.AppImage"
	const url = obsidianTestBase + name
	const digest = "sha256:515ff49bb263d08841069adc46002dae94562e5041fb7762b3a1dcb7be10a51a"
	for _, tc := range []struct {
		name, url, digest string
		size              int
	}{
		{"missing digest", url, "", 138240796},
		{"malformed digest", url, "sha256:" + strings.Repeat("x", 64), 138240796},
		{"wrong algorithm", url, "sha1:" + digest[7:], 138240796},
		{"missing size", url, digest, 0},
		{"over limit", url, digest, 1 << 30},
		{"foreign repo", strings.Replace(url, "obsidianmd", "other", 1), digest, 138240796},
		{"different tag", strings.Replace(url, "v1.15.1", "v1.15.0", 1), digest, 138240796},
		{"different name", url + ".other", digest, 138240796},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mockInstallHTTP(t, func(*http.Request) *http.Response {
				return installResponse(obsidianReleaseJSON(name, tc.url, tc.digest, tc.size))
			})
			if _, err := latestObsidianAsset("linux", "amd64"); err == nil {
				t.Fatal("invalid metadata accepted")
			}
		})
	}
}

func TestObsidianAssetSelection(t *testing.T) {
	const name = "Obsidian-1.15.1.dmg"
	const digest = "sha256:e05c7e3e2262b14c965bb246dcb74a30fc9098bd669e42957c4d9f788d04fdf4"
	mockInstallHTTP(t, func(*http.Request) *http.Response {
		return installResponse(obsidianReleaseJSON(name, obsidianTestBase+name, digest, 233346990))
	})
	if got, err := latestObsidianAsset("darwin", "arm64"); err != nil || got.URL != obsidianTestBase+name {
		t.Errorf("universal dmg: %v, %v", got, err)
	}
	const arm = "Obsidian-1.15.1-arm64.AppImage"
	const armDigest = "sha256:2a0c0cae8329c708035c8aff905ba6bdec4153be300657cccb5a94ff0bbba898"
	mockInstallHTTP(t, func(*http.Request) *http.Response {
		return installResponse(obsidianReleaseJSON(arm, obsidianTestBase+arm, armDigest, 139388112))
	})
	if got, err := latestObsidianAsset("linux", "arm64"); err != nil || got.URL != obsidianTestBase+arm {
		t.Errorf("arm64 AppImage: %v, %v", got, err)
	}
	if _, err := latestObsidianAsset("linux", "amd64"); err == nil {
		t.Error("selected ARM-only AppImage on amd64")
	}
	const generic = "Obsidian-1.15.1.AppImage"
	mockInstallHTTP(t, func(*http.Request) *http.Response {
		return installResponse(obsidianReleaseJSON(generic, obsidianTestBase+generic, digest, 138240796))
	})
	if _, err := latestObsidianAsset("linux", "arm64"); err == nil {
		t.Error("selected amd64-only AppImage on ARM")
	}
}

func TestObsidianInstallerReportsFailuresAndWaits(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell fake installer")
	}
	dir := t.TempDir()
	fake := func(body string) string {
		path := filepath.Join(dir, "setup.exe")
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	if err := runObsidianInstaller(fake(`[ "$1" = "/S" ] && exit 1; exit 0`)); err != nil {
		t.Fatalf("installer that only runs in normal mode must succeed: %v", err)
	}
	err := runObsidianInstaller(fake(`echo 'blocked by policy' >&2; exit 2`))
	if err == nil || !strings.Contains(err.Error(), "blocked by policy") || !strings.Contains(err.Error(), "exit status 2") {
		t.Fatalf("installer failures were discarded: %v", err)
	}

	calls := 0
	find := func() (string, bool) {
		calls++
		return "/found/Obsidian.exe", calls >= 3
	}
	if loc, ok := waitForObsidianBinary(5, find); !ok || loc != "/found/Obsidian.exe" || calls != 3 {
		t.Fatalf("wait gave %q %v after %d calls", loc, ok, calls)
	}
	if _, ok := waitForObsidianBinary(2, func() (string, bool) { return "", false }); ok {
		t.Fatal("wait reported success without a binary")
	}
	if obsidianInstallWaitSeconds < 60 {
		t.Fatalf("post-install wait is %ds; Electron installers unpack asynchronously", obsidianInstallWaitSeconds)
	}
}

func TestObsidianAssetDownloadUsesLongBudget(t *testing.T) {
	mockInstallHTTP(t, func(*http.Request) *http.Response { return installResponse("") })
	client := obsidianDownloadClient()
	if client.Timeout != obsidianDownloadTimeout {
		t.Fatalf("asset client timeout = %v, want the %s budget", client.Timeout, obsidianDownloadTimeout)
	}
	if client == httpClient {
		t.Fatal("asset client must be a copy that carries the intercepted transport")
	}
}

func TestObsidianFailedDownloadLeavesExistingTempFiles(t *testing.T) {
	dir := t.TempDir()
	for _, key := range []string{"TMPDIR", "TEMP", "TMP"} {
		t.Setenv(key, dir)
	}
	if os.TempDir() != dir {
		t.Skip("cannot isolate system temp directory")
	}
	for _, tc := range []struct {
		name, asset, existing string
		install               func() (string, error)
	}{
		{"windows", "Obsidian-1.15.1.exe", "Obsidian-dwyt-setup.exe", installObsidianWindowsInstaller},
		{"mac", "Obsidian-1.15.1-universal.dmg", "Obsidian-dwyt.dmg", installObsidianMacOSDMG},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dest := filepath.Join(dir, tc.existing)
			if err := os.WriteFile(dest, []byte("mine"), 0600); err != nil {
				t.Fatal(err)
			}
			downloaded := false
			mockInstallHTTP(t, func(r *http.Request) *http.Response {
				if r.URL.String() == obsidianReleasesAPI {
					digest := "sha256:" + strings.Repeat("0", 64)
					return installResponse(obsidianReleaseJSON(tc.asset, obsidianTestBase+tc.asset, digest, 123456789))
				}
				downloaded = true
				resp := installResponse("")
				resp.StatusCode = http.StatusBadGateway
				return resp
			})
			if _, err := tc.install(); err == nil || !downloaded {
				t.Fatalf("expected a failed download: %v", err)
			}
			if got, err := os.ReadFile(dest); err != nil || string(got) != "mine" {
				t.Fatalf("deleted an existing temp file: %q, %v", got, err)
			}
		})
	}
}

func TestObsidianLinuxChecksIntegrityBeforePublish(t *testing.T) {
	const name = "Obsidian-1.15.1.AppImage"
	const url = obsidianTestBase + name
	body := strings.Repeat("a", 10_000_001)
	sum := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(body)))
	for _, tc := range []struct {
		name, body, digest string
		status             int
		wantOK             bool
	}{
		{"verified", body, sum, http.StatusOK, true},
		{"wrong digest", body, "sha256:" + strings.Repeat("0", 64), http.StatusOK, false},
		{"partial", body[1:], sum, http.StatusOK, false},
		{"extra byte", body + "!", sum, http.StatusOK, false},
		{"http error", body, sum, http.StatusBadGateway, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mockInstallHTTP(t, func(r *http.Request) *http.Response {
				switch r.URL.String() {
				case obsidianReleasesAPI:
					return installResponse(obsidianReleaseJSON(name, url, tc.digest, len(body)))
				case url:
					resp := installResponse(tc.body)
					resp.StatusCode = tc.status
					resp.ContentLength = -1 // chunked response
					return resp
				default:
					t.Fatalf("unexpected request: %s", r.URL)
					return nil
				}
			})
			dir := t.TempDir()
			dest := filepath.Join(dir, "Obsidian.AppImage")
			asset, err := latestObsidianAsset("linux", "amd64")
			if err != nil {
				t.Fatal(err)
			}
			err = downloadObsidianAppImage(asset, dest)
			if (err == nil) != tc.wantOK {
				t.Errorf("download: %v, want success = %v", err, tc.wantOK)
			}
			files, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if !tc.wantOK && len(files) != 0 {
				t.Fatalf("left files after rejection: %v", files)
			}
			if tc.wantOK {
				fi, err := os.Stat(dest)
				if err != nil || len(files) != 1 || fi.Size() != int64(len(body)) {
					t.Fatalf("published files = %v, stat: %v", files, err)
				}
				if runtime.GOOS != "windows" && fi.Mode()&0100 == 0 {
					t.Fatal("AppImage is not executable")
				}
				if err := downloadObsidianAppImage(asset, dest); err == nil {
					t.Fatal("overwrote an existing destination")
				}
				if after, err := os.Stat(dest); err != nil || !os.SameFile(fi, after) {
					t.Fatalf("original destination changed: %v", err)
				}
			}
		})
	}
}

func TestObsidianPreservesUserFiles(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "obsidian")
	if err := os.WriteFile(link, []byte("mine"), 0600); err != nil {
		t.Fatal(err)
	}
	createObsidianSymlink(dir, filepath.Join(dir, "Obsidian.AppImage"))
	if got, err := os.ReadFile(link); err != nil || string(got) != "mine" {
		t.Errorf("removed existing file: %q, %v", got, err)
	}
	app := filepath.Join(dir, "Obsidian.app")
	if err := os.Mkdir(app, 0700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(app, "mine")
	if err := os.WriteFile(marker, []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	if _, err := copyObsidianApp(filepath.Join(dir, "missing"), dir); err == nil {
		t.Error("accepted missing bundle")
	}
	if got, err := os.ReadFile(marker); err != nil || string(got) != "data" {
		t.Fatalf("removed existing bundle: %q, %v", got, err)
	}
}

func TestObsidianMountDMG(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX hdiutil stub")
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("TMPDIR", dir)
	stub := `#!/bin/sh
if [ "$1" = "detach" ]; then
  echo "$@" > "$TMPDIR/detached"
  exit 0
fi
case " $* " in *" -readonly "*) ;; *) exit 1 ;; esac
while [ "$#" -gt 0 ]; do
  if [ "$1" = "-mountpoint" ] && [ -d "$2" ]; then exit 0; fi
  shift
done
exit 1
`
	if err := os.WriteFile(filepath.Join(dir, "hdiutil"), []byte(stub), 0700); err != nil {
		t.Fatal(err)
	}
	mount, detach, err := mountDMG(filepath.Join(dir, "app.dmg"))
	if err != nil || mount == "" {
		t.Fatalf("mount = %q, err = %v", mount, err)
	}
	detach()
	if _, err := os.Stat(mount); !os.IsNotExist(err) {
		t.Fatalf("temporary mount still exists: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "detached")); err != nil || !strings.Contains(string(got), mount) {
		t.Fatalf("detach = %q, err = %v", got, err)
	}
}
