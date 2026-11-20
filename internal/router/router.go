package router

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"pihux/internal/db"
)

const (
	ProviderGeminiFree  = "gemini_free"
	ProviderColabTunnel = "colab_tunnel"
	ProviderOllamaTiny  = "ollama_tiny"
)

// MicroPrompt is guaranteed to be under 180 tokens.
// Token count: ~60 tokens.
const MicroPrompt = `You are PihuX Router. Route user intent to one JSON action:
{"action":"recipe|folder_organizer|auto_backup|github_manifest_sync|browser_cdp|notebooklm_automate|direct_answer","target":"<name_or_url>","params":{...}}
Output strictly raw JSON without markdown or conversation.`

// RouteDecision represents the structured routing outcome with exact token telemetry.
type RouteDecision struct {
	Action           string         `json:"action"`
	Target           string         `json:"target,omitempty"`
	Params           map[string]any `json:"params"`
	Raw              string         `json:"-"`
	Mode             string         `json:"mode,omitempty"` // gemini, colab, ollama, heuristic
	Model            string         `json:"model,omitempty"`
	PromptTokens     int            `json:"prompt_tokens"`
	CandidatesTokens int            `json:"candidates_tokens"`
	TotalTokens      int            `json:"total_tokens"`
	LatencyMs        int64          `json:"latency_ms"`
}

type llmResponse struct {
	text             string
	mode             string
	model            string
	promptTokens     int
	candidatesTokens int
	totalTokens      int
	latencyMs        int64
}

// CircuitBreaker manages a 60-second fail-fast circuit breaker for LLM providers.
type CircuitBreaker struct {
	mu           sync.RWMutex
	trippedUntil map[string]time.Time
	ttl          time.Duration
}

// NewCircuitBreaker creates a circuit breaker with a default 60s TTL.
func NewCircuitBreaker(ttl time.Duration) *CircuitBreaker {
	if ttl <= 0 {
		ttl = 60 * time.Second
	}
	return &CircuitBreaker{
		trippedUntil: make(map[string]time.Time),
		ttl:          ttl,
	}
}

// IsAvailable checks if the provider is currently available (not tripped).
func (cb *CircuitBreaker) IsAvailable(provider string) bool {
	cb.mu.RLock()
	defer cb.mu.RUnlock()
	expiry, tripped := cb.trippedUntil[provider]
	if !tripped {
		return true
	}
	return time.Now().After(expiry)
}

// Trip immediately trips the provider for the configured TTL (60s).
func (cb *CircuitBreaker) Trip(provider string) {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	cb.trippedUntil[provider] = time.Now().Add(cb.ttl)
}

// Reset clears the tripped state for a provider.
func (cb *CircuitBreaker) Reset(provider string) {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	delete(cb.trippedUntil, provider)
}

// RouterConfig defines endpoints and credentials for multi-backend routing.
type RouterConfig struct {
	GeminiAPIKey   string
	ColabTunnelURL string
	OllamaURL      string
	OllamaModel    string
	BrainMode      string
	HTTPClient     *http.Client
	CircuitTTL     time.Duration
	DBManager      *db.DBManager
}

// Router dispatches queries to LLM providers with fail-fast circuit breaker, token telemetry, and 2-retry steering.
type Router struct {
	cfg            RouterConfig
	httpClient     *http.Client
	circuitBreaker *CircuitBreaker
	slotExtractor  *SlotExtractor
}

// NewRouter constructs a router using environment variables and defaults.
func NewRouter(cfg *RouterConfig) *Router {
	if cfg == nil {
		cfg = &RouterConfig{}
	}
	if cfg.GeminiAPIKey == "" {
		cfg.GeminiAPIKey = os.Getenv("GEMINI_API_KEY")
	}
	if cfg.ColabTunnelURL == "" {
		cfg.ColabTunnelURL = os.Getenv("COLAB_TUNNEL_URL")
	}
	if cfg.OllamaURL == "" {
		cfg.OllamaURL = os.Getenv("OLLAMA_URL")
		if cfg.OllamaURL == "" {
			cfg.OllamaURL = "http://localhost:11434"
		}
	}
	if cfg.OllamaModel == "" {
		cfg.OllamaModel = os.Getenv("OLLAMA_MODEL")
		if cfg.OllamaModel == "" {
			cfg.OllamaModel = "smollm2:360m"
		}
	}
	if cfg.BrainMode == "" {
		cfg.BrainMode = os.Getenv("PIHUX_BRAIN_MODE")
		if cfg.BrainMode == "" {
			cfg.BrainMode = "ollama_first"
		}
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}

	ttl := cfg.CircuitTTL
	if ttl <= 0 {
		ttl = 60 * time.Second
	}

	return &Router{
		cfg:            *cfg,
		httpClient:     client,
		circuitBreaker: NewCircuitBreaker(ttl),
		slotExtractor:  NewSlotExtractor(),
	}
}

