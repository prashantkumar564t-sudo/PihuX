package worker

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pihux/internal/db"
)

func TestResolveEffort(t *testing.T) {
	tests := []struct {
		name       string
		payload    string
		explicit   string
		wantEffort string
		wantPrompt string
	}{
		{
			name:       "light tag",
			payload:    "AGENT[light]: Summarize status",
			explicit:   "",
			wantEffort: "low",
			wantPrompt: "Summarize status",
		},
		{
			name:       "default medium",
			payload:    "AGENT: Parse strategy rules",
			explicit:   "",
			wantEffort: "medium",
			wantPrompt: "Parse strategy rules",
		},
		{
			name:       "heavy tag",
			payload:    "AGENT[heavy]: Inspect memory leak",
			explicit:   "",
			wantEffort: "high",
			wantPrompt: "Inspect memory leak",
		},
		{
			name:       "keyword triggers high",
			payload:    "Run walk-forward audit on BTC strategy",
			explicit:   "",
			wantEffort: "high",
			wantPrompt: "Run walk-forward audit on BTC strategy",
		},
		{
			name:       "long prompt triggers high",
			payload:    strings.Repeat("a", 1205),
			explicit:   "",
			wantEffort: "high",
			wantPrompt: strings.Repeat("a", 1205),
		},
		{
			name:       "explicit effort overrides tag",
			payload:    "AGENT[light]: Quick check",
			explicit:   "high",
			wantEffort: "high",
			wantPrompt: "Quick check",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotEffort, gotPrompt := ResolveEffort(tc.payload, tc.explicit)
			if gotEffort != tc.wantEffort {
				t.Fatalf("effort mismatch: got %q, want %q", gotEffort, tc.wantEffort)
			}
			if gotPrompt != tc.wantPrompt {
				t.Fatalf("prompt mismatch: got %q, want %q", gotPrompt, tc.wantPrompt)
			}
		})
	}
}

func TestWriteAtomicGoldReport(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "pihux_gold_report_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	job := &db.Job{
		ID:             42,
		IdempotencyKey: "2026-11-28:agent:deadbeef1234",
	}

	reportPath, err := writeAtomicGoldReport(tmpDir, job, "low", "Check health", "All green", 123, 450, nil)
	if err != nil {
		t.Fatalf("writeAtomicGoldReport failed: %v", err)
	}
	if _, err := os.Stat(reportPath + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("expected temp file to be renamed away, got err=%v", err)
	}

	data, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	content := string(data)
	if !strings.Contains(content, "Job #42") || !strings.Contains(content, "gemini-4-hydrogen-medium") || !strings.Contains(content, "All green") {
		t.Fatalf("unexpected report content:\n%s", content)
	}
	if filepath.Dir(reportPath) != tmpDir {
		t.Fatalf("unexpected report dir: %s", reportPath)
	}
}

func TestParseAgyOutput(t *testing.T) {
	jsonRaw := []byte(`{"response":"Operational!","usage":{"input_tokens":10,"output_tokens":5}}`)
	txt, tok := parseAgyOutput(jsonRaw)
	if txt != "Operational!" || tok != 15 {
		t.Fatalf("unexpected parseAgyOutput: txt=%q tok=%d", txt, tok)
	}

	rawFallback := []byte("plain text response")
	txt2, tok2 := parseAgyOutput(rawFallback)
	if txt2 != "plain text response" || tok2 != 0 {
		t.Fatalf("unexpected fallback parseAgyOutput: txt=%q tok=%d", txt2, tok2)
	}
}
