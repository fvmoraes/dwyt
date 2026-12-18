package memory

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Bootstrap (A.14): synthesize the initial project knowledge from local,
// deterministic signals. The dwyt_codebase MCP remains the structural
// intelligence source — bootstrap consumes its *conclusions* (architecture
// JSON, when available) plus conventional build-file parsing. It never copies
// source files into the vault and never re-indexes code.
type BootstrapInput struct {
	// Architecture is the dwyt_codebase get_architecture payload (optional).
	Architecture json.RawMessage
	// ProjectRoot is the on-disk project path for conventional file reads.
	ProjectRoot string
}

// Bootstrap generates (or refreshes) the 00-project knowledge notes. It is
// idempotent: an unchanged project produces unchanged notes.
func (e *Engine) Bootstrap(ctx context.Context, projectID string, in BootstrapInput) (int, error) {
	created := 0
	if strings.TrimSpace(in.ProjectRoot) != "" {
		if n, err := e.bootstrapBuild(ctx, projectID, in.ProjectRoot); err == nil {
			created += n
		}
	}
	if len(in.Architecture) > 0 {
		if n, err := e.bootstrapArchitecture(ctx, projectID, in.Architecture); err == nil {
			created += n
		}
	}
	return created, nil
}

// bootstrapBuild reads conventional build/test files (package.json, Makefile,
// go.mod) and writes a compact procedure note. Deterministic and bounded.
var (
	reMakeTarget = regexp.MustCompile(`(?m)^([a-z][a-z0-9_-]{2,24}):(?:[^\n]*)$`)
)

func (e *Engine) bootstrapBuild(ctx context.Context, projectID, root string) (int, error) {
	select {
	case <-ctx.Done():
		return 0, ctx.Err()
	default:
	}
	var lines []string
	if data, err := os.ReadFile(filepath.Join(root, "package.json")); err == nil {
		var pkg struct {
			Scripts map[string]string `json:"scripts"`
		}
		if json.Unmarshal(data, &pkg) == nil && len(pkg.Scripts) > 0 {
			names := make([]string, 0, len(pkg.Scripts))
			for name := range pkg.Scripts {
				names = append(names, name)
			}
			sortStrings(names)
			if len(names) > 6 {
				names = names[:6]
			}
			for _, name := range names {
				lines = append(lines, "- `npm run "+name+"` — "+pkg.Scripts[name])
			}
		}
	}
	if data, err := os.ReadFile(filepath.Join(root, "go.mod")); err == nil && len(lines) == 0 {
		lines = append(lines, "- Go module project (`go build ./...`, `go test ./...`)")
		_ = data
	}
	if data, err := os.ReadFile(filepath.Join(root, "Makefile")); err == nil {
		for _, m := range reMakeTarget.FindAllStringSubmatch(string(data), 8) {
			lines = append(lines, "- `make "+m[1]+"`")
		}
	}
	if len(lines) == 0 {
		return 0, nil
	}
	body := strings.Join([]string{
		"---",
		"category: " + CatProcedure,
		"epistemic: " + ClassFact,
		"origin: bootstrap",
		"scope: " + ScopeProject,
		"state: " + StateActive,
		"---",
		"",
		"# Build and test commands",
		"",
		strings.Join(lines, "\n"),
		"",
		"> Synthesized from conventional build files; refreshes when they change.",
	}, "\n")
	return e.putBootstrapNote(projectID, "00-project/build-and-test.md", body)
}

// bootstrapArchitecture distills the codebase architecture payload into one
// compact note. Only synthesized conclusions are stored.
func (e *Engine) bootstrapArchitecture(ctx context.Context, projectID string, arch json.RawMessage) (int, error) {
	var payload struct {
		Languages   []string `json:"languages"`
		Packages    []string `json:"packages"`
		EntryPoints []string `json:"entry_points"`
	}
	if err := json.Unmarshal(arch, &payload); err != nil {
		return 0, nil // unknown shape: nothing synthesized, no error to the caller
	}
	var lines []string
	if len(payload.Languages) > 0 {
		lines = append(lines, "- Languages: "+strings.Join(payload.Languages, ", "))
	}
	if len(payload.Packages) > 0 {
		if len(payload.Packages) > 12 {
			payload.Packages = payload.Packages[:12]
		}
		lines = append(lines, "- Packages: "+strings.Join(payload.Packages, ", "))
	}
	if len(payload.EntryPoints) > 0 {
		if len(payload.EntryPoints) > 6 {
			payload.EntryPoints = payload.EntryPoints[:6]
		}
		lines = append(lines, "- Entry points: "+strings.Join(payload.EntryPoints, ", "))
	}
	if len(lines) == 0 {
		return 0, nil
	}
	body := strings.Join([]string{
		"---",
		"category: " + CatNote,
		"epistemic: " + ClassFact,
		"origin: bootstrap",
		"scope: " + ScopeProject,
		"state: " + StateActive,
		"---",
		"",
		"# Architecture summary (from dwyt_codebase)",
		"",
		strings.Join(lines, "\n"),
		"",
	}, "\n")
	return e.putBootstrapNote(projectID, "00-project/architecture-summary.md", body)
}

// putBootstrapNote writes the note only when its content changed (idempotent).
func (e *Engine) putBootstrapNote(projectID, relPath, body string) (int, error) {
	if prev, _ := e.readNote(projectID, relPath); prev == body {
		return 0, nil
	}
	if err := e.writeNote(projectID, relPath, body); err != nil {
		return 0, err
	}
	now := time.Now().Unix()
	f := NoteFile{Path: relPath, Title: firstHeading(body), MTime: now, Size: int64(len(body))}
	id := MemoryID(projectID, relPath)
	if err := e.indexNote(projectID, id, f, body); err != nil {
		return 0, err
	}
	_ = e.store.Record("bootstrap", id, relPath)
	return 1, nil
}

func sortStrings(v []string) {
	for i := 1; i < len(v); i++ {
		for j := i; j > 0 && v[j] < v[j-1]; j-- {
			v[j], v[j-1] = v[j-1], v[j]
		}
	}
}
