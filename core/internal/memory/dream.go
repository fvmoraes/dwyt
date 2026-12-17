package memory

import (
	"os"

	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Dreaming (A.24) — Level 3, optional cognitive processing through an LLM.
// Disabled until the user explicitly enables it. Every run is bounded by
// token/timeout/concurrency limits, sends vault data only to the configured
// provider, and produces *proposals* into the review queue — never direct
// edits of confirmed knowledge.
type DreamConfig struct {
	Enabled     bool   `json:"enabled"`       // default false
	ProviderURL string `json:"provider_url"`  // e.g. local Ollama or an OpenAI-compatible endpoint
	Model       string `json:"model,omitempty"`
	APIKeyEnv   string `json:"api_key_env,omitempty"` // env var NAME holding the key; value never stored
	MaxTokens   int    `json:"max_tokens"`            // per run, default 1200
	TimeoutSecs int    `json:"timeout_secs"`          // default 60
	MaxConc     int    `json:"max_concurrency"`       // default 1
}

func DefaultDreamConfig() DreamConfig {
	return DreamConfig{Enabled: false, MaxTokens: 1200, TimeoutSecs: 60, MaxConc: 1}
}

// DreamAction is one cognitive operation the user can request.
type DreamAction struct {
	Kind      string `json:"kind"` // consolidate|contradictions|reorganize|summarize
	ProjectID string `json:"-"`
	Topic     string `json:"topic,omitempty"`
}

// DreamProposal is the review-queued outcome. It never mutates the vault.
type DreamProposal struct {
	ID       int64          `json:"id,omitempty"`
	Kind     string         `json:"kind"`
	Topic    string         `json:"topic,omitempty"`
	Proposal string         `json:"proposal"`
	Sources  []string       `json:"sources,omitempty"`
	At       int64          `json:"at"`
	Status   string         `json:"status"` // proposed|applied|rejected
}

// dreamState guards concurrency and carries the runtime config.
type dreamState struct {
	mu       sync.Mutex
	cfg      DreamConfig
	inflight int
	client   *http.Client
}

func (e *Engine) dreamingLabel() string {
	if e.dreamConfig != nil && e.dreamConfig.Enabled {
		return "enabled"
	}
	return "off"
}

// ConfigureDreaming installs the Level 3 configuration. Disabling is always
// allowed and cancels nothing — in-flight runs finish and their proposals go
// to the review queue.
func (e *Engine) ConfigureDreaming(cfg DreamConfig) error {
	if cfg.MaxTokens <= 0 {
		cfg.MaxTokens = 1200
	}
	if cfg.TimeoutSecs <= 0 {
		cfg.TimeoutSecs = 60
	}
	if cfg.MaxConc <= 0 {
		cfg.MaxConc = 1
	}
	e.dreamConfig = &cfg
	if e.dream == nil {
		e.dream = &dreamState{cfg: cfg, client: &http.Client{Timeout: time.Duration(cfg.TimeoutSecs) * time.Second}}
	} else {
		e.dream.mu.Lock()
		e.dream.cfg = cfg
		e.dream.mu.Unlock()
	}
	return nil
}

// Dream runs one cognitive action. Errors from an unreachable provider are
// returned; the engine never fabricates a proposal.
func (e *Engine) Dream(ctx context.Context, projectID string, action DreamAction) (*DreamProposal, error) {
	cfg := e.dreamSnapshot()
	if !cfg.Enabled {
		return nil, fmt.Errorf("memory: dreaming is disabled (opt-in required)")
	}
	if strings.TrimSpace(cfg.ProviderURL) == "" {
		return nil, fmt.Errorf("memory: dreaming provider url not configured")
	}
	e.dream.mu.Lock()
	if e.dream.inflight >= cfg.MaxConc {
		e.dream.mu.Unlock()
		return nil, fmt.Errorf("memory: dreaming concurrency limit reached")
	}
	e.dream.inflight++
	e.dream.mu.Unlock()
	defer func() {
		e.dream.mu.Lock()
		e.dream.inflight--
		e.dream.mu.Unlock()
	}()

	// Bounded context: only active memories matching the topic (or recent),
	// sanitized, hard-capped.
	memories, err := e.Retrieve(ctx, RetrieveOptions{
		Query: action.Topic, ProjectID: projectID, Limit: 6, BudgetWords: 700,
	})
	if err != nil {
		return nil, err
	}
	if len(memories) == 0 {
		return nil, fmt.Errorf("memory: no memories matched the topic")
	}
	var sources []string
	var corpus strings.Builder
	for _, m := range memories {
		sources = append(sources, m.Path)
		clean, _ := e.sanitizer.Sanitize(m.Excerpt)
		corpus.WriteString("- " + clean + "\n")
	}

	prompt := dreamPrompt(action.Kind, action.Topic, corpus.String())
	answer, err := e.dreamCall(ctx, cfg, prompt, cfg.MaxTokens)
	if err != nil {
		return nil, err
	}
	clean, _ := e.sanitizer.Sanitize(answer)

	// The proposal lands in the review queue (memory_messages), explicitly not
	// applied. Confirmed knowledge is never overwritten by a model output.
	id, err := e.SendMessage(projectID, Message{
		FromAgent: "dream:" + action.Kind,
		Kind:      "warning",
		Body:      "dream proposal (" + action.Kind + "):\n" + clean,
	})
	if err != nil {
		return nil, err
	}
	_ = e.store.Record("dream", projectID, action.Kind)
	return &DreamProposal{
		ID:       id,
		Kind:     action.Kind,
		Topic:    action.Topic,
		Proposal: clean,
		Sources:  sources,
		At:       time.Now().Unix(),
		Status:   "proposed",
	}, nil
}

// dreamPrompt is DWYT's own instruction template for cognitive processing.
func dreamPrompt(kind, topic, corpus string) string {
	switch kind {
	case "consolidate":
		return "Consolidate the related notes below into one structured summary. Keep facts, mark uncertain items as such, and list the source numbers you used.\n\nTopic: " + topic + "\n\n" + corpus
	case "contradictions":
		return "Review the notes below and list any factual contradictions between them, with the conflicting line for each. If there are none, say so.\n\n" + corpus
	case "reorganize":
		return "Propose a better organization (categories and groupings) for the notes below. Do not invent new facts.\n\n" + corpus
	default:
		return "Summarize the notes below for an engineering briefing, in at most 200 words.\n\n" + corpus
	}
}

// dreamCall speaks the OpenAI-compatible chat protocol (which local Ollama
// also exposes). The API key, when configured, comes from an environment
// variable by name — the value is never persisted or logged.
func (e *Engine) dreamCall(ctx context.Context, cfg DreamConfig, prompt string, maxTokens int) (string, error) {
	e.dream.mu.Lock()
	client := e.dream.client
	e.dream.mu.Unlock()
	if client == nil {
		client = &http.Client{Timeout: time.Duration(cfg.TimeoutSecs) * time.Second}
	}

	body := map[string]any{
		"model":      cfg.Model,
		"messages":   []map[string]string{{"role": "user", "content": prompt}},
		"max_tokens": maxTokens,
		"stream":     false,
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimSuffix(cfg.ProviderURL, "/")+"/v1/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if cfg.APIKeyEnv != "" {
		if key := osGetenv(cfg.APIKeyEnv); key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("memory: dreaming provider returned %d", resp.StatusCode)
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", err
	}
	if len(out.Choices) == 0 || out.Choices[0].Message.Content == "" {
		return "", fmt.Errorf("memory: dreaming provider returned no content")
	}
	return out.Choices[0].Message.Content, nil
}

func (e *Engine) dreamSnapshot() DreamConfig {
	if e.dreamConfig == nil {
		return DefaultDreamConfig()
	}
	e.dream.mu.Lock()
	defer e.dream.mu.Unlock()
	return e.dream.cfg
}

// osGetenv reads the provider credential by environment variable *name*.
func osGetenv(name string) string { return os.Getenv(name) }

func DreamConfigOf(e *Engine) DreamConfig {
	return e.dreamSnapshot()
}
