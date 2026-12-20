package headroom

import "testing"

func TestParseVersion(t *testing.T) {
	cases := []struct {
		output string
		want   Version
		ok     bool
	}{
		{"headroom, version 0.46.0", Version{0, 46, 0}, true},
		{"0.36.5", Version{0, 36, 5}, true},
		{"headroom v0.41.0-rc1", Version{0, 41, 0}, true},
		{"no version here", Version{}, false},
		{"", Version{}, false},
	}
	for _, tc := range cases {
		got, ok := ParseVersion(tc.output)
		if ok != tc.ok || got != tc.want {
			t.Fatalf("ParseVersion(%q) = %v, %v; want %v, %v", tc.output, got, ok, tc.want, tc.ok)
		}
	}
}

func TestVersionAtLeast(t *testing.T) {
	cases := []struct {
		a, b Version
		want bool
	}{
		{Version{0, 46, 0}, Version{0, 36, 5}, true},
		{Version{0, 36, 5}, Version{0, 36, 5}, true},
		{Version{0, 36, 4}, Version{0, 36, 5}, false},
		{Version{0, 40, 9}, Version{0, 41, 0}, false},
		{Version{1, 0, 0}, Version{0, 99, 99}, true},
	}
	for _, tc := range cases {
		if got := tc.a.AtLeast(tc.b); got != tc.want {
			t.Fatalf("%v.AtLeast(%v) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestCapabilityFloors(t *testing.T) {
	legacy := CapabilitiesFor(Version{0, 36, 4})
	if legacy.ChatGPTOAuth {
		t.Fatal("0.36.4 predates ChatGPT OAuth detection in init codex")
	}
	if legacy.OpenCodeTransport {
		t.Fatal("0.36.4 predates the OpenCode transport plugin API")
	}

	chatgpt := CapabilitiesFor(Version{0, 36, 5})
	if !chatgpt.ChatGPTOAuth {
		t.Fatal("0.36.5 introduced requires_openai_auth detection")
	}

	modern := CapabilitiesFor(Version{0, 46, 0})
	if !modern.ChatGPTOAuth || !modern.OpenCodeTransport {
		t.Fatal("0.46 supports both ChatGPT OAuth and the OpenCode transport")
	}

	unknown := UnknownCapabilities()
	if unknown.Known || unknown.ChatGPTOAuth || unknown.OpenCodeTransport {
		t.Fatal("unknown capabilities must not claim support")
	}
}

func TestVersionFromOutputUnknownIsConservative(t *testing.T) {
	if caps := VersionFromOutput("command not found"); caps.Known {
		t.Fatal("unparseable output must yield unknown capabilities")
	}
}
