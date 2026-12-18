package install

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const (
	maxArchiveBytes = 128 << 20
	maxBinaryBytes  = 512 << 20
)

var releaseTag = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._+-]{0,127}$`)

// releaseBinary describes a prebuilt binary published as a release archive
// (tar.gz or zip) alongside a checksums.txt. installReleaseBinary downloads,
// verifies, extracts, and installs it natively in Go — no bash/curl/tar/unzip
// process required, so it works identically on Linux, macOS, and Windows.
type releaseBinary struct {
	archiveURL  string   // full URL to the .tar.gz/.zip
	checksumURL string   // full URL to checksums.txt
	archiveName string   // archive filename as listed in checksums.txt
	destPath    string   // where to install the extracted binary
	innerNames  []string // acceptable basenames of the binary inside the archive
	isZip       bool
	verify      func(string) error // optional check before publishing a new executable
}

func installReleaseBinary(rb releaseBinary, beforeReplace func() error) error {
	archive, err := fetchBytes(rb.archiveURL, maxArchiveBytes)
	if err != nil {
		return fmt.Errorf("download %s: %w", rb.archiveName, err)
	}

	// Verify the archive against the manifest from the same release.
	sums, err := fetchBytes(rb.checksumURL, maxMetadataBytes)
	if err != nil {
		return fmt.Errorf("download checksums.txt: %w", err)
	}
	expected := expectedSHA256(sums, rb.archiveName)
	if expected == "" {
		return fmt.Errorf("checksum for %s not found in checksums.txt", rb.archiveName)
	}
	actual := hex.EncodeToString(sha256Sum(archive))
	if !strings.EqualFold(expected, actual) {
		return fmt.Errorf("checksum mismatch for %s (expected %s, got %s)", rb.archiveName, expected, actual)
	}

	var binData []byte
	if rb.isZip {
		binData, err = extractBinaryFromZip(archive, rb.innerNames)
	} else {
		binData, err = extractBinaryFromTarGz(archive, rb.innerNames)
	}
	if err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(rb.destPath), 0755); err != nil {
		return err
	}
	if err := writeVerifiedExecutable(rb.destPath, binData, rb.verify, beforeReplace); err != nil {
		return fmt.Errorf("write %s: %w", rb.destPath, err)
	}
	return nil
}

// writeExecutableReplacingRunning writes binData to destPath even when destPath
// is an executable that is currently running. On Windows the OS refuses to
// overwrite or delete a running .exe ("The process cannot access the file
// because it is being used by another process"), but it *does* allow renaming
// it. So we stage the new bytes in a sibling temp file and atomically rename it
// into place, moving any locked existing binary aside first. On Unix this is a
// plain atomic replace via rename.
func writeExecutableReplacingRunning(destPath string, binData []byte) error {
	return writeVerifiedExecutable(destPath, binData, nil, nil)
}

func writeVerifiedExecutable(destPath string, binData []byte, verify func(string) error, beforeReplace func() error) error {
	// Replacing a running daemon with identical bytes still unlinks its
	// inode, breaking worker checks against /proc/<pid>/exe.
	info, err := os.Lstat(destPath)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if info != nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("refusing to replace non-regular file %s", destPath)
		}
		executable := runtime.GOOS == "windows" || (info.Mode()&0100 != 0 && info.Mode()&0022 == 0)
		if executable && info.Size() == int64(len(binData)) && sameExecutableContents(destPath, binData) {
			if verify != nil {
				return verify(destPath)
			}
			return nil
		}
	}

	dir := filepath.Dir(destPath)
	tmp, err := os.CreateTemp(dir, filepath.Base(destPath)+".new-*"+filepath.Ext(destPath))
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	// Best-effort cleanup if we don't end up moving it into place.
	defer func() { _ = os.Remove(tmpPath) }()

	if _, err := tmp.Write(binData); err != nil {
		if closeErr := tmp.Close(); closeErr != nil {
			return errors.Join(err, fmt.Errorf("close temporary executable: %w", closeErr))
		}
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, 0755); err != nil {
		return err
	}
	if verify != nil {
		if err := verify(tmpPath); err != nil {
			return err
		}
	}
	// The replacement is committed from here on: any coordination (retiring
	// sessions of the previous build) must happen in this window, after the
	// candidate was verified and before the running file is replaced.
	if beforeReplace != nil {
		if err := beforeReplace(); err != nil {
			return err
		}
	}

	// Fast path: atomic replace. On Unix this succeeds even if the target is
	// running; on Windows it succeeds only if the target isn't locked.
	if err := os.Rename(tmpPath, destPath); err == nil || runtime.GOOS != "windows" || info == nil {
		return err
	}

	// Slow path (Windows, target locked): move the running binary aside, then
	// rename the new one into place. Never remove a user's .old file.
	oldPath := tmpPath + ".old"
	if err := os.Rename(destPath, oldPath); err != nil {
		return fmt.Errorf("move running binary aside: %w", err)
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		return errors.Join(err, os.Rename(oldPath, destPath))
	}
	_ = os.Remove(oldPath) // best effort; may still be locked
	return nil
}

func sameExecutableContents(path string, data []byte) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, int64(len(data))+1))
	return err == nil && n == int64(len(data)) && bytes.Equal(h.Sum(nil), sha256Sum(data))
}

func sha256Sum(data []byte) []byte {
	h := sha256.Sum256(data)
	return h[:]
}

// latestGitHubTag resolves the newest release tag of a "owner/repo" by reading
// the redirect on /releases/latest — no API call, so it isn't subject to the
// anonymous REST rate limit. Cross-platform (pure HTTP).
func latestGitHubTag(repo string) (string, error) {
	client := &http.Client{
		Transport: httpClient.Transport,
		Timeout:   15 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse // capture the 3xx instead of following it
		},
	}
	resp, err := client.Get(fmt.Sprintf("https://github.com/%s/releases/latest", repo))
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
	default:
		return "", fmt.Errorf("resolving release of %s: HTTP %d", repo, resp.StatusCode)
	}
	loc := strings.TrimPrefix(resp.Header.Get("Location"), "https://github.com")
	tag, ok := strings.CutPrefix(loc, "/"+repo+"/releases/tag/")
	if !ok || !releaseTag.MatchString(tag) {
		return "", fmt.Errorf("unexpected release URL for %s", repo)
	}
	return tag, nil
}

// expectedSHA256 finds the hash for asset in a "checksums.txt" body whose lines
// look like "<hex>  <filename>" (filename may be prefixed with '*').
func expectedSHA256(checksums []byte, asset string) string {
	var sum string
	for line := range strings.Lines(string(checksums)) {
		fields := strings.Fields(line)
		if len(fields) != 2 || !matchesInner(strings.TrimPrefix(fields[1], "*"), []string{asset}) {
			continue
		}
		if sum != "" {
			return "" // ambiguous manifest
		}
		sum = strings.ToLower(fields[0])
	}
	return sum
}

func matchesInner(name string, candidates []string) bool {
	if !fs.ValidPath(strings.TrimPrefix(name, "./")) || strings.Contains(name, `\`) {
		return false
	}
	base := filepath.Base(name)
	for _, c := range candidates {
		if base == c {
			return true
		}
	}
	return false
}

func extractBinaryFromZip(data []byte, innerNames []string) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("open zip: %w", err)
	}
	for _, f := range zr.File {
		if !f.Mode().IsRegular() || !matchesInner(f.Name, innerNames) {
			continue
		}
		if f.UncompressedSize64 == 0 || f.UncompressedSize64 > maxBinaryBytes {
			return nil, fmt.Errorf("invalid zip executable size: %d", f.UncompressedSize64)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		binary, readErr := readBounded(rc, maxBinaryBytes)
		if closeErr := rc.Close(); closeErr != nil {
			if readErr != nil {
				return nil, errors.Join(readErr, fmt.Errorf("close zip entry %s: %w", f.Name, closeErr))
			}
			return nil, fmt.Errorf("close zip entry %s: %w", f.Name, closeErr)
		}
		return binary, readErr
	}
	return nil, fmt.Errorf("binary %v not found in zip archive", innerNames)
}

func extractBinaryFromTarGz(data []byte, innerNames []string) (binary []byte, retErr error) {
	gzr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("open gzip: %w", err)
	}
	defer func() {
		if closeErr := gzr.Close(); closeErr != nil {
			retErr = errors.Join(retErr, fmt.Errorf("close gzip reader: %w", closeErr))
		}
	}()

	expanded := &io.LimitedReader{R: gzr, N: maxBinaryBytes + 1}
	tr := tar.NewReader(expanded)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read tar: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg || !matchesInner(hdr.Name, innerNames) {
			continue
		}
		if hdr.Size <= 0 || hdr.Size > maxBinaryBytes {
			return nil, fmt.Errorf("invalid tar executable size: %d", hdr.Size)
		}
		binary, err := readBounded(tr, maxBinaryBytes)
		if err != nil {
			return nil, err
		}
		// gzip checks its trailer only when read to EOF.
		if _, err := io.Copy(io.Discard, expanded); err != nil {
			return nil, fmt.Errorf("verify gzip: %w", err)
		}
		if expanded.N == 0 {
			return nil, fmt.Errorf("expanded tar exceeds %d bytes", maxBinaryBytes)
		}
		return binary, nil
	}
	return nil, fmt.Errorf("binary %v not found in tar.gz archive", innerNames)
}
