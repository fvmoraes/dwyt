package memory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// VaultIO reads and writes the Markdown notes that back the index. The vault
// is the source of truth: captures append new notes, sync never overwrites
// user content, and every index table can be rebuilt from these files.
type VaultIO struct {
	dirFor func(projectID string) (string, bool)
}

func NewVaultIO(dirFor func(projectID string) (string, bool)) *VaultIO {
	return &VaultIO{dirFor: dirFor}
}

// Write creates or replaces one note inside the vault. Path is vault-relative
// and validated to stay inside the vault root.
func (v *VaultIO) Write(projectID, relPath, body string) error {
	dir, ok := v.dirFor(projectID)
	if !ok || dir == "" {
		return fmt.Errorf("memory: vault not available for project")
	}
	clean := filepath.Clean(relPath)
	if !filepath.IsLocal(clean) {
		return fmt.Errorf("memory: path escapes vault: %s", relPath)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.MkdirAll(filepath.Dir(clean), 0700); err != nil {
		return err
	}
	return root.WriteFile(clean, []byte(body), 0600)
}

// Read returns the note body (empty when missing).
func (v *VaultIO) Read(projectID, relPath string) (string, error) {
	dir, ok := v.dirFor(projectID)
	if !ok || dir == "" {
		return "", nil
	}
	clean := filepath.Clean(relPath)
	if !filepath.IsLocal(clean) {
		return "", fmt.Errorf("memory: path escapes vault: %s", relPath)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	data, err := root.ReadFile(clean)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// Walk lists every Markdown note of the vault with its metadata. Hidden and
// .obsidian directories are skipped — user configuration never becomes memory.
type NoteFile struct {
	Path  string
	Title string
	MTime int64
	Size  int64
}

func (v *VaultIO) Walk(projectID string) ([]NoteFile, error) {
	dir, ok := v.dirFor(projectID)
	if !ok || dir == "" {
		return nil, nil
	}
	var out []NoteFile
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil // unreadable entries are skipped, not fatal
		}
		if info.IsDir() {
			name := info.Name()
			if name == ".obsidian" || strings.HasPrefix(name, ".") {
				if path != dir {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !strings.EqualFold(filepath.Ext(path), ".md") {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return nil
		}
		out = append(out, NoteFile{
			Path:  filepath.ToSlash(rel),
			Title: strings.TrimSuffix(info.Name(), ".md"),
			MTime: info.ModTime().Unix(),
			Size:  info.Size(),
		})
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, err
}

// MemoryID derives the stable index id for a vault note.
func MemoryID(projectID, relPath string) string {
	sum := sha256hex(projectID + "\x00" + relPath)
	return sum[:24]
}

// DedupeKey is the exact-content duplicate key (A.09).
func DedupeKey(normalizedText string) string {
	sum := sha256hex(normalizedText)
	return sum[:32]
}

func sha256hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// ── Sync (A.04): incremental index update from the vault ────────────────────

// SyncStats reports what the incremental pass did.
type SyncStats struct {
	Scanned    int   `json:"scanned"`
	Updated    int   `json:"updated"`
	Added      int   `json:"added"`
	Removed    int   `json:"removed"`
	ManualEdit int   `json:"manual_edit"` // user-side changes absorbed into the index
	DurationMs int64 `json:"duration_ms"`
}

// Sync walks the vault and reconciles the index with the files: new notes are
// added, changed notes are re-meta'd (version history preserved), removed
// notes leave the index. User-authored content is never rewritten — the index
// follows the files, not the other way around.
func (e *Engine) Sync(ctx context.Context, projectID string) (*SyncStats, error) {
	start := time.Now()
	stats := &SyncStats{}
	if e.vault == nil {
		return stats, nil
	}
	files, err := e.vault.Walk(projectID)
	if err != nil {
		return stats, err
	}
	stats.Scanned = len(files)

	seen := map[string]bool{}
	for _, f := range files {
		if ctx.Err() != nil {
			break
		}
		seen[f.Path] = true
		id := MemoryID(projectID, f.Path)
		existing, err := e.store.ByPath(projectID, f.Path)
		if err == nil && existing != nil && existing.Hash != "" {
			body, _ := e.vault.Read(projectID, f.Path)
			h := sha256hex(body)
			if h == existing.Hash && existing.MTime == f.MTime {
				continue // unchanged
			}
			// Manual edit (or capture rewrite): absorb into the index without
			// touching the file. Version history keeps the previous body.
			stats.Updated++
			if bodyChanged(existing, body, h) {
				stats.ManualEdit++
			}
			e.reindexNote(projectID, id, f, body, existing)
			continue
		}
		body, _ := e.vault.Read(projectID, f.Path)
		stats.Added++
		e.indexNote(projectID, id, f, body)
	}

	// Notes removed from the vault leave the index (Markdown is truth).
	var gone []string
	rows, err := e.store.db.Query(`SELECT id, path FROM memory_meta WHERE project_id = ?`, projectID)
	if err == nil {
		for rows.Next() {
			var id, p string
			if rows.Scan(&id, &p) == nil && !seen[p] {
				gone = append(gone, id)
			}
		}
		_ = rows.Close()
	}
	for _, id := range gone {
		if err := e.store.Delete(id); err == nil {
			stats.Removed++
		}
	}
	stats.DurationMs = time.Since(start).Milliseconds()
	if stats.Updated+stats.Added+stats.Removed > 0 {
		_ = e.store.Record("sync", projectID,
			fmt.Sprintf("added=%d updated=%d removed=%d", stats.Added, stats.Updated, stats.Removed))
	}
	return stats, nil
}

func bodyChanged(existing *Memory, body, newHash string) bool {
	return existing.Hash != "" && existing.Hash != newHash
}

// indexNote classifies an existing (often user-written) note and inserts it
// into the index. Frontmatter wins when present; classification is fallback.
func (e *Engine) indexNote(projectID, id string, f NoteFile, body string) error {
	meta := parseFrontmatter(body)
	title := f.Title
	if t := meta["title"]; t != "" {
		title = t
	} else if h := firstHeading(body); h != "" {
		title = h
	}
	category := meta["category"]
	epistemic := meta["epistemic"]
	if category == "" {
		category, epistemic = classifyArea(f.Path, body)
	}
	scope := meta["scope"]
	switch scope {
	case ScopeSession, ScopeProject, ScopePersonal, ScopeGlobal:
	default:
		scope = ScopeProject
	}
	state := meta["state"]
	switch state {
	case StateActive, StateDormant, StateArchived, StateSuperseded, StateConflicting:
	default:
		state = StateActive
	}
	if meta["session"] == "true" || category == CatSession || strings.HasPrefix(f.Path, "90-sessions/") {
		category, scope = CatSession, ScopeSession
	}
	ents := ExtractEntities(body, 12)
	m := &Memory{
		ID:         id,
		ProjectID:  projectID,
		Path:       f.Path,
		Title:      title,
		Category:   category,
		Epistemic:  epistemic,
		Origin:     "vault",
		Scope:      scope,
		State:      state,
		Hash:       sha256hex(body),
		MTime:      f.MTime,
		Size:       f.Size,
		Words:      countWords(body),
		CreatedAt:  f.MTime,
		UpdatedAt:  f.MTime,
		Entities:   ents,
		Provenance: map[string]string{"origin_area": areaOf(f.Path)},
	}
	if e.semantic && epistemic != "" || e.semantic {
		m.Vector = e.embedder.Embed(Normalize(title + "\n" + stripFrontmatter(body)))
		m.ModelVersion = ModelVersion
	}
	if err := e.store.UpsertMeta(m, body); err != nil {
		return err
	}
	return e.syncEdges(m, body)
}

// reindexNote refreshes metadata for a changed note while preserving the
// lifecycle fields the user may have set manually.
func (e *Engine) reindexNote(projectID, id string, f NoteFile, body string, prev *Memory) error {
	if err := e.indexNote(projectID, id, f, body); err != nil {
		return err
	}
	// Preserve lifecycle fields that only exist server-side.
	_, err := e.store.db.Exec(
		`UPDATE memory_meta SET created_at = ?, retrieved_at = ?, use_count = ?, relevance = ?,
		 confidence = ?, agent = ?, session = ? WHERE id = ?`,
		prev.CreatedAt, prev.RetrievedAt, prev.UseCount, prev.Relevance,
		prev.Confidence, prev.Agent, prev.Session, id)
	return err
}

// syncEdges extracts wikilinks and tags from the body into the edge table.
func (e *Engine) syncEdges(m *Memory, body string) error {
	tx, err := e.store.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM memory_edges WHERE src = ? AND kind IN ('wikilink','tag')`, m.ID); err != nil {
		return err
	}
	for _, match := range reWikilink.FindAllStringSubmatch(body, 32) {
		target := strings.TrimSpace(match[1])
		if target == "" {
			continue
		}
		if _, err := tx.Exec(`INSERT OR IGNORE INTO memory_edges (src, dst, kind) VALUES (?,?,?)`,
			m.ID, e.resolveLink(m, target), "wikilink"); err != nil {
			return err
		}
	}
	for _, tag := range extractTags(body) {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO memory_edges (src, dst, kind) VALUES (?,?,?)`,
			m.ID, "tag:"+strings.ToLower(tag), "tag"); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// resolveLink maps a wikilink target onto a memory id when the target is a
// known note path/title in the same project; unresolved links keep their
// literal target so lint can flag them.
func (e *Engine) resolveLink(m *Memory, target string) string {
	target = strings.TrimSuffix(target, ".md")
	if mem, err := e.store.ByPath(m.ProjectID, target+".md"); err == nil && mem != nil {
		return mem.ID
	}
	rows, err := e.store.db.Query(
		`SELECT id FROM memory_meta WHERE project_id = ? AND (title = ? OR path = ?) LIMIT 1`,
		m.ProjectID, target, target)
	if err == nil {
		defer func() { _ = rows.Close() }()
		var id string
		if rows.Next() && rows.Scan(&id) == nil {
			return id
		}
	}
	return "unresolved:" + target
}

func extractTags(body string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range reTag.FindAllStringSubmatch(body, 32) {
		t := strings.TrimPrefix(m[0], "#")
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	return out
}

// classifyArea maps the canonical vault areas onto categories when no
// frontmatter says otherwise (A.07 classification coherence with the vault).
func classifyArea(path, body string) (string, string) {
	area := areaOf(path)
	switch area {
	case "20-decisions":
		return CatDecision, ClassDecision
	case "30-conventions", "conventions":
		return CatPreference, ClassPreference
	case "40-procedures", "procedures":
		return CatProcedure, ClassFact
	case "90-sessions":
		return CatSession, ClassTemporary
	case "50-knowledge", "knowledge":
		return CatNote, ClassFact
	default:
		category, epistemic := Classify(body)
		if category == CatNote && epistemic == ClassFact {
			return CatNote, ClassFact
		}
		return category, epistemic
	}
}

func areaOf(path string) string {
	i := strings.IndexByte(path, '/')
	if i <= 0 {
		return ""
	}
	return path[:i]
}

// parseFrontmatter reads a simple key: value frontmatter block. Only a small
// allowlist of keys is interpreted; unknown user fields are ignored (never
// rewritten).
func parseFrontmatter(body string) map[string]string {
	out := map[string]string{}
	block := frontmatterBlock(body)
	for _, line := range strings.Split(block, "\n") {
		i := strings.IndexByte(line, ':')
		if i <= 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(line[:i]))
		val := strings.Trim(strings.TrimSpace(line[i+1:]), `"'`)
		switch key {
		case "title", "category", "epistemic", "state", "scope", "session", "agent", "origin":
			out[key] = val
		}
	}
	return out
}

func frontmatterBlock(body string) string {
	if !strings.HasPrefix(body, "---\n") && !strings.HasPrefix(body, "---\r\n") {
		return ""
	}
	rest := body[4:]
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return ""
	}
	return rest[:end]
}

func stripFrontmatter(body string) string {
	if strings.HasPrefix(body, "---\n") {
		if end := strings.Index(body[4:], "\n---"); end >= 0 {
			return strings.TrimSpace(body[4+end+4:])
		}
	}
	return body
}

func firstHeading(body string) string {
	for _, line := range strings.Split(stripFrontmatter(body), "\n") {
		if strings.HasPrefix(line, "# ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "# "))
		}
	}
	return ""
}

// ── Text helpers (normalization, trigrams, token budget) ────────────────────

// Normalize lowercases, strips punctuation/diacritics-adjacent noise and
// collapses whitespace, producing the canonical comparison form.
func Normalize(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	lastSpace := true
	for _, r := range strings.ToLower(text) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			lastSpace = false
		case r == ' ' || r == '\n' || r == '\t':
			if !lastSpace {
				b.WriteByte(' ')
				lastSpace = true
			}
		default:
			if !lastSpace {
				b.WriteByte(' ')
				lastSpace = true
			}
		}
	}
	return strings.TrimSpace(b.String())
}

// Trigrams returns the character-trigram set of normalized text (A.09).
func Trigrams(normalized string) map[string]struct{} {
	out := map[string]struct{}{}
	padded := "  " + normalized + "  "
	for i := 0; i+3 <= len(padded); i++ {
		out[padded[i:i+3]] = struct{}{}
	}
	return out
}

// Jaccard is the set similarity used for near-duplicate detection.
func Jaccard(a, b map[string]struct{}) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for k := range a {
		if _, ok := b[k]; ok {
			inter++
		}
	}
	union := len(a) + len(b) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

func countWords(s string) int {
	n := 0
	inWord := false
	for _, r := range s {
		if r == ' ' || r == '\n' || r == '\t' {
			inWord = false
		} else if !inWord {
			inWord = true
			n++
		}
	}
	return n
}

func firstWords(s string, n int) string {
	fields := strings.Fields(s)
	if len(fields) <= n {
		return s
	}
	return strings.Join(fields[:n], " ") + " …"
}

// ftsQuery turns free text into an FTS5 OR query; quoted phrases stay intact.
func ftsQuery(q string) string {
	q = strings.TrimSpace(q)
	if q == "" {
		return ""
	}
	if strings.ContainsAny(q, `"*`) {
		return q // user already speaks FTS
	}
	words := strings.Fields(Normalize(q))
	for i, w := range words {
		words[i] = `"` + w + `"` + `*`
	}
	return strings.Join(words, " OR ")
}

func stateSelectable(state string) bool {
	return state == StateActive || state == StateDormant
}

func mergeKinds(a, b []string) []string {
	seen := map[string]bool{}
	for _, k := range append(a, b...) {
		seen[k] = true
	}
	out := make([]string, 0, len(seen))
	for _, k := range a {
		if seen[k] {
			out = append(out, k)
			delete(seen, k)
		}
	}
	for _, k := range b {
		if seen[k] {
			out = append(out, k)
		}
	}
	return out
}

func containsID(list []scored, id string) bool {
	for _, s := range list {
		if s.id == id {
			return true
		}
	}
	return false
}

func fusedIDs(fused []scored) []string {
	out := make([]string, len(fused))
	for i, s := range fused {
		out[i] = s.id
	}
	return out
}

func sortScored(s []scored) {
	sort.Slice(s, func(i, j int) bool { return s[i].score > s[j].score })
}

func titleFor(category, text string) string {
	words := strings.Fields(strings.TrimSpace(text))
	max := 8
	if len(words) > max {
		words = words[:max]
	}
	t := strings.Join(words, " ")
	if t == "" {
		t = category
	}
	return t
}

// captureBody renders the Markdown note for an automatic capture: structured,
// sanitized, with provenance frontmatter. This is new content, not user text.
func captureBody(m *Memory, text string, secrets []string) string {
	var b strings.Builder
	b.WriteString("---\n")
	fmt.Fprintf(&b, "category: %s\n", m.Category)
	fmt.Fprintf(&b, "epistemic: %s\n", m.Epistemic)
	fmt.Fprintf(&b, "origin: %s\n", m.Origin)
	fmt.Fprintf(&b, "agent: %s\n", m.Agent)
	fmt.Fprintf(&b, "session: %s\n", m.Session)
	fmt.Fprintf(&b, "scope: %s\n", m.Scope)
	fmt.Fprintf(&b, "state: %s\n", StateActive)
	fmt.Fprintf(&b, "confidence: %s\n", m.Confidence)
	b.WriteString("---\n\n")
	b.WriteString("# " + m.Title + "\n\n")
	b.WriteString(text + "\n")
	if len(secrets) > 0 {
		b.WriteString("\n> " + fmt.Sprintf("sanitized: %d secret pattern(s) redacted (%s)\n",
			len(secrets), strings.Join(secrets, ", ")))
	}
	return b.String()
}
