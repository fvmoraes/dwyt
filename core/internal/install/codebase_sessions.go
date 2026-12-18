package install

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"time"
)

// RetireCodebaseSessions terminates the processes whose executable is exactly
// the DWYT-managed codebase binary, so replacing that binary cannot leave
// sessions running from a deleted file. The codebase-memory-mcp coordination
// model requires one exact build across all active processes: a replaced
// binary cannot join a daemon from the previous build, and a daemon whose
// file was replaced reports every later call as unverifiable.
//
// This runs only when the binary is actually about to change, and only
// signals an exact executable-path match — never a name match.
func RetireCodebaseSessions(binPath string) error {
	procs := listProcessesByExecutable(binPath)
	self := os.Getpid()
	var retiring []*os.Process
	for _, p := range procs {
		if p == nil || p.Pid == self {
			continue
		}
		signalProcess(p)
		retiring = append(retiring, p)
	}
	if len(retiring) == 0 {
		return nil
	}
	fmt.Printf("  → codebase: encerrando %d processo(s) da build anterior para atualizar o binário…\n", len(retiring))

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var remaining []*os.Process
		for _, p := range retiring {
			if processAlive(p) {
				remaining = append(remaining, p)
			}
		}
		if len(remaining) == 0 {
			retiring = nil
			break
		}
		retiring = remaining
		time.Sleep(200 * time.Millisecond)
	}
	for _, p := range retiring {
		_ = p.Kill()
	}

	// Ask any coordinating daemon to retire as well. At this point the old
	// binary is still the one on disk, so its identity verification works.
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, binPath, "daemon", "stop").Run()
	return nil
}
