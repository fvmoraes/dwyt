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
	"path/filepath"
	"testing"
)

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
