package root

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/fvmoraes/dwyt/internal/integrate"
	"github.com/fvmoraes/dwyt/internal/log"
	"github.com/fvmoraes/dwyt/internal/memory"
)

// memoryCmd hosts the Native Memory Engine CLI surface. The ingest subcommand
// is the hook entry point for every agent: it reads one event on stdin and
// writes it into the local spool (SQLite, WAL) — fast, offline-safe, and it
// never talks to the dashboard.
var memoryCmd = &cobra.Command{
	Use:   "memory",
	Short: "Native Memory Intelligence operations",
}

var memoryIngestCmd = &cobra.Command{
	Use:   "ingest",
	Short: "Ingest one agent hook event from stdin into the offline spool",
	Long: "Reads a single JSON event on stdin (the payload an agent hook forwards) and " +
		"queues it into DWYT's local spool for deterministic capture. Exits fast so " +
		"hooks never slow the agent down. Body limits and sanitization apply at " +
		"processing time, not here.",
	RunE: func(cmd *cobra.Command, args []string) error {
		raw, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), 256*1024))
		if err != nil {
			return fmt.Errorf("read stdin: %w", err)
		}
		ev := memory.CaptureEvent{
			Agent:   ingestAgentFlag,
			Session: ingestSessionFlag,
			Kind:    strings.ToLower(ingestKindFlag),
			At:      time.Now().Unix(),
		}
		if len(raw) > 0 {
			var payload map[string]any
			if err := json.Unmarshal(raw, &payload); err == nil {
				ev.Text = ingestTextFromHook(payload)
				if s, ok := payload["session_id"].(string); ok && ev.Session == "" {
					ev.Session = s
				}
				if s, ok := payload["hook_event_name"].(string); ok && ev.Kind == "" {
					ev.Kind = strings.ToLower(s)
				}
			} else {
				// Plain-text hooks are accepted too.
				ev.Text = string(raw)
			}
		}
		if strings.TrimSpace(ev.Text) == "" {
			return nil // nothing to capture; hooks must never fail loudly
		}
		if ev.Project == "" {
			cwd, _ := os.Getwd()
			ev.Project = cwd
		}
		if err := memoryIngestSpool(ev); err != nil {
			// Hook failures must not disturb the agent; the event is lost only
			// when even the local spool is unavailable.
			fmt.Fprintln(os.Stderr, "dwyt memory: spool unavailable:", err.Error())
			return nil
		}
		return nil
	},
}

var (
	ingestAgentFlag   string
	ingestSessionFlag string
	ingestKindFlag    string
)

// ingestTextFromHook extracts the bounded, useful part of a hook payload.
// Prompts and tool output bodies are intentionally NOT forwarded wholesale:
// the classifiers decide later what is knowledge, and full payloads would
// defeat that purpose.
func ingestTextFromHook(payload map[string]any) string {
	for _, key := range []string{"text", "content", "summary"} {
		if v, ok := payload[key].(string); ok && strings.TrimSpace(v) != "" {
			return truncateRunes(v, 800)
		}
	}
	// Compaction checkpoints: transcript path stays out; the goal hint travels
	// in custom fields when the client supports them.
	if v, ok := payload["goal"].(string); ok && v != "" {
		return v
	}
	if tool, ok := payload["tool_name"].(string); ok {
		if input, ok := payload["tool_input"].(map[string]any); ok {
			for _, key := range []string{"command", "description", "file_path"} {
				if v, ok := input[key].(string); ok && v != "" {
					return truncateRunes(tool+": "+v, 400)
				}
			}
		}
	}
	return ""
}

func truncateRunes(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + " …"
}

// memoryIngestSpool writes one event into the DWYT spool. It opens the same
// SQLite file the daemon uses (WAL + busy timeout allow the coexistence) and
// only touches the spool table.
func memoryIngestSpool(ev memory.CaptureEvent) error {
	dbPath := filepath.Join(DwytHome, "dwyt.db")
	if _, err := os.Stat(dbPath); err != nil {
		return fmt.Errorf("database not found at %s", dbPath)
	}
	db, err := sql.Open("sqlite", dbPath+"?_journal_mode=WAL&_busy_timeout=800")
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	store, err := memory.New(db)
	if err != nil {
		return err
	}
	_, err = store.EnqueueSpoolDirect(ev)
	return err
}

// removeMemoryHooksFromRegisteredProjects best-effort removes DWYT's hook
// entries from every registered project before the home is wiped. Failures
// are warnings: uninstall must always complete.
func removeMemoryHooksFromRegisteredProjects() {
	dbPath := filepath.Join(DwytHome, "dwyt.db")
	if _, err := os.Stat(dbPath); err != nil {
		return
	}
	db, err := sql.Open("sqlite", dbPath+"?_journal_mode=WAL&_busy_timeout=800")
	if err != nil {
		return
	}
	defer func() { _ = db.Close() }()
	memStore, err := memory.New(db)
	if err != nil {
		return
	}
	_ = memStore
	var projects []projectRow
	{
		rows, qErr := db.Query(`SELECT path FROM projects WHERE removed = 0`)
		if qErr != nil {
			return
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var path string
			if rows.Scan(&path) == nil && path != "" {
				projects = append(projects, projectRow{Path: path})
			}
		}
	}
	if err != nil {
		return
	}
	for _, p := range projects {
		if err := integrate.RemoveMemoryHooks(p.Path); err != nil {
			log.Warn("memory hook removal failed", log.Fields{"project": p.Path, "error": err.Error()})
		}
	}
}

var memorySpoolCmd = &cobra.Command{
	Use:   "spool",
	Short: "Show pending spool events",
	RunE: func(cmd *cobra.Command, args []string) error {
		dbPath := filepath.Join(DwytHome, "dwyt.db")
		db, err := sql.Open("sqlite", dbPath+"?_journal_mode=WAL&_busy_timeout=800")
		if err != nil {
			return err
		}
		defer func() { _ = db.Close() }()
		store, err := memory.New(db)
		if err != nil {
			return err
		}
		items, err := store.ListSpool()
		if err != nil {
			return err
		}
		if len(items) == 0 {
			fmt.Println("  spool vazio")
			return nil
		}
		for _, it := range items {
			fmt.Printf("  #%d tentativas=%d %s\n", it.ID, it.Attempts, it.LastError)
		}
		return nil
	},
}

func init() {
	memoryIngestCmd.Flags().StringVar(&ingestAgentFlag, "agent", "", "agent name (claude, codex, opencode, …)")
	memoryIngestCmd.Flags().StringVar(&ingestSessionFlag, "session", "", "session identifier from the agent")
	memoryIngestCmd.Flags().StringVar(&ingestKindFlag, "kind", "", "event kind (session_start, compaction, stop, …)")
	memoryCmd.AddCommand(memoryIngestCmd)
	memoryCmd.AddCommand(memorySpoolCmd)
}

type projectRow struct{ Path string }