// GetCircuitBreaker returns the router's active circuit breaker.
func (r *Router) GetCircuitBreaker() *CircuitBreaker {
	return r.circuitBreaker
}

// Route resolves a user query with Slot-Filling, Entity Frame pronoun resolution, and 2-retry JSON Steering Guard.
func (r *Router) Route(ctx context.Context, query string) (*RouteDecision, error) {
	// 1. Resolve pronouns using Entity Frame if DBManager is present
	processedQuery := query
	if r.cfg.DBManager != nil {
		state, _ := r.cfg.DBManager.GetSessionState()
		if state != nil {
			processedQuery = ResolvePronouns(processedQuery, state)
		}
	}

	// 2. Pre-extract file paths and URLs into indexed slots [0, 1, ...]
	slottedQuery, slots := r.slotExtractor.ExtractSlots(processedQuery)

	prompt := slottedQuery
	var lastErr error

	// 3. Steering guard: attempt initial generation + up to 2 retries
	for attempt := 0; attempt < 3; attempt++ {
		resp, err := r.dispatchToLLM(ctx, prompt)
		if err != nil {
			lastErr = err
			break
		}

		decision, parseErr := parseAndValidateJSON(resp.text)
		if parseErr == nil {
			decision.Raw = resp.text
			decision.Mode = resp.mode
			decision.Model = resp.model
			decision.PromptTokens = resp.promptTokens
			decision.CandidatesTokens = resp.candidatesTokens
			decision.TotalTokens = resp.totalTokens
			decision.LatencyMs = resp.latencyMs

			// Re-inject slots back into decision targets/parameters
			decision = r.slotExtractor.ResolveSlots(decision, slots)

			// Update entity frame in DB if target appears to be a file or url
			if r.cfg.DBManager != nil {
				updateFrameFromDecision(r.cfg.DBManager, decision)
				_ = r.cfg.DBManager.RecordTokenUsage(db.TokenRecord{
					DateIST:      db.CurrentDateIST(),
					Mode:         decision.Mode,
					Model:        decision.Model,
					QueryPreview: query,
					PromptTokens: decision.PromptTokens,
					OutputTokens: decision.CandidatesTokens,
					TotalTokens:  decision.TotalTokens,
					LatencyMs:    decision.LatencyMs,
				})
			}

			return decision, nil
		}

		lastErr = parseErr
		prompt = fmt.Sprintf("Correction (Attempt %d/2): Your response was invalid: %v. Strictly output valid JSON matching: {\"action\":\"...\",\"target\":\"...\",\"params\":{}}. Query was: %s", attempt+1, parseErr, slottedQuery)
	}

	// Graceful deterministic fallback if LLM is unavailable or unconfigured
	fallback := r.heuristicFallback(query)
	if fallback != nil {
		fallback = r.slotExtractor.ResolveSlots(fallback, slots)
		fallback.Mode = "heuristic"
		fallback.Model = "rule-engine"
		if r.cfg.DBManager != nil {
			_ = r.cfg.DBManager.RecordTokenUsage(db.TokenRecord{
				DateIST:      db.CurrentDateIST(),
				Mode:         "heuristic",
				Model:        "rule-engine",
				QueryPreview: query,
				PromptTokens: 0,
				OutputTokens: 0,
				TotalTokens:  0,
				LatencyMs:    0,
			})
		}
		return fallback, nil
	}

	return nil, fmt.Errorf("routing failed after steering retries: %w", lastErr)
}

func updateFrameFromDecision(dbMgr *db.DBManager, dec *RouteDecision) {
	if dec == nil || dbMgr == nil {
		return
	}
	target := dec.Target
	if target == "" {
		return
	}
	if strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") {
		_ = dbMgr.UpdateSessionState("", target, "")
	} else if strings.Contains(target, ".") || strings.Contains(target, "/") || strings.Contains(target, "\\") {
		_ = dbMgr.UpdateSessionState(target, "", "")
	}
	if dec.Action == "recipe" {
		_ = dbMgr.UpdateSessionState("", "", target)
	}
}

