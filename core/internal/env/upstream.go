package env

import (
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// Upstream endpoint preservation.
//
// DWYT points OPENAI_BASE_URL / ANTHROPIC_BASE_URL at the local Headroom
// proxy. When the user had a custom upstream behind those variables (a
// third-party OpenAI-compatible gateway, a subscription endpoint, a local
// inference server), silently replacing it would redirect traffic — and
// potentially billing — to the wrong provider. Headroom forwards to the
// original upstream when *_TARGET_API_URL is set, so DWYT preserves the
// original value there instead of dropping it.

// baseToTarget pairs each routable base URL variable with the Headroom
// forwarding variable that preserves its original upstream.
var baseToTarget = map[string]string{
	"OPENAI_BASE_URL":    "OPENAI_TARGET_API_URL",
	"ANTHROPIC_BASE_URL": "ANTHROPIC_TARGET_API_URL",
}

// UpstreamTargets inspects environment entries ("KEY=VALUE") and returns the
// forwarding variables that must accompany the proxy rewrite to preserve the
// user's original upstream. An explicit user-set target always wins; a base
// URL that already points at the Headroom proxy is not an upstream.
func UpstreamTargets(entries []string, proxyPort int) map[string]string {
	values := make(map[string]string, len(entries))
	for _, entry := range entries {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		values[strings.ToUpper(strings.TrimSpace(key))] = strings.TrimSpace(value)
	}

	targets := make(map[string]string)
	for baseKey, targetKey := range baseToTarget {
		if values[targetKey] != "" {
			continue // explicit user configuration wins
		}
		base := values[baseKey]
		if base == "" || IsHeadroomProxyURL(base, proxyPort) || !validUpstreamURL(base) {
			continue
		}
		targets[targetKey] = base
	}
	return targets
}

// validUpstreamURL accepts only absolute http(s) URLs without embedded
// credentials: anything else is not a safe forwarding target.
func validUpstreamURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// IsHeadroomProxyURL reports whether raw looks like the local Headroom proxy
// endpoint DWYT itself generates: loopback host, a port from the Headroom
// range (requested port, default 8787, or the bounded fallback range), and
// the bare or /v1 path. Other loopback services (Ollama on 11434, LM Studio
// on 1234, vLLM on 8000, …) are legitimate upstreams and are preserved.
func IsHeadroomProxyURL(raw string, proxyPort int) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return false
	}
	path := strings.TrimSuffix(u.Path, "/")
	if path != "" && path != "/v1" {
		return false
	}
	portText := u.Port()
	if portText == "" {
		portText = "80"
		if u.Scheme == "https" {
			portText = "443"
		}
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		return false
	}
	if port == proxyPort || port == 8787 {
		return true
	}
	// The spawn path's bounded fallback range (8788–8791).
	return port >= 8788 && port <= 8791
}

// SortedTargetKeys returns target variable names in deterministic order so
// generated env files are stable across runs.
func SortedTargetKeys(targets map[string]string) []string {
	keys := make([]string, 0, len(targets))
	for key := range targets {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
