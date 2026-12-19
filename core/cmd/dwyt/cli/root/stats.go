package root

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/fvmoraes/dwyt/internal/db"
	"github.com/fvmoraes/dwyt/internal/log"
	"github.com/fvmoraes/dwyt/internal/telemetry"
)

// statsCmd hosts the usage-statistics surface. Statistics are the saved /
// spent token numbers the dashboard shows; resetting them never touches
// project identity, index metadata or Obsidian vaults.
var statsCmd = &cobra.Command{
	Use:   "stats",
	Short: "Usage statistics operations",
}

// statsResetCmd wipes usage statistics. Without --project it resets every
// project (the global reset); with --project only that project's ledgers are
// cleared. It writes straight to ~/.dwyt/dwyt.db (WAL + busy timeout), so it
// works whether the dashboard daemon is running or not.
var statsResetCmd = &cobra.Command{
	Use:   "reset",
	Short: "Reset usage statistics (all projects, or one with --project)",
	Long: "Clears DWYT's usage statistics: tool metric events, MCP usage, " +
		"Headroom savings, observed LLM request events and task outcomes. " +
		"Projects, indexes and Obsidian vaults are preserved. Without --project " +
		"the reset is global (every project); pass a path to scope it.",
	RunE: func(cmd *cobra.Command, args []string) error {
		projectPath, _ := cmd.Flags().GetString("project")
		dbPath := filepath.Join(DwytHome, "dwyt.db")
		if _, err := os.Stat(dbPath); err != nil {
			return fmt.Errorf("database not found at %s (nothing to reset)", dbPath)
		}
		store, err := db.New(dbPath)
		if err != nil {
			return err
		}
		defer store.Close()

		var (
			projectID string
			scope     = "all projects"
		)
		if projectPath != "" {
			projectID = db.HashPath(projectPath)
			scope = projectPath
		}

		deleted, err := store.ResetAllMetrics()
		if err != nil {
			return err
		}
		if projectID != "" {
			deleted, err = store.ResetProjectMetrics(projectID)
			if err != nil {
				return err
			}
		}
		telemetryStore, err := telemetry.New(store.DB())
		if err != nil {
			return err
		}
		telemetryDeleted, err := telemetryStore.Reset(projectID)
		if err != nil {
			return err
		}

		fmt.Printf("  ✓ Statistics reset (%s)\n", scope)
		for table, n := range deleted {
			fmt.Printf("    %-18s %d row(s) removed\n", table, n)
		}
		for table, n := range telemetryDeleted {
			fmt.Printf("    %-18s %d row(s) removed\n", table, n)
		}
		logStatsReset(scope, deleted, telemetryDeleted)
		return nil
	},
}

// logStatsReset records the reset in the DWYT log. The per-table counts are
// JSON-encoded once; a zero-row reset still logs, so "nothing happened" and
// "it was not run" stay distinguishable.
func logStatsReset(scope string, deleted, telemetryDeleted map[string]int64) {
	payload, _ := json.Marshal(map[string]any{
		"scope":     scope,
		"deleted":   deleted,
		"telemetry": telemetryDeleted,
	})
	log.Info("stats reset", log.Fields{"payload": string(payload)})
}

func init() {
	statsResetCmd.Flags().String("project", "", "reset only this project's statistics (path)")
	statsCmd.AddCommand(statsResetCmd)
	Cmd.AddCommand(statsCmd)
}