// dispatchToLLM executes fail-fast provider fallback.
// In "ollama_first" mode, local Ollama (smollm2:360m) handles all routine queries with zero tokens,
// keeping GEMINI_API_KEY safely in reserve (only invoked on explicit request or escalation).
func (r *Router) dispatchToLLM(ctx context.Context, userPrompt string) (*llmResponse, error) {
	lowerPrompt := strings.ToLower(userPrompt)
	isExplicitGemini := strings.Contains(lowerPrompt, "--brain gemini") ||
		strings.HasPrefix(lowerPrompt, "use gemini:") ||
		strings.Contains(lowerPrompt, "gemini:") ||
		strings.Contains(lowerPrompt, "escalate to gemini")

	// In ollama_first mode (default on Laptop & Mobile), route to local Ollama first
	if r.cfg.BrainMode == "ollama_first" && !isExplicitGemini {
		// 1. Local Ollama endpoint (ollama_tiny)
		if r.cfg.OllamaURL != "" && r.circuitBreaker.IsAvailable(ProviderOllamaTiny) {
			resp, err := r.callOllama(ctx, userPrompt)
			if err == nil && resp != nil && resp.text != "" {
				r.circuitBreaker.Reset(ProviderOllamaTiny)
				return resp, nil
			}
			r.checkAndTripBreaker(ProviderOllamaTiny, err)
		}

		// 2. Colab tunnel if configured
		if r.cfg.ColabTunnelURL != "" && r.circuitBreaker.IsAvailable(ProviderColabTunnel) {
			resp, err := r.callOpenAICompatible(ctx, r.cfg.ColabTunnelURL, userPrompt)
			if err == nil && resp != nil && resp.text != "" {
				r.circuitBreaker.Reset(ProviderColabTunnel)
				return resp, nil
			}
			r.checkAndTripBreaker(ProviderColabTunnel, err)
		}

		// 3. Escalation fallback to Gemini reserve
		if r.cfg.GeminiAPIKey != "" && r.circuitBreaker.IsAvailable(ProviderGeminiFree) {
			resp, err := r.callGemini(ctx, userPrompt)
			if err == nil && resp != nil && resp.text != "" {
				r.circuitBreaker.Reset(ProviderGeminiFree)
				return resp, nil
			}
			r.checkAndTripBreaker(ProviderGeminiFree, err)
		}

		return nil, errors.New("no responsive LLM provider available (local Ollama offline and Gemini fallback failed)")
	}

	// Explicit Gemini or standard priority flow (Gemini -> Colab -> Ollama)
	if r.cfg.GeminiAPIKey != "" && r.circuitBreaker.IsAvailable(ProviderGeminiFree) {
		resp, err := r.callGemini(ctx, userPrompt)
		if err == nil && resp != nil && resp.text != "" {
			r.circuitBreaker.Reset(ProviderGeminiFree)
			return resp, nil
		}
		r.checkAndTripBreaker(ProviderGeminiFree, err)
	}

	if r.cfg.ColabTunnelURL != "" && r.circuitBreaker.IsAvailable(ProviderColabTunnel) {
		resp, err := r.callOpenAICompatible(ctx, r.cfg.ColabTunnelURL, userPrompt)
		if err == nil && resp != nil && resp.text != "" {
			r.circuitBreaker.Reset(ProviderColabTunnel)
			return resp, nil
		}
		r.checkAndTripBreaker(ProviderColabTunnel, err)
	}

	if r.cfg.OllamaURL != "" && r.circuitBreaker.IsAvailable(ProviderOllamaTiny) {
		resp, err := r.callOllama(ctx, userPrompt)
		if err == nil && resp != nil && resp.text != "" {
			r.circuitBreaker.Reset(ProviderOllamaTiny)
			return resp, nil
		}
		r.checkAndTripBreaker(ProviderOllamaTiny, err)
	}

	return nil, errors.New("no responsive LLM provider available (all unconfigured or tripped by circuit breaker)")
}

func (r *Router) checkAndTripBreaker(provider string, err error) {
	if err == nil {
		return
	}
	errStr := err.Error()
	if strings.Contains(errStr, "429") ||
		strings.Contains(errStr, "503") ||
		strings.Contains(errStr, "timeout") ||
		strings.Contains(errStr, "deadline exceeded") ||
		strings.Contains(errStr, "connection refused") {
		r.circuitBreaker.Trip(provider)
	}
}

