package install

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestCodebaseActivationWarning(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell fake executable")
	}
	cacheDir := filepath.Join(t.TempDir(), "codebase")
	for _, tc := range []struct {
		name, body, want string
	}{
		{"coordinated", "exit 0", ""},
		{"conflict", "echo 'CBM could not start because a conflicting CBM process is active' >&2; exit 1",
			"codebase-memory-mcp 9.9.9 instalado"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			bin := filepath.Join(dir, "codebase-memory-mcp")
			script := "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo \"codebase-memory-mcp 9.9.9\"; exit 0; fi\n" +
				"[ \"$CBM_CACHE_DIR\" = '" + cacheDir + "' ] || exit 3\n" + tc.body + "\n"
			if err := os.WriteFile(bin, []byte(script), 0755); err != nil {
				t.Fatal(err)
			}
			got := CodebaseActivationWarning(bin, cacheDir)
			if !strings.Contains(got, tc.want) {
				t.Fatalf("warning = %q, want it to contain %q", got, tc.want)
			}
			if tc.want == "" && got != "" {
				t.Fatalf("coordinated install must not warn: %q", got)
			}
		})
	}
	t.Run("un runnable binary is not probed", func(t *testing.T) {
		bin := filepath.Join(t.TempDir(), "codebase-memory-mcp")
		if err := os.WriteFile(bin, []byte("not an executable"), 0755); err != nil {
			t.Fatal(err)
		}
		if got := CodebaseActivationWarning(bin, cacheDir); got != "" {
			t.Fatalf("unrunnable binary produced a warning: %q", got)
		}
	})
}

func TestCBMCPRetiresSessionsBeforeReplacingBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("spawns a real process at the managed executable path")
	}
	sleepBin, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("sleep is required to hold the managed path open")
	}
	dir := t.TempDir()
	dest := CodebaseBinaryPath(dir)
	if err := copyFileForTest(sleepBin, dest); err != nil {
		t.Fatal(err)
	}
	sess := exec.Command(dest, "30")
	if err := sess.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() {
		_, _ = sess.Process.Wait()
		exited <- nil
	}()
	t.Cleanup(func() { _ = sess.Process.Kill() })
	waitExited := func(timeout time.Duration) error {
		select {
		case err := <-exited:
			return err
		case <-time.After(timeout):
			return fmt.Errorf("still running after %s", timeout)
		}
	}
	if err := waitExited(2 * time.Second); err == nil {
		t.Fatal("session process died before the install")
	}

	const repo = "https://github.com/DeusData/codebase-memory-mcp/releases/"
	const pinned = repo + "download/v0.13.0/"
	archive, isZip := cbmcpArchiveName()
	var buf bytes.Buffer
	name := "codebase-memory-mcp"
	if isZip {
		name += ".exe"
		zw := zip.NewWriter(&buf)
		w, zwErr := zw.Create(name)
		if zwErr != nil {
			t.Fatal(zwErr)
		}
		if _, zwErr = w.Write([]byte("#!/bin/sh\nexit 0\n")); zwErr != nil {
			t.Fatal(zwErr)
		}
		if zwErr = zw.Close(); zwErr != nil {
			t.Fatal(zwErr)
		}
	} else {
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		writeTar(t, tw, name, []byte("#!/bin/sh\nexit 0\n"))
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}
	}
	sum := sha256.Sum256(buf.Bytes())
	mockInstallHTTP(t, func(r *http.Request) *http.Response {
		switch r.URL.String() {
		case repo + "latest":
			return installRedirect(repo + "tag/v0.13.0")
		case pinned + archive:
			return installResponse(buf.String())
		case pinned + "checksums.txt":
			return installResponse(fmt.Sprintf("%x  %s\n", sum, archive))
		default:
			t.Fatalf("unexpected release URL %s", r.URL)
			return nil
		}
	})
	if err := CBMCP(dir); err != nil {
		t.Fatalf("install over a running session: %v", err)
	}
	updated, err := os.ReadFile(dest)
	if err != nil || string(updated) != "#!/bin/sh\nexit 0\n" {
		t.Fatalf("binary was not replaced: %q, %v", updated, err)
	}
	if err := waitExited(10 * time.Second); err != nil {
		t.Fatalf("previous session survived a binary change: %v", err)
	}
}

func copyFileForTest(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0755)
}

func TestCBMCPPinsReleaseAndPreservesWorkingBinary(t *testing.T) {
	const repo = "https://github.com/DeusData/codebase-memory-mcp/releases/"
	const pinned = repo + "download/v0.13.0/"
	archive, isZip := cbmcpArchiveName()
	var buf bytes.Buffer
	name := "codebase-memory-mcp"
	bad := []byte("not an executable")
	if isZip {
		name += ".exe"
		zw := zip.NewWriter(&buf)
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(bad); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
	} else {
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		writeTar(t, tw, name, bad)
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name string
		sum  [32]byte
	}{
		{"wrong checksum", sha256.Sum256(nil)},
		{"version check fails", sha256.Sum256(buf.Bytes())},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			dest := filepath.Join(dir, name)
			if err := os.WriteFile(dest, []byte("original"), 0755); err != nil {
				t.Fatal(err)
			}
			calls := make(map[string]int)
			mockInstallHTTP(t, func(r *http.Request) *http.Response {
				url := r.URL.String()
				calls[url]++
				switch url {
				case repo + "latest":
					return installRedirect(repo + "tag/v0.13.0")
				case pinned + archive:
					return installResponse(buf.String())
				case pinned + "checksums.txt":
					return installResponse(fmt.Sprintf("%x  %s\n", tc.sum, archive))
				default:
					t.Fatalf("unexpected release URL %s", url)
					return nil
				}
			})
			if err := CBMCP(dir); err == nil {
				t.Fatal("invalid release accepted")
			}
			if calls[repo+"latest"] != 1 || calls[pinned+archive] != 1 || calls[pinned+"checksums.txt"] != 1 {
				t.Fatalf("release requests: %v", calls)
			}
			if got, err := os.ReadFile(dest); err != nil || string(got) != "original" {
				t.Fatalf("damaged old binary: %q, %v", got, err)
			}
		})
	}
}
