//go:build !windows

package install

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// listProcessesByExecutable returns the processes whose executable resolves
// to exactly exePath. A process running a replaced file still reports the
// managed path with a " (deleted)" marker; it is matched so a stale session
// is never left behind. Processes this account cannot inspect are skipped.
func listProcessesByExecutable(exePath string) []*os.Process {
	if _, err := os.Stat("/proc/self/exe"); err == nil {
		return listProcessesViaProc(exePath)
	}
	return listProcessesViaPS(exePath)
}

// listProcessesViaProc covers Linux and the other /proc platforms.
func listProcessesViaProc(exePath string) []*os.Process {
	target := canonicalExePath(exePath)
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	var out []*os.Process
	for _, entry := range entries {
		if !isPIDName(entry.Name()) {
			continue
		}
		link, linkErr := os.Readlink("/proc/" + entry.Name() + "/exe")
		if linkErr != nil {
			continue
		}
		if canonicalExePath(strings.TrimSuffix(link, " (deleted)")) != target {
			continue
		}
		pid, convErr := strconv.Atoi(entry.Name())
		if convErr != nil {
			continue
		}
		if p, procErr := os.FindProcess(pid); procErr == nil {
			out = append(out, p)
		}
	}
	return out
}

// listProcessesViaPS covers macOS and the BSDs, where /proc does not exist.
// comm is the executable path; -ww keeps long paths untruncated.
func listProcessesViaPS(exePath string) []*os.Process {
	out, err := exec.Command("ps", "-axww", "-o", "pid=,comm=").Output()
	if err != nil {
		return nil
	}
	target := canonicalExePath(exePath)
	var processes []*os.Process
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		sep := strings.IndexAny(line, " \t")
		if sep < 0 {
			continue
		}
		pid, convErr := strconv.Atoi(strings.TrimSpace(line[:sep]))
		if convErr != nil || pid <= 0 {
			continue
		}
		comm := strings.TrimSpace(line[sep+1:])
		if canonicalExePath(strings.TrimSuffix(comm, " (deleted)")) != target {
			continue
		}
		if p, procErr := os.FindProcess(pid); procErr == nil {
			processes = append(processes, p)
		}
	}
	return processes
}

func isPIDName(name string) bool {
	if name == "" {
		return false
	}
	for _, r := range name {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// canonicalExePath resolves symlinked parents so a /proc or ps path compares
// equal to the configured path (macOS reports /private/tmp for /tmp/...); a
// path that no longer resolves (the file was just replaced) falls back to its
// cleaned form.
func canonicalExePath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(path)
}

func signalProcess(p *os.Process) { _ = p.Signal(syscall.SIGTERM) }

func processAlive(p *os.Process) bool {
	return p != nil && p.Signal(syscall.Signal(0)) == nil
}