func (r *Router) callGemini(ctx context.Context, userPrompt string) (*llmResponse, error) {
	t0 := time.Now()
	models := []string{"gemini-3.5-flash-lite", "gemini-flash-latest", "gemini-3.8-flash"}
	var lastErr error

	payload := map[string]any{
		"systemInstruction": map[string]any{
			"parts": []map[string]string{{"text": MicroPrompt}},
		},
		"contents": []map[string]any{
			{"parts": []map[string]string{{"text": userPrompt}}},
		},
		"generationConfig": map[string]any{
			"temperature":     0.1,
			"responseMimeType": "application/json",
		},
	}
	bodyBytes, _ := json.Marshal(payload)

	for _, modelName := range models {
		endpoint := fmt.Sprintf("https://generativelanguage.googleapis.com/v1beta/models/%s:generateContent", modelName)
		req, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(bodyBytes))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-goog-api-key", r.cfg.GeminiAPIKey)

		resp, err := r.httpClient.Do(req)
		if err != nil {
			lastErr = err
			continue
		}

		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable {
			resp.Body.Close()
			lastErr = fmt.Errorf("gemini api returned status %d for %s", resp.StatusCode, modelName)
			continue
		}
		if resp.StatusCode >= 300 {
			resp.Body.Close()
			lastErr = fmt.Errorf("gemini api returned error status %d for %s", resp.StatusCode, modelName)
			continue
		}

		var parsed struct {
			Candidates []struct {
				Content struct {
					Parts []struct {
						Text string `json:"text"`
					} `json:"parts"`
				} `json:"content"`
			} `json:"candidates"`
			UsageMetadata struct {
				PromptTokenCount     int `json:"promptTokenCount"`
				CandidatesTokenCount int `json:"candidatesTokenCount"`
				TotalTokenCount      int `json:"totalTokenCount"`
			} `json:"usageMetadata"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
			resp.Body.Close()
			lastErr = err
			continue
		}
		resp.Body.Close()

		latency := time.Since(t0).Milliseconds()

		if len(parsed.Candidates) > 0 && len(parsed.Candidates[0].Content.Parts) > 0 {
			text := parsed.Candidates[0].Content.Parts[0].Text

			promptTokens := parsed.UsageMetadata.PromptTokenCount
			candidatesTokens := parsed.UsageMetadata.CandidatesTokenCount
			totalTokens := parsed.UsageMetadata.TotalTokenCount

			// Deterministic byte/4 fallback if usageMetadata is omitted
			if totalTokens == 0 {
				promptTokens = (len(userPrompt) + len(MicroPrompt)) / 4
				candidatesTokens = len(text) / 4
				totalTokens = promptTokens + candidatesTokens
			}

			return &llmResponse{
				text:             text,
				mode:             "gemini",
				model:            modelName,
				promptTokens:     promptTokens,
				candidatesTokens: candidatesTokens,
				totalTokens:      totalTokens,
				latencyMs:        latency,
			}, nil
		}
	}

	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errors.New("empty gemini response across candidate models")
}

func (r *Router) callOpenAICompatible(ctx context.Context, baseURL, userPrompt string) (*llmResponse, error) {
	t0 := time.Now()
	urlStr := strings.TrimRight(baseURL, "/") + "/v1/chat/completions"

	payload := map[string]any{
		"messages": []map[string]string{
			{"role": "system", "content": MicroPrompt},
			{"role": "user", "content": userPrompt},
		},
		"temperature": 0.1,
	}

	bodyBytes, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, "POST", urlStr, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := r.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable {
		return nil, fmt.Errorf("openai compatible returned status %d", resp.StatusCode)
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("openai compatible returned error status %d", resp.StatusCode)
	}

	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens int `json:"prompt_tokens"`
			ComplTokens  int `json:"completion_tokens"`
			TotalTokens  int `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil, err
	}

	latency := time.Since(t0).Milliseconds()

	if len(parsed.Choices) > 0 {
		text := parsed.Choices[0].Message.Content
		pTokens := parsed.Usage.PromptTokens
		cTokens := parsed.Usage.ComplTokens
		totTokens := parsed.Usage.TotalTokens
		if totTokens == 0 {
			pTokens = (len(userPrompt) + len(MicroPrompt)) / 4
			cTokens = len(text) / 4
			totTokens = pTokens + cTokens
		}

		return &llmResponse{
			text:             text,
			mode:             "colab",
			model:            "openai-tunnel",
			promptTokens:     pTokens,
			candidatesTokens: cTokens,
			totalTokens:      totTokens,
			latencyMs:        latency,
		}, nil
	}
	return nil, errors.New("empty response from openai compatible endpoint")
}

