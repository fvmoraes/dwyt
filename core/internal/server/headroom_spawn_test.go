package server

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/fvmoraes/dwyt/internal/procman"
)

// TestHeadroomProcessArgsDisableBufferedCCR guards the shared launch arguments:
// the proxy must always be spawned with --no-ccr-response-handling so Headroom
// never forces stream:false upstream (which the OpenAI Responses API rejects
// for ChatGPT OAuth with 400 "Stream must be set to true"). Both the initial
// registration (server.New) and tool-source re-registration use this helper.
func TestHeadroomProcessArgsDisableBufferedCCR(t *testing.T) {
	got := headroomProcessArgs()
	want := []string{"proxy", "--port", "{port}", "--no-ccr-response-handling"}
	if !slices.Equal(got, want) {
		t.Fatalf("headroomProcessArgs() = %q, want %q", got, want)
	}
}

// TestHeadroomSpawnCmdlineIncludesNoCCRFlag spawns a real child process through
// ProcessManager using the exact production launch arguments and asserts the
// flag survives into the child's actual command line (and that {port} is
// substituted). This is the regression test for the buffered-CCR stream:false
// bug: the opt-out must be on the command line, not only inherited from the
// daemon's environment.
func TestHeadroomSpawnCmdlineIncludesNoCCRFlag(t *testing.T) {
	t.Setenv("DWYT_HEADROOM_ARGV_HELPER", "1")
	t.Setenv("DWYT_SERVICE_HEALTHCHECK_TIMEOUT_SECONDS", "5")
	argvFile := filepath.Join(t.TempDir(), "argv.json")
	t.Setenv("DWYT_HEADROOM_ARGV_FILE", argvFile)

	port := reserveTestPort(t)
	pm := procman.New(t.TempDir())
	// Prefix the production args so the test binary runs only the helper; "--"
	// ends test-flag parsing so "proxy"/"--port"/the opt-out stay positional.
	args := append([]string{"-test.run=^TestHeadroomSpawnArgsHelper$", "--"}, headroomProcessArgs()...)
	pm.Register("headroom", os.Args[0], "/health", port, args...)
	t.Cleanup(func() { _, _ = pm.Stop("headroom") })

	status, err := pm.Start("headroom")
	if err != nil {
		t.Fatalf("start headroom helper: %v", err)
	}
	if !status.Running || !status.Healthy {
		t.Fatalf("headroom helper not running/healthy: %+v", status)
	}

	// The child recorded its real os.Args before answering the healthcheck.
	raw, err := os.ReadFile(argvFile)
	if err != nil {
		t.Fatalf("read child argv record: %v", err)
	}
	var argv []string
	if err := json.Unmarshal(raw, &argv); err != nil {
		t.Fatalf("parse child argv record: %v", err)
	}
	assertHeadroomCmdline(t, argv, status.Port)

	// On Linux, also verify the live process cmdline directly (the literal
	// "flag present in the process command line" acceptance criterion).
	if runtime.GOOS == "linux" {
		cmdline, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(status.PID), "cmdline"))
		if err != nil {
			t.Fatalf("read /proc cmdline: %v", err)
		}
		parts := strings.Split(strings.TrimRight(string(cmdline), "\x00"), "\x00")
		assertHeadroomCmdline(t, parts, status.Port)
	}
}

func assertHeadroomCmdline(t *testing.T, argv []string, port int) {
	t.Helper()
	joined := strings.Join(argv, " ")
	for _, want := range []string{"proxy", "--no-ccr-response-handling"} {
		if !slices.Contains(argv, want) {
			t.Fatalf("headroom cmdline missing %q: %s", want, joined)
		}
	}
	if slices.Contains(argv, "{port}") {
		t.Fatalf("headroom cmdline still contains unsubstituted {port}: %s", joined)
	}
	portOK := false
	for i, a := range argv {
		if a == "--port" && i+1 < len(argv) && argv[i+1] == strconv.Itoa(port) {
			portOK = true
		}
	}
	if !portOK {
		t.Fatalf("headroom cmdline missing --port %d: %s", port, joined)
	}
}

// TestHeadroomSpawnArgsHelper is invoked as a child test binary by
// TestHeadroomSpawnCmdlineIncludesNoCCRFlag. It records its real argv, then
// serves /health so ProcessManager's lifecycle path is exercised end to end.
func TestHeadroomSpawnArgsHelper(t *testing.T) {
	if os.Getenv("DWYT_HEADROOM_ARGV_HELPER") != "1" {
		return
	}
	if file := os.Getenv("DWYT_HEADROOM_ARGV_FILE"); file != "" {
		if raw, err := json.Marshal(os.Args); err == nil {
			_ = os.WriteFile(file, raw, 0600)
		}
	}
	port := helperPort(t, os.Args)
	listener, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"healthy","ready":true}`))
	})
	if err := http.Serve(listener, mux); err != nil {
		t.Fatal(err)
	}
}
