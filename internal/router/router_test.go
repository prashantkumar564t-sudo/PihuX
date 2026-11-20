package router

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"pihux/internal/db"
)

func TestParseAndValidateJSON(t *testing.T) {
	// 1. Valid JSON
	validJSON := `{"action":"folder_organizer","target":"downloads","params":{"path":"/home/user/Downloads"}}`
	dec, err := parseAndValidateJSON(validJSON)
	if err != nil {
		t.Fatalf("expected valid JSON, got: %v", err)
	}
	if dec.Action != "folder_organizer" || dec.Target != "downloads" {
		t.Fatalf("unexpected decision: %+v", dec)
	}

	// 2. Markdown fenced JSON
	fencedJSON := "```json\n" + validJSON + "\n```"
	dec, err = parseAndValidateJSON(fencedJSON)
	if err != nil {
		t.Fatalf("expected fenced JSON to parse, got: %v", err)
	}
	if dec.Action != "folder_organizer" {
		t.Fatalf("expected action folder_organizer, got %s", dec.Action)
	}

	// 3. Malformed JSON
	badJSON := `{"action": "test", broken...`
	_, err = parseAndValidateJSON(badJSON)
	if err == nil {
		t.Fatalf("expected error on malformed json")
	}
}

func TestSlotExtractionAndResolution(t *testing.T) {
	extractor := NewSlotExtractor()

	// 1. Test extraction of URL and file paths
	input := "summarize https://example.com/doc.pdf and backup C:\\Users\\User\\report.txt"
	slotted, slots := extractor.ExtractSlots(input)
	if !strings.Contains(slotted, "[0]") || !strings.Contains(slotted, "[1]") {
		t.Fatalf("expected slotted string to contain [0] and [1], got: %s", slotted)
	}

	if len(slots) < 2 {
		t.Fatalf("expected at least 2 slots, got %d (%v)", len(slots), slots)
	}
	if slots[0] != "https://example.com/doc.pdf" {
		t.Fatalf("expected slot 0 to be URL, got %s", slots[0])
	}

	// 2. Test resolution of [0] in decision target and params
	decision := &RouteDecision{
		Action: "recipe",
		Target: "[0]",
		Params: map[string]any{"source_file": "[1]"},
	}

	resolved := extractor.ResolveSlots(decision, slots)
	if resolved.Target != slots[0] {
		t.Fatalf("expected target '%s', got '%s'", slots[0], resolved.Target)
	}
	if resolved.Params["source_file"] != slots[1] {
		t.Fatalf("expected param '%s', got '%s'", slots[1], resolved.Params["source_file"])
	}

	// 3. Test compact index notation action: file_move[0, 1]
	compactDec := &RouteDecision{
		Action: "file_move[0, 1]",
	}
	resolvedCompact := extractor.ResolveSlots(compactDec, slots)
	if resolvedCompact.Action != "file_move" {
		t.Fatalf("expected action 'file_move', got '%s'", resolvedCompact.Action)
	}
	if resolvedCompact.Target != slots[0] {
		t.Fatalf("expected target '%s', got '%s'", slots[0], resolvedCompact.Target)
	}
}

func TestPronounResolution(t *testing.T) {
	frame := &db.SessionState{
		LastFile:   "research.pdf",
		LastURL:    "https://google.com",
		LastRecipe: "notebooklm_pipeline",
	}

	res := ResolvePronouns("organize that file and open that url", frame)
	expected := "organize research.pdf and open https://google.com"
	if res != expected {
		t.Fatalf("expected '%s', got '%s'", expected, res)
	}
}

func TestCircuitBreakerFailFast(t *testing.T) {
	requestCount := 0
	// Mock server returning HTTP 429 Too Many Requests
	mock429Server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount++
		w.WriteHeader(http.StatusTooManyRequests)
		w.Write([]byte(`{"error": "rate limited"}`))
	}))
	defer mock429Server.Close()

	cfg := &RouterConfig{
		BrainMode:      "standard",
		ColabTunnelURL: mock429Server.URL,
		HTTPClient:     mock429Server.Client(),
		CircuitTTL:     60 * time.Second,
	}

	r := NewRouter(cfg)
	r.cfg.GeminiAPIKey = ""
	r.cfg.OllamaURL = ""
	ctx := context.Background()

	// 1. First call should attempt Colab and trip the circuit breaker on 429
	_, _ = r.Route(ctx, "test query")
	if requestCount != 1 {
		t.Fatalf("expected 1 request, got %d", requestCount)
	}

	// Verify breaker is tripped
	if r.GetCircuitBreaker().IsAvailable(ProviderColabTunnel) {
		t.Fatalf("expected Colab provider circuit to be tripped/open")
	}

	// 2. Second call should BYPASS Colab with ZERO requests to mock429Server
	start := time.Now()
	_, _ = r.Route(ctx, "test query 2")
	duration := time.Since(start)

	if requestCount != 1 {
		t.Fatalf("expected requestCount to remain 1 due to circuit bypass, got %d", requestCount)
	}
	if duration > 100*time.Millisecond {
		t.Fatalf("circuit breaker bypass should be instantaneous (<100ms), took %v", duration)
	}
}