func (r *Router) callOllama(ctx context.Context, userPrompt string) (*llmResponse, error) {
	t0 := time.Now()
	urlStr := strings.TrimRight(r.cfg.OllamaURL, "/") + "/api/generate"

	payload := map[string]any{
		"model":      r.cfg.OllamaModel,
		"system":     MicroPrompt,
		"prompt":     userPrompt,
		"stream":     false,
		"format":     "json",
		"keep_alive": "30s",
		"options": map[string]any{
			"num_predict": 80,
			"temperature": 0.1,
		},
	}

	bodyBytes, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, "POST", urlStr, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := r.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable {
		return nil, fmt.Errorf("ollama returned status %d", resp.StatusCode)
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("ollama returned status %d", resp.StatusCode)
	}

	var parsed struct {
		Response        string `json:"response"`
		PromptEvalCount int    `json:"prompt_eval_count"`
		EvalCount       int    `json:"eval_count"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil, err
	}

	latency := time.Since(t0).Milliseconds()
	pTokens := parsed.PromptEvalCount
	cTokens := parsed.EvalCount
	totTokens := pTokens + cTokens
	if totTokens == 0 {
		pTokens = (len(userPrompt) + len(MicroPrompt)) / 4
		cTokens = len(parsed.Response) / 4
		totTokens = pTokens + cTokens
	}

	return &llmResponse{
		text:             parsed.Response,
		mode:             "ollama",
		model:            r.cfg.OllamaModel,
		promptTokens:     pTokens,
		candidatesTokens: cTokens,
		totalTokens:      totTokens,
		latencyMs:        latency,
	}, nil
}

func parseAndValidateJSON(raw string) (*RouteDecision, error) {
	cleaned := strings.TrimSpace(raw)
	if strings.HasPrefix(cleaned, "```") {
		lines := strings.Split(cleaned, "\n")
		var filtered []string
		for _, l := range lines {
			tl := strings.TrimSpace(l)
			if strings.HasPrefix(tl, "```") {
				continue
			}
			filtered = append(filtered, l)
		}
		cleaned = strings.TrimSpace(strings.Join(filtered, "\n"))
	}

	var dec RouteDecision
	if err := json.Unmarshal([]byte(cleaned), &dec); err != nil {
		return nil, fmt.Errorf("malformed json: %w", err)
	}

	if dec.Action == "" {
		return nil, errors.New("missing 'action' in routing decision")
	}
	if dec.Params == nil {
		dec.Params = make(map[string]any)
	}

	return &dec, nil
}

func (r *Router) heuristicFallback(query string) *RouteDecision {
	q := strings.ToLower(query)

	if strings.Contains(q, "organize") || strings.Contains(q, "clean") || strings.Contains(q, "downloads") {
		return &RouteDecision{
			Action: "folder_organizer",
			Target: "downloads",
			Params: map[string]any{"path": "default_downloads"},
		}
	}

	if strings.Contains(q, "backup") || strings.Contains(q, "archive") || strings.Contains(q, "zip") {
		return &RouteDecision{
			Action: "auto_backup",
			Target: "workspace",
			Params: map[string]any{"source": ".", "archive_format": "tar.gz"},
		}
	}

	if strings.Contains(q, "browser") || strings.Contains(q, "chrome") || strings.Contains(q, "cdp") {
		return &RouteDecision{
			Action: "browser_cdp",
			Target: "127.0.0.1:9222",
			Params: map[string]any{"action": "version"},
		}
	}

	if strings.Contains(q, "notebooklm") || strings.Contains(q, "podcast") || strings.Contains(q, "infographic") || strings.Contains(q, "video overview") {
		return &RouteDecision{
			Action: "notebooklm_automate",
			Target: "notebooklm",
			Params: map[string]any{"mode": "dispatch", "query": query},
		}
	}

	if strings.Contains(q, "recipe") {
		return &RouteDecision{
			Action: "recipe",
			Target: "notebooklm_pipeline",
			Params: map[string]any{"query": query},
		}
	}

	return &RouteDecision{
		Action: "direct_answer",
		Target: "orchestrator",
		Params: map[string]any{"query": query},
	}
}
