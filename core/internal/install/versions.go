package install

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
)

// Central dependency version management.
//
// Every external tool DWYT installs is declared here once. Versions are
// resolved in this order:
//
//  1. An explicit user pin (DWYT_<TOOL>_VERSION) — reproducible installs and
//     controlled upgrades/rollbacks.
//  2. The latest stable release discovered from the official upstream source
//     (GitHub releases redirect for binaries, PyPI JSON for headroom-ai).
//  3. A known-good fallback pin when the upstream source is unavailable.
//
// Discovery never runs during normal daemon startup: it happens on install /
// update flows only, so a slow or offline upstream cannot delay startup or
// trigger disruptive automatic upgrades.

// ToolSpec declares one managed dependency and its official release source.
type ToolSpec struct {
	Name    string
	Source  string // "github" | "pypi"
	Repo    string // GitHub "owner/repo" (Source == "github")
	Package string // PyPI distribution name (Source == "pypi")
	// KnownGood is the fallback pin used when upstream discovery fails. It
	// is a release DWYT validated against, not a permanent ceiling.
	KnownGood string
}

// HeadroomKnownGood is the headroom-ai release this DWYT version was
// validated against (provider-agnostic transport, ChatGPT OAuth routing,
// OpenCode plugin API).
const HeadroomKnownGood = "0.46.0"

// ToolRegistry is the single declaration of managed dependencies.
var ToolRegistry = map[string]ToolSpec{
	"headroom": {Name: "headroom", Source: "pypi", Package: "headroom-ai", KnownGood: HeadroomKnownGood},
	"rtk":      {Name: "rtk", Source: "github", Repo: "rtk-ai/rtk"},
	"cbmcp":    {Name: "cbmcp", Source: "github", Repo: cbmcpRepo},
}

// versionPinPattern accepts release versions only (digits, dots and common
// pre-release/build suffixes). It also keeps user-supplied pins from
// injecting extra pip arguments.
var versionPinPattern = regexp.MustCompile(`^\d+\.\d+\.\d+[0-9A-Za-z.\-+]*$`)

// ValidVersion reports whether s is a safe, well-formed version pin.
func ValidVersion(s string) bool {
	return versionPinPattern.MatchString(s)
}

// PinnedVersion returns the user's explicit pin for a tool, or "" when unset
// or malformed (a malformed pin is ignored, never passed to an installer).
func PinnedVersion(tool string) string {
	raw := strings.TrimSpace(os.Getenv("DWYT_" + strings.ToUpper(tool) + "_VERSION"))
	if raw == "" || !ValidVersion(raw) {
		return ""
	}
	return raw
}

// discoverHeadroomLatest is the discovery hook; tests replace it to avoid
// network access.
var discoverHeadroomLatest = func() (string, error) {
	return LatestPyPIVersion(ToolRegistry["headroom"].Package)
}

// ResolveHeadroomVersion picks the headroom-ai version to install: user pin,
// then latest stable on PyPI, then the validated known-good release. It never
// fails on an unavailable upstream — installation stays reproducible offline.
func ResolveHeadroomVersion() string {
	if pin := PinnedVersion("headroom"); pin != "" {
		return pin
	}
	if latest, err := discoverHeadroomLatest(); err == nil && ValidVersion(latest) {
		return latest
	}
	return ToolRegistry["headroom"].KnownGood
}

// resolveGitHubVersion applies the user pin before discovering the latest
// GitHub release tag. Discovery errors propagate so callers keep their
// existing fallback behavior (local binary copy for RTK, error for CBMCP).
func resolveGitHubVersion(spec ToolSpec) (string, error) {
	if pin := PinnedVersion(spec.Name); pin != "" {
		return pin, nil
	}
	return latestGitHubTag(spec.Repo)
}

// LatestPyPIVersion reads the current stable version of a distribution from
// the official PyPI JSON API. Yanked releases are rejected. The response is
// bounded and fetched over HTTPS from the allowlisted host.
func LatestPyPIVersion(pkg string) (string, error) {
	if pkg == "" || strings.ContainsAny(pkg, "/?#") {
		return "", fmt.Errorf("invalid PyPI package name %q", pkg)
	}
	body, err := fetchBytes("https://pypi.org/pypi/"+pkg+"/json", maxMetadataBytes)
	if err != nil {
		return "", fmt.Errorf("resolve latest %s: %w", pkg, err)
	}
	return parsePyPIVersion(pkg, body)
}

func parsePyPIVersion(pkg string, body []byte) (string, error) {
	var meta struct {
		Info struct {
			Version string `json:"version"`
			Yanked  bool   `json:"yanked"`
		} `json:"info"`
	}
	if err := json.Unmarshal(body, &meta); err != nil {
		return "", fmt.Errorf("parse PyPI metadata for %s: %w", pkg, err)
	}
	if meta.Info.Yanked {
		return "", fmt.Errorf("latest %s release is yanked", pkg)
	}
	if !ValidVersion(meta.Info.Version) {
		return "", fmt.Errorf("unexpected %s version %q", pkg, meta.Info.Version)
	}
	return meta.Info.Version, nil
}
