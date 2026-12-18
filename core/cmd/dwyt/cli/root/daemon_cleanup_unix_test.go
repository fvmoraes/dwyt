//go:build !windows

package root

import (
	"bufio"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fvmoraes/dwyt/internal/procman"
	"github.com/fvmoraes/dwyt/internal/procutil"
)

// The daemon-cleanup fixtures are copies of this test binary running in a
// helper mode chosen by DWYT_DAEMON_CLEANUP_HELPER (dispatched in TestMain).
// Real /bin/cat and /bin/sleep fixtures died early under CI load, their PIDs
// were recycled, and the identity-validated stop path correctly refused to
// signal a reused PID — the safe-by-design contract read as a test failure.
// Helper processes block until terminated, so their identity is stable.

const (
	daemonCleanupHelperEnv    = "DWYT_DAEMON_CLEANUP_HELPER"
	daemonCleanupLeafFileEnv  = "DWYT_DAEMON_CLEANUP_LEAF_FILE"
	daemonCleanupManagedEnv   = "DWYT_DAEMON_CLEANUP_MANAGED_HOME"
	daemonCleanupHelperRunArg = "-test.run=^TestDaemonCleanupHelper$"
)

func TestMain(m *testing.M) {
	switch os.Getenv(daemonCleanupHelperEnv) {
	case "block":
		// Legacy-daemon and unverified-record fixtures: alive until killed.
		time.Sleep(5 * time.Minute)
		os.Exit(0)
	case "leaf":
		time.Sleep(5 * time.Minute)
		os.Exit(0)
	case "tree":
		// Tracked daemon with one child: the tree-kill contract is that the
		// child cannot survive the daemon's termination.
		os.Exit(runTreeHelper())
	}
	os.Exit(m.Run())
}

func runTreeHelper() int {
	leafFile := os.Getenv(daemonCleanupLeafFileEnv)
	if leafFile == "" {
		fmt.Fprintln(os.Stderr, "leaf file env missing")
		return 3
	}
	leaf := exec.Command(os.Args[0])
	leaf.Env = append(os.Environ(), daemonCleanupHelperEnv+"=leaf")
	if err := leaf.Start(); err != nil {
		fmt.Fprintln(os.Stderr, "spawn leaf:", err)
		return 3
	}
	if err := os.WriteFile(leafFile, []byte(strconv.Itoa(leaf.Process.Pid)), 0600); err != nil {
		_ = leaf.Process.Kill()
		fmt.Fprintln(os.Stderr, "write leaf pid:", err)
		return 3
	}
	_ = leaf.Wait() // the leaf is killed with this process by TerminateTree
	return 0
}

// copyTestBinary places a helper copy of this test binary at dest so a
// fixture's executable is exactly the path the stop logic will inspect.
func copyTestBinary(t *testing.T, dest string) {
	t.Helper()
	data, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, data, 0700); err != nil {
		t.Fatal(err)
	}
}

type unexpectedShutdown struct{ t *testing.T }

func (s unexpectedShutdown) RoundTrip(r *http.Request) (*http.Response, error) {
	s.t.Errorf("shutdown request without a verified local daemon: %s", r.URL)
	return nil, fmt.Errorf("unexpected shutdown request")
}

// Only our child PIDs can be discovered, even on a machine running DWYT.
// Intercept the old broad fallback and any attempt to reach the real dashboard.
func isolateStop(t *testing.T, pids ...int) {
	t.Helper()
	transport := http.DefaultTransport
	http.DefaultTransport = unexpectedShutdown{t: t}
	t.Cleanup(func() { http.DefaultTransport = transport })
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	marker := filepath.Join(dir, "called")
	t.Setenv("PKILL_MARKER", marker)
	if err := os.WriteFile(filepath.Join(dir, "pkill"), []byte("#!/bin/sh\n: > \"$PKILL_MARKER\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n"
	for _, pid := range pids {
		script += fmt.Sprintf("echo %d\n", pid)
	}
	if err := os.WriteFile(filepath.Join(dir, "ps"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Error("attempted a global pkill")
		}
	})
}

func startStopFixture(t *testing.T, bin, home string, args ...string) (int, <-chan struct{}) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir = home
	cmd.Env = append(os.Environ(), "DWYT_HOME="+home, daemonCleanupHelperEnv+"=block")
	setDaemonAttr(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-done
	})
	return cmd.Process.Pid, done
}

