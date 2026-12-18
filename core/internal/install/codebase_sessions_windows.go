//go:build windows

package install

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// listProcessesByExecutable best-effort lists processes whose image path is
// exactly exePath, via PowerShell (no external dependencies beyond the OS).
func listProcessesByExecutable(exePath string) []*os.Process {
	quoted := "'" + strings.ReplaceAll(exePath, "'", "''") + "'"
	script := "Get-Process | Where-Object { $_.Path -eq " + quoted + " } | ForEach-Object { $_.Id }"
	out, err := exec.Command("powershell", "-NoProfile", "-Command", script).Output()
	if err != nil {
		return nil
	}
	var procs []*os.Process
	for _, field := range strings.Fields(string(out)) {
		pid, convErr := strconv.Atoi(field)
		if convErr != nil || pid <= 0 {
			continue
		}
		if p, pErr := os.FindProcess(pid); pErr == nil {
			procs = append(procs, p)
		}
	}
	return procs
}

// signalProcess forces termination: Windows offers no Unix-style graceful
// signal for arbitrary processes, and the managed binary is being replaced.
func signalProcess(p *os.Process) { _ = p.Kill() }

// processAlive cannot probe a non-child process on Windows without extra
// handles; after Kill the wait loop below simply completes.
func processAlive(p *os.Process) bool { return p != nil }
