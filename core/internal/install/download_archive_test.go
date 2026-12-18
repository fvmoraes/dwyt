package install

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestWriteExecutableKeepsIdenticalInode(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "worker")
	data := []byte("same executable")
	if err := os.WriteFile(dest, data, 0755); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(dest)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeExecutableReplacingRunning(dest, data); err != nil {
		t.Fatal(err)
	}
	if after, err := os.Stat(dest); err != nil || !os.SameFile(before, after) {
		t.Fatalf("replaced identical executable: %v", err)
	}
	if err := writeExecutableReplacingRunning(dest, []byte("real upgrade")); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(dest); err != nil || string(got) != "real upgrade" {
		t.Fatalf("upgrade failed: %q, %v", got, err)
	}
}

func TestWriteExecutablePreservesUserDirectory(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "worker")
	if err := os.Mkdir(dest, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest+".old", []byte("mine"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeExecutableReplacingRunning(dest, []byte("new")); err == nil {
		t.Error("replaced a directory")
	}
	if got, err := os.ReadFile(dest + ".old"); err != nil || string(got) != "mine" {
		t.Fatalf("damaged sibling: %q, %v", got, err)
	}
}

func TestLatestGitHubTagChecksProvenance(t *testing.T) {
	const base = "https://github.com/a/b/releases/tag/"
	for _, loc := range []string{
		"http://github.com/a/b/releases/tag/v1", "https://evil.test/a/b/releases/tag/v1",
		"https://github.com/c/d/releases/tag/v1", base + "../file", base + "v1%2Ffile", base + "v1?tag=v2",
	} {
		t.Run(loc, func(t *testing.T) {
			mockInstallHTTP(t, func(*http.Request) *http.Response { return installRedirect(loc) })
			if tag, err := latestGitHubTag("a/b"); err == nil {
				t.Fatalf("accepted tag %q", tag)
			}
		})
	}
	t.Run("relative redirect", func(t *testing.T) {
		mockInstallHTTP(t, func(*http.Request) *http.Response { return installRedirect("/a/b/releases/tag/v1") })
		if tag, err := latestGitHubTag("a/b"); err != nil || tag != "v1" {
			t.Fatalf("tag = %q, err = %v", tag, err)
		}
	})
	t.Run("non-redirect status", func(t *testing.T) {
		mockInstallHTTP(t, func(*http.Request) *http.Response {
			resp := installRedirect(base + "v1")
			resp.StatusCode = http.StatusNotModified
			return resp
		})
		if _, err := latestGitHubTag("a/b"); err == nil {
			t.Fatal("accepted Location on a 304")
		}
	})
}

func TestExpectedSHA256(t *testing.T) {
	sums := "abc123  codebase-memory-mcp-linux-amd64-portable.tar.gz\n" +
		"def456 *codebase-memory-mcp-windows-amd64.zip\n"
	if got := expectedSHA256([]byte(sums), "codebase-memory-mcp-windows-amd64.zip"); got != "def456" {
		t.Fatalf("zip sum = %q, want def456", got)
	}
	if got := expectedSHA256([]byte(sums), "codebase-memory-mcp-linux-amd64-portable.tar.gz"); got != "abc123" {
		t.Fatalf("tar sum = %q, want abc123", got)
	}
	if got := expectedSHA256([]byte(sums), "missing.zip"); got != "" {
		t.Fatalf("missing asset should yield empty, got %q", got)
	}
	if got := expectedSHA256([]byte("aaa  f.zip\nbbb  *f.zip\n"), "f.zip"); got != "" {
		t.Fatalf("ambiguous checksum: %q", got)
	}
}

func TestArchiveRejectsUnsafeEntries(t *testing.T) {
	for _, tc := range []struct {
		name string
		path string
		data []byte
	}{
		{"traversal", "../tool", []byte("wrong")},
		{"empty", "tool", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			gz := gzip.NewWriter(&buf)
			tw := tar.NewWriter(gz)
			writeTar(t, tw, tc.path, tc.data)
			if err := tw.Close(); err != nil {
				t.Fatal(err)
			}
			if err := gz.Close(); err != nil {
				t.Fatal(err)
			}
			if _, err := extractBinaryFromTarGz(buf.Bytes(), []string{"tool"}); err == nil {
				t.Fatal("accepted unsafe tar entry")
			}
		})
	}
	t.Run("zip symlink", func(t *testing.T) {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		h := &zip.FileHeader{Name: "tool"}
		h.SetMode(os.ModeSymlink | 0777)
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte("target")); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := extractBinaryFromZip(buf.Bytes(), []string{"tool"}); err == nil {
			t.Fatal("accepted zip symlink")
		}
	})
}

func TestExtractBinaryFromTarGz(t *testing.T) {
	want := []byte("#!/bin/sh\necho hi\n")
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	// a decoy file plus the real binary
	writeTar(t, tw, "README.md", []byte("docs"))
	writeTar(t, tw, "codebase-memory-mcp", want)
	tw.Close()
	gz.Close()

	got, err := extractBinaryFromTarGz(buf.Bytes(), []string{"codebase-memory-mcp", "codebase-memory-mcp.exe"})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("extracted %q, want %q", got, want)
	}

	if _, err := extractBinaryFromTarGz(buf.Bytes(), []string{"nonexistent"}); err == nil {
		t.Fatal("expected error when binary not present")
	}
	if _, err := extractBinaryFromTarGz(buf.Bytes()[:buf.Len()-1], []string{"codebase-memory-mcp"}); err == nil {
		t.Fatal("accepted truncated gzip trailer")
	}
}

func TestExtractBinaryFromZip(t *testing.T) {
	want := []byte("MZ-fake-windows-binary")
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("codebase-memory-mcp.exe")
	w.Write(want)
	zw.Close()

	got, err := extractBinaryFromZip(buf.Bytes(), []string{"codebase-memory-mcp", "codebase-memory-mcp.exe"})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("extracted %q, want %q", got, want)
	}
}

func TestCBMCPArchiveName(t *testing.T) {
	name, isZip := cbmcpArchiveName()
	if !strings.HasPrefix(name, "codebase-memory-mcp-ui-") {
		t.Fatalf("archive name should be the UI variant, got %q", name)
	}
	switch runtime.GOOS {
	case "windows":
		if !isZip || !strings.HasSuffix(name, ".zip") {
			t.Fatalf("windows should be a .zip, got %q (isZip=%v)", name, isZip)
		}
	case "linux":
		if isZip || !strings.Contains(name, "-portable.") || !strings.HasSuffix(name, ".tar.gz") {
			t.Fatalf("linux should be portable tar.gz, got %q", name)
		}
	default:
		if isZip || !strings.HasSuffix(name, ".tar.gz") {
			t.Fatalf("unix should be tar.gz, got %q", name)
		}
	}
}

func writeTar(t *testing.T, tw *tar.Writer, name string, data []byte) {
	t.Helper()
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0755, Size: int64(len(data)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(data); err != nil {
		t.Fatal(err)
	}
}