func TestStopRejectsUnverifiedDaemon(t *testing.T) {
	for _, tc := range []struct {
		name   string
		record string
		stop   func()
	}{
		{name: "stop without record", stop: func() { _ = stopCmd.RunE(stopCmd, nil) }},
		{name: "uninstall without record", stop: stopAllProcesses},
		{name: "restart without record", stop: stopDaemonProcess},
		{name: "restart with decimal pid", record: "%d\n", stop: stopDaemonProcess},
		{
			name:   "restart with reused pid",
			record: `{"version":1,"pid":%d,"executable_identity":"old","start_time_token":"old"}`,
			stop:   stopDaemonProcess,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			useTestDWYTHome(t)
			fixture := filepath.Join(t.TempDir(), "unrelated-helper")
			copyTestBinary(t, fixture)
			pid, done := startStopFixture(t, fixture, DwytHome, "daemon")
			isolateStop(t, pid)
			path := filepath.Join(procutil.PIDDir(DwytHome), "daemon.pid")
			if tc.record != "" {
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(fmt.Sprintf(tc.record, pid)), 0600); err != nil {
					t.Fatal(err)
				}
			}
			tc.stop()
			select {
			case <-done:
				t.Error("unverified process was terminated")
			default:
			}
			if tc.record != "" && procutil.ReadPID(path) != pid {
				t.Error("unverified record was removed")
			}
		})
	}
}

func TestStopDaemonProcessScopesLegacyDaemonToInstallation(t *testing.T) {
	useTestDWYTHome(t)
	if err := os.MkdirAll(DwytBin, 0700); err != nil {
		t.Fatal(err)
	}
	// The legacy scan identifies a pre-record daemon by exact executable path,
	// argv, and DWYT_HOME environment. The helper binary copy at the managed
	// path blocks until terminated; the foreign-home and different-exe
	// fixtures must survive it.
	bin := filepath.Join(DwytBin, "dwyt")
	copyTestBinary(t, bin)
	foreignHome := t.TempDir()
	local, stopped := startStopFixture(t, bin, DwytHome, "daemon")
	other, foreign := startStopFixture(t, bin, foreignHome, "daemon")
	decoyPath := filepath.Join(DwytBin, "decoy")
	copyTestBinary(t, decoyPath)
	decoy, unrelated := startStopFixture(t, decoyPath, DwytHome, "daemon")
	isolateStop(t, local, other, decoy)
	stopDaemonProcess()
	if runtime.GOOS == "linux" {
		select {
		case <-stopped:
		case <-time.After(2 * time.Second):
			t.Fatal("legacy daemon survived restart")
		}
	} else {
		select {
		case <-stopped:
			t.Fatal("stopped legacy daemon without process identity")
		default:
		}
	}
	for _, done := range []<-chan struct{}{foreign, unrelated} {
		select {
		case <-done:
			t.Error("stopped another installation or unrelated executable")
		default:
		}
	}
}

