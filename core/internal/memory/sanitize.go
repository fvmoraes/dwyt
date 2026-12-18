package memory

import (
	"regexp"
	"strings"
)

// Sanitizer removes secrets and sensitive material before anything is
// persisted. Patterns are conventional detections (PEM keys, cloud keys,
// bearer/JWT forms, credential assignments); each redaction keeps the type so
// the note stays useful without leaking the value.
type sanitizer struct {
	rules []secretRule
}

type secretRule struct {
	name    string
	pattern *regexp.Regexp
}

func newSanitizer() *sanitizer {
	rules := []struct{ name, expr string }{
		{"private_key", `-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----`},
		{"aws_key", `AKIA[0-9A-Z]{16}`},
		{"jwt", `eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`},
		{"github_token", `gh[pousr]_[A-Za-z0-9_-]{20,}`},
		{"github_fine_grained", `github_pat_[A-Za-z0-9_]{22,}`},
		{"slack_token", `xox[baprs]-[A-Za-z0-9-]{10,}`},
		{"openai_key", `sk-[A-Za-z0-9_-]{20,}`},
		{"bearer", `(?i)bearer\s+[A-Za-z0-9._~+/=-]{16,}`},
		{"basic_auth_url", `[a-z][a-z0-9+.-]*://[^\s/:@]+:[^\s/@]+@[^\s]`},
		{"credential_assignment", `(?i)\b(api[_-]?key|secret|token|passwd|password)\b\s*[=:]\s*['"]?[^\s'"\[]{8,}`},
		{"private_ip_env", `(?i)\b(env\s+)?[A-Z_]*(SECRET|PASSWORD|API_KEY|ACCESS_TOKEN)[A-Z_]*\s*=\s*[^\s\[]{8,}`},
	}
	s := &sanitizer{}
	for _, r := range rules {
		s.rules = append(s.rules, secretRule{name: r.name, pattern: regexp.MustCompile(r.expr)})
	}
	return s
}

// Sanitize redacts detected secrets. Everything matched is replaced by a typed
// marker; unmatched text passes through unchanged.
func (s *sanitizer) Sanitize(text string) (string, []string) {
	found := []string{}
	seen := map[string]bool{}
	for _, rule := range s.rules {
		if rule.pattern.MatchString(text) {
			text = rule.pattern.ReplaceAllString(text, "[REDACTED:"+rule.name+"]")
			if !seen[rule.name] {
				seen[rule.name] = true
				found = append(found, rule.name)
			}
		}
	}
	return text, found
}

// LooksSensitive is a cheap second gate for metadata (titles, entity names):
// anything that smells like a credential stops the value from being indexed.
func (s *sanitizer) LooksSensitive(text string) bool {
	for _, rule := range s.rules {
		if rule.pattern.MatchString(text) {
			return true
		}
	}
	return false
}

// Classify maps a capture candidate onto the epistemic class and category
// using deterministic keyword evidence. It prefers the most specific match and
// falls back to a plain note (which capture-time limits usually drop).
func Classify(text string) (category, epistemic string) {
	lower := " " + strings.ToLower(text) + " "
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(lower, w) {
				return true
			}
		}
		return false
	}
	switch {
	case has("decisão", "decidido", "decidimos", "we decided", "we will use", "vamos usar", "escolhido", "escolhemos", "decided to"):
		return CatDecision, ClassDecision
	case has("sempre use", "preferimos", "prefira", "prefer", "always use", "convention", "convenção"):
		return CatPreference, ClassPreference
	case has("não pode", "não é permitido", "must not", "constraint", "restrição", "não podemos"):
		return CatConstraint, ClassFact
	case has("como fazer", "passo a passo", "procedure", "procedimento", "how to"):
		return CatProcedure, ClassFact
	case has("pendente", "todo", "next step", "próximo passo", "a fazer"):
		return CatPending, ClassTemporary
	case has("erro resolvido", "fix:", "corrigido", "fixed by", "solução foi", "workaround"):
		return CatErrorSolution, ClassFact
	case has("talvez", "possivelmente", "maybe", "hypothesis", "hipótese"):
		return CatNote, ClassHypothesis
	case has("sugerir", "sugestão", "suggest", "could use"):
		return CatNote, ClassSuggestion
	default:
		return CatNote, ClassFact
	}
}

// ExtractEntities pulls a bounded set of candidate entities from the text:
// code identifiers (backticked spans), wikilink targets, and capitalized
// technical words. The list is deduplicated and capped so notes stay small.
func ExtractEntities(text string, max int) []string {
	seen := map[string]bool{}
	out := []string{}
	add := func(v string) {
		v = strings.TrimSpace(v)
		if v == "" || len(v) < 3 || len(v) > 64 {
			return
		}
		key := strings.ToLower(v)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, v)
	}
	for _, m := range reBacktick.FindAllStringSubmatch(text, 16) {
		add(m[1])
	}
	for _, m := range reWikilink.FindAllStringSubmatch(text, 16) {
		add(m[1])
	}
	for _, m := range reTechWord.FindAllStringSubmatch(text, 24) {
		add(m[0])
	}
	if max >= 0 && len(out) > max {
		out = out[:max]
	}
	return out
}

var (
	reBacktick = regexp.MustCompile("`([^`\n]{2,64})`")
	reWikilink = regexp.MustCompile(`\[\[([^\]\n|]+)`)
	reTechWord = regexp.MustCompile(`\b[A-Z][a-z]+(?:[A-Z][a-z0-9]+)+\b`)
	reTag      = regexp.MustCompile(`#[a-z][a-z0-9_-]{2,32}`)
)
