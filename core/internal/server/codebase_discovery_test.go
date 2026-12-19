package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fvmoraes/dwyt/internal/procman"
	"github.com/fvmoraes/dwyt/internal/state"
)

// cbmLensUIHandler mimics the real codebase-memory-mcp 0.13+ HTTP surface:
// the graph UI root (CBM Lens) answers 200 with the identity in the document
// title, and /health does not exist.
func cbmLensUIHandler(title string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		http.NotFound(w, nil)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<!doctype html><html><head><title>" + title + "</title></head></html>"))
	})
	return mux
}

func TestValidateHTTPServiceIdentityAcceptsCBMLensTitle(t *testing.T) {
	// Regression: codebase-memory-mcp 0.13 serves its UI as "CBM Lens"; the
	// previous title-only-"codebase" check rejected the healthy daemon and
	// triggered duplicate spawns on a port CBM never binds.
	server := httptest.NewServer(cbmLensUIHandler("CBM Lens Beta"))
	defer server.Close()

	validate := validateHTTPServiceIdentity("codebase")
	valid, err := validate(context.Background(), server.URL)
	if err != nil {
		t.Fatalf("identity validation error: %v", err)
	}
	if !valid {
		t.Fatal("CBM Lens title was not accepted as the codebase service identity")
	}
}

func TestValidateHTTPServiceIdentityAcceptsLegacyCodebaseTitle(t *testing.T) {
	server := httptest.NewServer(cbmLensUIHandler("Codebase Memory Graph"))
	defer server.Close()

	validate := validateHTTPServiceIdentity("codebase")
	valid, _ := validate(context.Background(), server.URL)
	if !valid {
		t.Fatal("legacy codebase UI title must stay a valid identity (upgrade compatibility)")
	}
}

func TestValidateHTTPServiceIdentityRejectsForeignTitle(t *testing.T) {
	server := httptest.NewServer(cbmLensUIHandler("Some Other App"))
	defer server.Close()

	validate := validateHTTPServiceIdentity("codebase")
	valid, _ := validate(context.Background(), server.URL)
	if valid {
		t.Fatal("an unrelated HTML title must not be adopted as the codebase service")
	}
}

func TestAdoptEndpointsPrimaryFirstThenBoundedCandidates(t *testing.T) {
	published := 9751
	service := ManagedService{
		Name:          "codebase",
		RequestedPort: 9749,
		HealthURL: func() string {
			return fmt.Sprintf("http://127.0.0.1:%d/", published)
		},
		AdoptPorts: func() []int { return codebaseAdoptPorts(9749) },
	}
	endpoints := adoptEndpoints(service)
	if len(endpoints) == 0 {
		t.Fatal("no adoption endpoints")
	}
	if endpoints[0] != fmt.Sprintf("http://127.0.0.1:%d/", published) {
		t.Fatalf("first endpoint = %s, want the published effective port", endpoints[0])
	}
	// 9751 appears once even though it is inside the scanned range.
	for _, endpoint := range endpoints[1:] {
		if endpoint == fmt.Sprintf("http://127.0.0.1:%d", published) {
			t.Fatalf("duplicate endpoint for published port: %v", endpoints)
		}
	}
	if len(endpoints) > 8 {
		t.Fatalf("adoption endpoint list is unbounded: %d entries", len(endpoints))
	}
	want := fmt.Sprintf("http://127.0.0.1:%d", 9753)
	found := false
	for _, endpoint := range endpoints {
		if endpoint == want {
			found = true
		}
	}
	if !found {
		t.Fatalf("fallback range 9749-9753 not fully scanned: %v", endpoints)
	}
}

