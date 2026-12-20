package status

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"testing"
	"time"
)

func TestGetHeadroomMetricsUsesSelectedPort(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"persistent_savings":{"lifetime":{"tokens_saved":42}},"requests":{"total":7}}`))
	}))
	server.Listener = listener
	server.Start()
	t.Cleanup(server.Close)

	previous := HeadroomPort()
	port := listener.Addr().(*net.TCPAddr).Port
	SetHeadroomPort(port)
	t.Cleanup(func() { SetHeadroomPort(previous) })

	metrics := GetHeadroomMetrics()
	if !metrics.Running || metrics.Port != port || metrics.TokensSaved != 42 || metrics.RequestsDone != 7 {
		t.Fatalf("GetHeadroomMetrics() = %+v, want running metrics from port %d", metrics, port)
	}
}

func TestGetHeadroomMetricsHasBoundedHTTPAttempt(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	}))
	server.Listener = listener
	server.Start()
	t.Cleanup(server.Close)

	if headroomMetricsHTTPClient.Timeout != headroomMetricsTimeout || headroomMetricsTimeout > 2*time.Second {
		t.Fatalf("metrics HTTP timeout = %s, want a short bounded timeout", headroomMetricsHTTPClient.Timeout)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	client := &http.Client{Timeout: 40 * time.Millisecond}
	start := time.Now()
	metrics := getHeadroomMetrics(port, client)
	elapsed := time.Since(start)
	if metrics.Running {
		t.Fatalf("stalled stats endpoint reported running: %+v", metrics)
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("stalled stats request took %s, want bounded attempt", elapsed)
	}
	select {
	case <-started:
		// The request reached the endpoint and returned because of the timeout.
	default:
		t.Fatalf("stats endpoint was not reached on port %s", strconv.Itoa(port))
	}
}

func TestSetHeadroomPortRejectsInvalidValues(t *testing.T) {
	previous := HeadroomPort()
	SetHeadroomPort(8788)
	t.Cleanup(func() { SetHeadroomPort(previous) })
	SetHeadroomPort(0)
	if got := HeadroomPort(); got != 8788 {
		t.Fatalf("HeadroomPort() = %d after invalid set, want 8788", got)
	}
}

func TestPollCBMCPUsesEffectivePort(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// CBM has no /health route: the graph UI root is the readiness
		// endpoint, and /health must stay a 404 exactly like the real daemon.
		if r.URL.Path == "/health" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<html><title>CBM Lens Beta</title></html>"))
	}))
	server.Listener = listener
	server.Start()
	t.Cleanup(server.Close)

	previous := CodebasePort()
	port := listener.Addr().(*net.TCPAddr).Port
	SetCodebasePort(port)
	t.Cleanup(func() { SetCodebasePort(previous) })

	all := PollAllWithPaths("", "", "", false)
	if len(all.Tools) == 0 {
		t.Fatal("status poll returned no tools")
	}
	tool := all.Tools[0]
	if tool.Status != StateOnline || tool.Port != port {
		t.Fatalf("codebase status = %+v, want healthy service on effective port %d", tool, port)
	}
}

func TestPollCBMCPReportsPortOpenWithoutUIRoot(t *testing.T) {
	// Occupied port with no HTTP root answer must stay port_open_no_health:
	// a bare TCP listener is not a healthy codebase UI.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	port := listener.Addr().(*net.TCPAddr).Port

	previous := CodebasePort()
	SetCodebasePort(port)
	t.Cleanup(func() { SetCodebasePort(previous) })

	all := PollAllWithPaths("", "", "", false)
	if len(all.Tools) == 0 {
		t.Fatal("status poll returned no tools")
	}
	tool := all.Tools[0]
	if tool.Status != StatePortOpenNoHealth || tool.Port != port {
		t.Fatalf("codebase status = %+v, want port_open_no_health on %d", tool, port)
	}
}

func TestCommandOutputWithTimeoutBoundsHungTool(t *testing.T) {
	if os.Getenv("DWYT_STATUS_TIMEOUT_HELPER") == "1" {
		select {}
	}
	t.Setenv("DWYT_STATUS_TIMEOUT_HELPER", "1")

	start := time.Now()
	_, err := commandOutputWithTimeout(40*time.Millisecond, "", os.Args[0], "-test.run=^TestCommandOutputWithTimeoutBoundsHungTool$")
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected timeout error from a hung tool probe")
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("hung tool probe took %s, want bounded execution", elapsed)
	}
}

func TestGetHeadroomMetricsReportsIntegrationContextOnlyWhenPresent(t *testing.T) {
	payload := `{
		"persistent_savings":{"lifetime":{"tokens_saved":100}},
		"requests":{"total":3,"by_provider":{"anthropic":2,"openai":1}},
		"summary":{"mode":"cache","primary_model":"claude-sonnet-4"},
		"tokens":{"input":5000,"output":800}
	}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(payload))
	}))
	t.Cleanup(server.Close)
	port := server.Listener.Addr().(*net.TCPAddr).Port

	metrics := getHeadroomMetrics(port, server.Client())
	if !metrics.Running || metrics.Mode != "cache" || metrics.PrimaryModel != "claude-sonnet-4" {
		t.Fatalf("integration context missing: %+v", metrics)
	}
	if metrics.InputTokens != 5000 || metrics.OutputTokens != 800 {
		t.Fatalf("token counters missing: %+v", metrics)
	}
	if len(metrics.Providers) != 2 || metrics.Providers[0] != "anthropic" || metrics.Providers[1] != "openai" {
		t.Fatalf("providers not sorted/parsed: %+v", metrics.Providers)
	}
}

func TestGetHeadroomMetricsUnknownPlaceholderIsNotSurfaced(t *testing.T) {
	payload := `{"summary":{"mode":"cache","primary_model":"unknown"},"tokens":{"input":0,"output":0}}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(payload))
	}))
	t.Cleanup(server.Close)
	port := server.Listener.Addr().(*net.TCPAddr).Port

	metrics := getHeadroomMetrics(port, server.Client())
	if metrics.PrimaryModel != "" {
		t.Fatalf("placeholder model must stay empty (dash in UI), got %q", metrics.PrimaryModel)
	}
	if metrics.InputTokens != 0 || metrics.OutputTokens != 0 || len(metrics.Providers) != 0 {
		t.Fatalf("absent values must not be fabricated: %+v", metrics)
	}
}
