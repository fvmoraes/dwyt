package install

import (
	"errors"
	"testing"
)

func TestValidVersionRejectsInjection(t *testing.T) {
	valid := []string{"0.46.0", "1.2.3", "0.46.0rc1", "0.46.0.post1", "1.0.0+build.5"}
	for _, v := range valid {
		if !ValidVersion(v) {
			t.Fatalf("expected %q to be a valid pin", v)
		}
	}
	invalid := []string{"", "latest", "0.46.0 --extra-index-url http://evil", "0.46; rm -rf", "v0.46.0", "0.46"}
	for _, v := range invalid {
		if ValidVersion(v) {
			t.Fatalf("expected %q to be rejected", v)
		}
	}
}

func TestPinnedVersionOverride(t *testing.T) {
	t.Setenv("DWYT_HEADROOM_VERSION", "0.45.0")
	if got := PinnedVersion("headroom"); got != "0.45.0" {
		t.Fatalf("pin = %q, want 0.45.0", got)
	}
	t.Setenv("DWYT_HEADROOM_VERSION", "0.46.0 --evil")
	if got := PinnedVersion("headroom"); got != "" {
		t.Fatalf("malformed pin must be ignored, got %q", got)
	}
}

func TestResolveHeadroomVersionOrder(t *testing.T) {
	original := discoverHeadroomLatest
	t.Cleanup(func() { discoverHeadroomLatest = original })

	// 1. Explicit pin wins over discovery.
	t.Setenv("DWYT_HEADROOM_VERSION", "0.44.0")
	discoverHeadroomLatest = func() (string, error) { return "0.99.0", nil }
	if got := ResolveHeadroomVersion(); got != "0.44.0" {
		t.Fatalf("pin must win, got %q", got)
	}

	// 2. Discovered latest stable when no pin.
	t.Setenv("DWYT_HEADROOM_VERSION", "")
	if got := ResolveHeadroomVersion(); got != "0.99.0" {
		t.Fatalf("discovery must win without a pin, got %q", got)
	}

	// 3. Known-good fallback when upstream is unavailable.
	discoverHeadroomLatest = func() (string, error) { return "", errors.New("offline") }
	if got := ResolveHeadroomVersion(); got != HeadroomKnownGood {
		t.Fatalf("offline fallback = %q, want %q", got, HeadroomKnownGood)
	}

	// 4. A malformed discovery answer never reaches pip.
	discoverHeadroomLatest = func() (string, error) { return "1.0; evil", nil }
	if got := ResolveHeadroomVersion(); got != HeadroomKnownGood {
		t.Fatalf("malformed discovery must fall back, got %q", got)
	}
}

func TestParsePyPIVersion(t *testing.T) {
	body := []byte(`{"info":{"version":"0.46.0","yanked":false},"releases":{}}`)
	got, err := parsePyPIVersion("headroom-ai", body)
	if err != nil || got != "0.46.0" {
		t.Fatalf("parse = %q, %v", got, err)
	}

	yanked := []byte(`{"info":{"version":"0.46.0","yanked":true}}`)
	if _, err := parsePyPIVersion("headroom-ai", yanked); err == nil {
		t.Fatal("yanked release must be rejected")
	}

	if _, err := parsePyPIVersion("headroom-ai", []byte(`not json`)); err == nil {
		t.Fatal("malformed metadata must be rejected")
	}

	if _, err := parsePyPIVersion("headroom-ai", []byte(`{"info":{"version":"weird"}}`)); err == nil {
		t.Fatal("unexpected version shape must be rejected")
	}
}

func TestToolRegistryDeclaresOfficialSources(t *testing.T) {
	headroomSpec, ok := ToolRegistry["headroom"]
	if !ok || headroomSpec.Source != "pypi" || headroomSpec.Package != "headroom-ai" {
		t.Fatalf("headroom spec = %+v", headroomSpec)
	}
	rtk, ok := ToolRegistry["rtk"]
	if !ok || rtk.Source != "github" || rtk.Repo != "rtk-ai/rtk" {
		t.Fatalf("rtk spec = %+v", rtk)
	}
	cbmcp, ok := ToolRegistry["cbmcp"]
	if !ok || cbmcp.Source != "github" || cbmcp.Repo != cbmcpRepo {
		t.Fatalf("cbmcp spec = %+v", cbmcp)
	}
}