// TestTryAdoptDiscoversServiceOnStaleEndpoint reproduces the field failure:
// DWYT's persisted endpoint (a closed port here) is stale while the real CBM
// daemon answers on another port inside the fallback range. Adoption must
// discover it and publish the actual port instead of spawning a duplicate
// daemon that will never bind.
func TestTryAdoptDiscoversServiceOnStaleEndpoint(t *testing.T) {
	daemon := httptest.NewServer(cbmLensUIHandler("CBM Lens Beta"))
	defer daemon.Close()
	// A genuinely closed endpoint for the stale primary, so the developer
	// machine's real codebase daemon cannot satisfy the probe.
	stale := freeTCPPort(t)

	published := make(chan int, 1)
	manager := newFakeManager()
	manager.status["codebase"] = &procman.ServiceStatus{Name: "codebase"}
	runtimeState := state.Init(t.TempDir())
	controller := newServiceReconciler(manager, runtimeState, reconcilerOptions{
		services: []ManagedService{{
			Name:          "codebase",
			AutoStart:     true,
			RequestedPort: stale,
			HealthURL: func() string {
				return fmt.Sprintf("http://127.0.0.1:%d%s", stale, codebaseHealthPath)
			},
			// The real identity validator: title markers, strict.
			ValidateIdentity:     validateHTTPServiceIdentity("codebase"),
			PublishEffectivePort: func(port int) { published <- port },
			AdoptPorts:           func() []int { return []int{portFromHealthURL(daemon.URL)} },
		}},
		interval: time.Hour,
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		stopCtx, stopCancel := context.WithTimeout(context.Background(), time.Second)
		defer stopCancel()
		if err := controller.StopContext(stopCtx); err != nil {
			t.Errorf("stop reconciler: %v", err)
		}
	})
	controller.reconcileService(ctx, "codebase")

	if state := controller.stateOf("codebase"); state != svcHealthy {
		t.Fatalf("codebase state = %s, want healthy after stale-endpoint discovery", state)
	}
	if ownership := controller.policies["codebase"].ownership; ownership != ownershipAdopted {
		t.Fatalf("ownership = %s, want adopted", ownership)
	}
	if got := controller.policies["codebase"].effectivePort; got != portFromHealthURL(daemon.URL) {
		t.Fatalf("effective port = %d, want the discovered daemon port %d", got, portFromHealthURL(daemon.URL))
	}
	select {
	case port := <-published:
		if port != portFromHealthURL(daemon.URL) {
			t.Fatalf("published port = %d, want %d", port, portFromHealthURL(daemon.URL))
		}
	default:
		t.Fatal("discovered port was not published")
	}
	if starts := manager.startCount("codebase"); starts != 0 {
		t.Fatalf("stale-endpoint discovery spawned a duplicate daemon: starts=%d", starts)
	}
	if proc, ok := runtimeState.GetProcess("codebase"); !ok || !proc.Healthy || proc.EffectivePort != portFromHealthURL(daemon.URL) {
		t.Fatalf("runtime state after adoption = %+v, want healthy with the discovered port", proc)
	}
}

// TestTryAdoptDoesNotAdoptForeignPortOpenService keeps the adoption contract
// strict: a port-scanned endpoint that answers HTTP 200 without any identity
// marker is never adopted; the reconciler falls back to the bounded spawn path.
func TestTryAdoptDoesNotAdoptForeignPortOpenService(t *testing.T) {
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer foreign.Close()
	stale := freeTCPPort(t)

	published := make(chan int, 1)
	manager := newFakeManager()
	manager.status["codebase"] = &procman.ServiceStatus{Name: "codebase"}
	runtimeState := state.Init(t.TempDir())
	controller := newServiceReconciler(manager, runtimeState, reconcilerOptions{
		services: []ManagedService{{
			Name:          "codebase",
			AutoStart:     true,
			RequestedPort: stale,
			HealthURL: func() string {
				return fmt.Sprintf("http://127.0.0.1:%d%s", stale, codebaseHealthPath)
			},
			ValidateIdentity:     validateHTTPServiceIdentity("codebase"),
			PublishEffectivePort: func(port int) { published <- port },
			AdoptPorts:           func() []int { return []int{portFromHealthURL(foreign.URL)} },
		}},
		interval: time.Hour,
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		stopCtx, stopCancel := context.WithTimeout(context.Background(), time.Second)
		defer stopCancel()
		if err := controller.StopContext(stopCtx); err != nil {
			t.Errorf("stop reconciler: %v", err)
		}
	})
	controller.reconcileService(ctx, "codebase")

	if ownership := controller.policies["codebase"].ownership; ownership == ownershipAdopted {
		t.Fatal("a foreign port-open service was adopted")
	}
	// Without a valid identity anywhere, the bounded spawn path runs — and
	// the fake manager reports that spawn, never a foreign adoption.
	if starts := manager.startCount("codebase"); starts != 1 {
		t.Fatalf("spawn fallback after rejected adoption: starts=%d, want 1", starts)
	}
	// The foreign endpoint port must never be published as the effective
	// endpoint (the fake spawn publishes its own placeholder port, which is
	// fine).
	close(published)
	for port := range published {
		if port == portFromHealthURL(foreign.URL) {
			t.Fatalf("foreign port %d was published as the effective endpoint", port)
		}
	}
}

func TestCodebaseAdoptPortsMirrorsSpawnFallbackRange(t *testing.T) {
	ports := codebaseAdoptPorts(9749)
	if len(ports) != 5 {
		t.Fatalf("adopt ports = %v, want 5 candidates", ports)
	}
	for i, port := range ports {
		if port != 9749+i {
			t.Fatalf("adopt ports = %v, want 9749..9753", ports)
		}
	}
	if got := codebaseAdoptPorts(0); got != nil {
		t.Fatalf("adopt ports for unset request = %v, want nil", got)
	}
}

func TestServiceIdentityMarkersBackwardCompatible(t *testing.T) {
	if markers := serviceIdentityMarkers("headroom"); len(markers) != 1 || markers[0] != "headroom" {
		t.Fatalf("headroom markers = %v, want the service name only", markers)
	}
	markers := serviceIdentityMarkers("codebase")
	joined := strings.Join(markers, ",")
	if !strings.Contains(joined, "codebase") || !strings.Contains(joined, "cbm lens") {
		t.Fatalf("codebase markers = %v, want codebase and cbm lens", markers)
	}
}
