// Package headroom detects the capabilities of the installed Headroom CLI.
//
// DWYT integrates with Headroom as an optional optimization layer. Which
// integration paths are safe depends on the installed upstream release, not
// on a hardcoded provider list: capability floors below are derived from the
// official changelog (https://github.com/headroomlabs-ai/headroom) and the
// behavior verified against the packaged source.
package headroom

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Version is a parsed semantic Headroom release version.
type Version struct {
	Major int
	Minor int
	Patch int
}

func (v Version) String() string {
	return fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch)
}

// AtLeast reports whether v is greater than or equal to other.
func (v Version) AtLeast(other Version) bool {
	if v.Major != other.Major {
		return v.Major > other.Major
	}
	if v.Minor != other.Minor {
		return v.Minor > other.Minor
	}
	return v.Patch >= other.Patch
}

// versionPattern matches the numeric core of a release version. Headroom
// prints "headroom, version 0.46.0"; pre-release suffixes are ignored for
// capability comparison (a 0.46.0-rc build carries the 0.46.0 surface).
var versionPattern = regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)`)

// ParseVersion extracts a Version from CLI output such as
// "headroom, version 0.46.0" or a bare "0.46.0". It returns false when no
// numeric version is present.
func ParseVersion(output string) (Version, bool) {
	match := versionPattern.FindStringSubmatch(output)
	if match == nil {
		return Version{}, false
	}
	major, _ := strconv.Atoi(match[1])
	minor, _ := strconv.Atoi(match[2])
	patch, _ := strconv.Atoi(match[3])
	return Version{Major: major, Minor: minor, Patch: patch}, true
}

// Capability floors, from the upstream changelog:
//
//   - 0.36.5: `init codex` detects ChatGPT OAuth (auth_mode/id_token claims)
//     and emits requires_openai_auth, so subscription traffic keeps routing
//     to the ChatGPT backend instead of a pay-as-you-go API endpoint.
//   - 0.41.0: the bundled OpenCode transport plugin supports the OpenCode 2.x
//     plugin API and third-party OpenAI-compatible upstreams. The plugin
//     reroutes every provider transparently, preserving the user's original
//     authentication and base URL (x-headroom-base-url).
var (
	MinChatGPTOAuth      = Version{0, 36, 5}
	MinOpenCodeTransport = Version{0, 41, 0}
)

// Capabilities describes what the detected Headroom release supports.
// Known is false when no version could be detected; callers must then fall
// back to conservative behavior instead of assuming modern capabilities.
type Capabilities struct {
	Known             bool
	Version           Version
	ChatGPTOAuth      bool
	OpenCodeTransport bool
}

// CapabilitiesFor maps a detected version to its capability set.
func CapabilitiesFor(v Version) Capabilities {
	return Capabilities{
		Known:             true,
		Version:           v,
		ChatGPTOAuth:      v.AtLeast(MinChatGPTOAuth),
		OpenCodeTransport: v.AtLeast(MinOpenCodeTransport),
	}
}

// UnknownCapabilities is the conservative result for a missing or
// unresponsive binary.
func UnknownCapabilities() Capabilities {
	return Capabilities{}
}

// VersionFromOutput parses CLI output and returns the capability set, or
// UnknownCapabilities when the output carries no version.
func VersionFromOutput(output string) Capabilities {
	v, ok := ParseVersion(strings.TrimSpace(output))
	if !ok {
		return UnknownCapabilities()
	}
	return CapabilitiesFor(v)
}
