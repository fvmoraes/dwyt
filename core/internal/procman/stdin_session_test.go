package procman

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"testing"
	"time"
)

// TestStdinSessionHelper is the managed-process fixture for the stdin
// session-keeper contract. It answers HTTP on its --port and exits as soon as
// stdin closes, exactly like the upstream codebase daemon disconnects when its
// last committed MCP client (the process DWYT spawns) goes away.
func TestStdinSessionHelper(t *testing.T) {
	if os.Getenv("DWYT_PROCMAN_STDIN_HELPER") != "1" {
		t.Skip("helper process only")
	}
	port := ""
	for i, arg := range os.Args {
		if arg == "--port" && i+1 < len(os.Args) {
			port = os.Args[i+1]
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	server := &http.Server{Addr: "127.0.0.1:" + port, Handler: mux}
	go func() { _ = server.ListenAndServe() }()
	defer func() { _ = server.Close() }()
	// Blocking on stdin is the contract: EOF => exit => daemon session ends.
	_, _ = io.Copy(io.Discard, os.Stdin)
}

func startStdinHelper(t *testing.T, pm *ProcessManager, name string, keepStdin bool) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	portNumber := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	pm.Register(name, os.Args[0], "/", portNumber,
		"-test.run=^TestStdinSessionHelper$", "--", "--port", strconv.Itoa(portNumber))
	pm.SetKeepStdin(name, keepStdin)
	t.Cleanup(func() { _, _ = pm.Stop(name) })
	return portNumber
}

func waitServiceRunning(t *testing.T, pm *ProcessManager, name string, want bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		status := pm.Status(name)
		if status.Running == want {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	status := pm.Status(name)
	t.Fatalf("service %s running=%v, want %v (status=%+v)", name, status.Running, want, status)
}

// TestKeepStdinHoldsSessionKeeperAlive preserves the CBM 0.13 lifecycle
// contract: the daemon is session-managed upstream, so the process DWYT
// spawns must keep its stdin open past the healthcheck, or the healthy
// daemon loses its last committed client and dies.
func TestKeepStdinHoldsSessionKeeperAlive(t *testing.T) {
	t.Setenv("DWYT_PROCMAN_STDIN_HELPER", "1")
	pm := New(t.TempDir())
	port := startStdinHelper(t, pm, "keeper", true)

	status, err := pm.Start("keeper")
	if err != nil {
		t.Fatalf("start keeper: %v", err)
	}
	if !status.Running || !status.Healthy {
		t.Fatalf("keeper did not start healthy: %+v", status)
	}
	// StartContext has returned (stdin would already be closed without
	// KeepStdin); the helper must still be alive because its stdin is held.
	time.Sleep(700 * time.Millisecond)
	waitServiceRunning(t, pm, "keeper", true)
	if ok, err := probeHealthURLContext(context.Background(), "http://127.0.0.1:"+strconv.Itoa(port), time.Second); err != nil || !ok {
		t.Fatalf("keeper HTTP surface went down while stdin was held (err=%v)", err)
	}

	if _, err := pm.Stop("keeper"); err != nil {
		t.Fatalf("stop keeper: %v", err)
	}
	waitServiceRunning(t, pm, "keeper", false)
}

// TestClosedStdinEndsSession is the negative control: without KeepStdin the
// stdin pipe closes when StartContext returns, the helper sees EOF and exits —
// the exact mechanism that killed adopted codebase daemons before the fix.
func TestClosedStdinEndsSession(t *testing.T) {
	t.Setenv("DWYT_PROCMAN_STDIN_HELPER", "1")
	pm := New(t.TempDir())
	startStdinHelper(t, pm, "ephemeral", false)

	status, err := pm.Start("ephemeral")
	if err != nil {
		t.Fatalf("start ephemeral: %v", err)
	}
	if !status.Running || !status.Healthy {
		t.Fatalf("ephemeral did not start healthy: %+v", status)
	}
	waitServiceRunning(t, pm, "ephemeral", false)
}
