package install

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type installTransport func(*http.Request) *http.Response

func (fn installTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req), nil
}

// Intercept both release lookups and asset downloads. These tests run serially.
func mockInstallHTTP(t *testing.T, fn installTransport) {
	t.Helper()
	old := httpClient
	client := *old
	client.Transport = fn
	httpClient = &client
	t.Cleanup(func() { httpClient = old })
}

func installResponse(body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK, Header: make(http.Header),
		Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body)),
	}
}

func installRedirect(location string) *http.Response {
	resp := installResponse("")
	resp.StatusCode = http.StatusFound
	resp.Header.Set("Location", location)
	return resp
}

func TestInstallRedirectPolicy(t *testing.T) {
	const source = "https://github.com/a/b/releases/download/v1/file"
	for _, tc := range []struct {
		name, location string
		allowed        bool
	}{
		{"signed asset", "https://release-assets.githubusercontent.com/path?signature=xyz", true},
		{"downgrade", "http://github.com/path", false},
		{"foreign host", "https://github.com.example.org/path", false},
		{"credentials", "https://user@github.com/path", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mockInstallHTTP(t, func(r *http.Request) *http.Response {
				if r.URL.String() == source {
					return installRedirect(tc.location)
				}
				if !tc.allowed {
					t.Errorf("followed unsafe redirect to %s", r.URL)
				}
				return installResponse("ok")
			})
			if got := fetch(source); (got == "ok") != tc.allowed {
				t.Fatalf("fetch returned %q, allowed = %v", got, tc.allowed)
			}
		})
	}
}

func TestFetchRejectsPartialAndExcessiveBodies(t *testing.T) {
	for _, tc := range []struct {
		name string
		size int64
	}{
		{"partial", 100},
		{"over limit", 1 << 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mockInstallHTTP(t, func(*http.Request) *http.Response {
				resp := installResponse("partial")
				resp.ContentLength = tc.size
				return resp
			})
			if got := fetch("https://github.com/a/b/file"); got != "" {
				t.Fatal("returned a partial download")
			}
		})
	}
	t.Run("chunked over limit", func(t *testing.T) {
		mockInstallHTTP(t, func(*http.Request) *http.Response {
			resp := installResponse(strings.Repeat("x", maxMetadataBytes+1))
			resp.ContentLength = -1
			return resp
		})
		if got := fetch("https://github.com/a/b/file"); got != "" {
			t.Fatal("returned an oversized download")
		}
	})
}

func TestCanWriteDirPreservesUserFile(t *testing.T) {
	dir := t.TempDir()
	probe := filepath.Join(dir, ".dwyt-write-probe")
	if err := os.WriteFile(probe, []byte("mine"), 0600); err != nil {
		t.Fatal(err)
	}
	if !canWriteDir(dir) {
		t.Fatal("writable directory rejected")
	}
	if got, err := os.ReadFile(probe); err != nil || string(got) != "mine" {
		t.Fatalf("user file changed: %q, %v", got, err)
	}
}