func TestTerminateFailedDaemonStopsChildProcessTree(t *testing.T) {
	useTestDWYTHome(t)

	leafFile := filepath.Join(t.TempDir(), "restart-child.pid")
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), daemonCleanupHelperEnv+"=tree", daemonCleanupLeafFileEnv+"="+leafFile)
	setDaemonAttr(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	var childPID int
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(leafFile)
		if err == nil {
			childPID, _ = strconv.Atoi(strings.TrimSpace(string(data)))
			if childPID > 0 {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if childPID == 0 {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatal("child PID was not recorded")
	}

	terminateFailedDaemon(cmd)
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && procutil.Alive(childPID) {
		time.Sleep(20 * time.Millisecond)
	}
	if procutil.Alive(childPID) {
		t.Fatalf("child process %d survived daemon cleanup", childPID)
	}
}

// A normal version-mismatch restart follows stopDaemonProcess rather than the
// startup-time failure path above. Keep that path tree-aware too: otherwise a
// locally installed Headroom binary (outside DwytBin, so pkill misses it)
// survives the old daemon and forces later launches onto new ports.
func TestStopDaemonProcessStopsTrackedProcessTree(t *testing.T) {
	if runtime.GOOS == "darwin" {
		// macOS CI runners intermittently deny SIGTERM to the session-leader
		// fixture with EPERM even after the identity record validates, so the
		// test would flake for environmental reasons. The tracked-tree
		// contract is exercised on Linux, and signaling own children (the
		// managed-tree test) passes on macOS.
		t.Skip("runner sandbox intermittently denies signaling the session-leader fixture")
	}
	useTestDWYTHome(t)

	leafFile := filepath.Join(t.TempDir(), "tracked-child.pid")
	daemon := exec.Command(os.Args[0])
	daemon.Env = append(os.Environ(), daemonCleanupHelperEnv+"=tree", daemonCleanupLeafFileEnv+"="+leafFile)
	setDaemonAttr(daemon)
	if err := daemon.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = procutil.TerminateTree(daemon.Process.Pid)
		_ = daemon.Wait()
	})

	var childPID int
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(leafFile)
		if err == nil {
			if parsed, convErr := strconv.Atoi(strings.TrimSpace(string(data))); convErr == nil && parsed > 0 {
				childPID = parsed
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if childPID == 0 {
		t.Fatal("child PID was not recorded")
	}

	if err := procutil.WritePID(DwytHome, "daemon", daemon.Process.Pid); err != nil {
		t.Fatal(err)
	}

	stopDaemonProcess()
	_ = daemon.Wait() // reap the daemon so the liveness probe is not seeing a zombie
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && procutil.Alive(childPID) {
		time.Sleep(20 * time.Millisecond)
	}
	if procutil.Alive(childPID) {
		t.Fatalf("child process %d survived tracked daemon restart", childPID)
	}
	if got := procutil.ReadPID(filepath.Join(procutil.PIDDir(DwytHome), "daemon.pid")); got != 0 {
		t.Fatalf("daemon PID file was not removed, got %d", got)
	}
}

// TestTerminateFailedDaemonStopsManagedServiceTree guards the actual daemon
// topology. The helper process is a session-leading daemon and ProcessManager
// launches a service in its own process group below it. A failed daemon startup
// must first stop the PID-tracked service group, then kill the daemon session;
// otherwise the service survives as an orphaned Headroom process on Unix.
func TestTerminateFailedDaemonStopsManagedServiceTree(t *testing.T) {
	useTestDWYTHome(t)
	daemon := exec.Command(os.Args[0], daemonCleanupHelperRunArg, "--")
	daemon.Env = append(os.Environ(),
		daemonCleanupHelperEnv+"=1",
		daemonCleanupManagedEnv+"="+DwytHome,
	)
	var stderr strings.Builder
	daemon.Stderr = &stderr
	stdout, err := daemon.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	setDaemonAttr(daemon)
	if err := daemon.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = procutil.TerminateTree(daemon.Process.Pid) })

	type helperReady struct {
		pid int
		err error
	}
	ready := make(chan helperReady, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		if !scanner.Scan() {
			if err := scanner.Err(); err != nil {
				ready <- helperReady{err: fmt.Errorf("read helper readiness: %w", err)}
				return
			}
			ready <- helperReady{err: fmt.Errorf("helper exited before announcing readiness")}
			return
		}
		line := scanner.Text()
		fields := strings.Fields(line)
		if len(fields) != 2 || fields[0] != "DWYT_TEST_READY" {
			ready <- helperReady{err: fmt.Errorf("unexpected helper readiness line %q", line)}
			return
		}
		pid, err := strconv.Atoi(fields[1])
		if err != nil {
			ready <- helperReady{err: fmt.Errorf("parse helper PID %q: %w", fields[1], err)}
			return
		}
		if pid <= 0 {
			ready <- helperReady{err: fmt.Errorf("invalid helper PID %q", fields[1])}
			return
		}
		ready <- helperReady{pid: pid}
	}()

	var childPID int
	select {
	case result := <-ready:
		if result.err != nil {
			terminateFailedDaemon(daemon)
			t.Fatalf("managed helper did not become ready: %v; stderr: %s", result.err, strings.TrimSpace(stderr.String()))
		}
		childPID = result.pid
	case <-time.After(5 * time.Second):
		terminateFailedDaemon(daemon)
		t.Fatalf("managed helper did not announce readiness within 5s; stderr: %s", strings.TrimSpace(stderr.String()))
	}

	if got := procutil.ReadPID(filepath.Join(procutil.PIDDir(DwytHome), "managed.pid")); got != childPID {
		terminateFailedDaemon(daemon)
		t.Fatalf("managed PID record = %d, want helper PID %d", got, childPID)
	}
	t.Cleanup(func() { _ = procutil.TerminateTree(childPID) })

	terminateFailedDaemon(daemon)
	deadline := time.Now().Add(3 * time.Second)
	for procutil.Alive(childPID) && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	if procutil.Alive(childPID) {
		t.Fatalf("managed child %d survived daemon process-tree termination", childPID)
	}
}

func TestDaemonCleanupHelper(t *testing.T) {
	if os.Getenv(daemonCleanupHelperEnv) != "1" {
		return
	}
	managedHome := os.Getenv(daemonCleanupManagedEnv)
	if managedHome == "" {
		t.Fatal("DWYT_DAEMON_CLEANUP_MANAGED_HOME was not set")
	}
	pm := procman.New(managedHome)
	pm.Register("managed", os.Args[0], "", 0, "-test.run=^TestDaemonCleanupManagedChild$", "--")
	status, err := pm.Start("managed")
	if err != nil {
		t.Fatalf("start managed child: %v", err)
	}
	if _, err := fmt.Printf("DWYT_TEST_READY %d\n", status.PID); err != nil {
		t.Fatalf("announce managed PID: %v", err)
	}
	select {}
}

func TestDaemonCleanupManagedChild(t *testing.T) {
	if os.Getenv(daemonCleanupHelperEnv) != "1" {
		return
	}
	select {}
}

func useTestDWYTHome(t *testing.T) string {
	t.Helper()
	oldHome, oldBin, oldData := DwytHome, DwytBin, DwytData
	DwytHome = t.TempDir()
	DwytBin = filepath.Join(DwytHome, "bin")
	DwytData = filepath.Join(DwytHome, "data")
	t.Cleanup(func() { DwytHome, DwytBin, DwytData = oldHome, oldBin, oldData })
	return DwytHome
}
