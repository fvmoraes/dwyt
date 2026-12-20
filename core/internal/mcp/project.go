package mcp

import (
	"net/http"
	"os"
	"strings"
	"time"
)

// Project identity propagation (multi-project isolation).
//
// A DWYT MCP instance is launched by the harness inside a specific project's
// directory. It binds that project once at startup and sends it on EVERY daemon
// request (X-Dwyt-Project), so the daemon routes the operation to this project's
// vault/index/telemetry — never to the project currently selected in the UI.
// Without this, all sessions share the daemon's single UI-mutable active project
// and contaminate each other's memory.
//
// DWYT_PROJECT_PATH overrides the bound path (explicit binding); otherwise the
// process working directory is used. The daemon validates the identity and
// rejects an unknown/invalid project for the affected operation only (fail-open),
// never falling back to a different project.

// ProjectHeader is the request header carrying the bound project path.
const ProjectHeader = "X-Dwyt-Project"

var projectIdentity = resolveProjectIdentity()

func resolveProjectIdentity() string {
	if p := strings.TrimSpace(os.Getenv("DWYT_PROJECT_PATH")); p != "" {
		return p
	}
	if wd, err := os.Getwd(); err == nil {
		return wd
	}
	return ""
}

// SetProjectIdentity overrides the bound project path. Entry points and tests use
// it; an empty value clears the binding (requests then carry no project header and
// the daemon keeps its legacy viewing-project behavior).
func SetProjectIdentity(path string) {
	projectIdentity = strings.TrimSpace(path)
}

// ProjectIdentity reports the bound project path (empty when unbound).
func ProjectIdentity() string { return projectIdentity }

// projectHeaderTransport injects the bound project on outbound daemon requests
// that do not already carry an explicit project header.
type projectHeaderTransport struct{ base http.RoundTripper }

func (t projectHeaderTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if projectIdentity != "" && r.Header.Get(ProjectHeader) == "" {
		r = r.Clone(r.Context())
		r.Header.Set(ProjectHeader, projectIdentity)
	}
	return t.base.RoundTrip(r)
}

// projectHTTPClient returns the daemon client used by the MCP tools, with the
// project header injected on every request.
func projectHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout:   timeout,
		Transport: projectHeaderTransport{base: http.DefaultTransport},
	}
}
