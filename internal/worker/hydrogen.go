package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"pihux/internal/db"
)

const (
	HydrogenModel          = "gemini-4-hydrogen-medium"
	DefaultWorkspaceAddDir = `D:\00_WORKSPACE`
	DefaultGoldAgentDir    = `D:\00_WORKSPACE\03_RESOURCES\Data_Vault\03_GOLD\agent_runs`
)

var complexEffortKeywords = []string{
	"audit",
	"refactor",
	"debug",
	"architecture",
	"root cause",
	"walk-forward",
}

// HydrogenExecutor executes agent jobs via headless agy.exe -p with adaptive effort routing.
type HydrogenExecutor struct {
	AgyBin      string
	Workspace   string
	GoldRunsDir string
}

// NewHydrogenExecutor creates a HydrogenExecutor with workspace defaults.
func NewHydrogenExecutor() *HydrogenExecutor {
	return &HydrogenExecutor{
		AgyBin:      resolveAgyBinary(),
		Workspace:   DefaultWorkspaceAddDir,
		GoldRunsDir: resolveGoldRunsDir(),
	}
}

func resolveAgyBinary() string {
	if envBin := strings.TrimSpace(os.Getenv("PIHUX_AGY_BIN")); envBin != "" {
		return envBin
	}
	for _, candidate := range []string{"agy.exe", "agy"} {
		if p, err := exec.LookPath(candidate); err == nil {
			return p
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		p := filepath.Join(home, "AppData", "Local", "agy", "bin", "agy.exe")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return "agy.exe"
}

func resolveGoldRunsDir() string {
	if envDir := strings.TrimSpace(os.Getenv("PIHUX_GOLD_AGENT_RUNS_DIR")); envDir != "" {
		return envDir
	}
	return DefaultGoldAgentDir
}

// ResolveEffort strips AGENT prefix tags and selects low, medium, or high effort.
// Explicit effort ("low", "medium", "high") is always honored when provided.
func ResolveEffort(payload, explicitEffort string) (effort string, cleanPrompt string) {
	trimmed := strings.TrimSpace(payload)
	upper := strings.ToUpper(trimmed)

	tagEffort := ""
	switch {
	case strings.HasPrefix(upper, "AGENT[LIGHT]:"):
		tagEffort = "low"
		cleanPrompt = strings.TrimSpace(trimmed[len("AGENT[LIGHT]:"):])
	case strings.HasPrefix(upper, "AGENT[HEAVY]:"):
		tagEffort = "high"
		cleanPrompt = strings.TrimSpace(trimmed[len("AGENT[HEAVY]:"):])
	case strings.HasPrefix(upper, "AGENT:"):
		cleanPrompt = strings.TrimSpace(trimmed[len("AGENT:"):])
	default:
		cleanPrompt = trimmed
	}

	exp := strings.ToLower(strings.TrimSpace(explicitEffort))
	if exp == "low" || exp == "medium" || exp == "high" {
		return exp, cleanPrompt
	}

	if tagEffort != "" {
		return tagEffort, cleanPrompt
	}
	if len(cleanPrompt) > 1200 {
		return "high", cleanPrompt
	}
	lowerPrompt := strings.ToLower(cleanPrompt)
	for _, kw := range complexEffortKeywords {
		if strings.Contains(lowerPrompt, kw) {
			return "high", cleanPrompt
		}
	}
	return "medium", cleanPrompt
}

// Execute runs agy.exe headlessly and writes an atomic Gold Markdown report.
func (h *HydrogenExecutor) Execute(ctx context.Context, job *db.Job) (string, string, int, error) {
	explicit := strings.ToLower(strings.TrimSpace(job.Effort))
	if explicit == "medium" {
		// Allow prefix/keyword/length auto-routing when job carries only the schema default.
		explicit = ""
	}
	effort, cleanPrompt := ResolveEffort(job.Payload, explicit)

	agyBin := h.AgyBin
	if agyBin == "" {
		agyBin = resolveAgyBinary()
	}
	workspaceDir := h.Workspace
	if workspaceDir == "" {
		workspaceDir = DefaultWorkspaceAddDir
	}

	args := []string{
		"-p", cleanPrompt,
		"--dangerously-skip-permissions",
		"--output-format", "json",
		"--model", HydrogenModel,
		"--effort", "medium",
		"--add-dir", workspaceDir,
	}

	cmd := exec.CommandContext(ctx, agyBin, args...)
	SetDetachedProcAttr(cmd)

	start := time.Now()
	outBytes, runErr := cmd.CombinedOutput()
	durationMs := time.Since(start).Milliseconds()

	assistantText, tokensUsed := parseAgyOutput(outBytes)

	goldDir := h.GoldRunsDir
	if goldDir == "" {
		goldDir = resolveGoldRunsDir()
	}
	reportPath, writeErr := writeAtomicGoldReport(goldDir, job, effort, cleanPrompt, assistantText, tokensUsed, durationMs, runErr)
	if writeErr != nil {
		reportPath = ""
	}

	resMap := map[string]any{
		"model":       HydrogenModel,
		"effort":      effort,
		"tokens_used": tokensUsed,
		"duration_ms": durationMs,
		"report_path": reportPath,
		"response":    TruncateLastLines(assistantText, DefaultMaxLogLines),
	}
	if runErr != nil {
		resMap["error"] = runErr.Error()
	}

	return mustJSON(resMap), reportPath, tokensUsed, runErr
}

func parseAgyOutput(raw []byte) (text string, tokensUsed int) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return "", 0
	}

	// Try full payload first, then scan trailing lines in case warnings preceded the JSON line.
	candidates := []string{trimmed}
	lines := strings.Split(strings.ReplaceAll(trimmed, "\r\n", "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if strings.HasPrefix(line, "{") && strings.HasSuffix(line, "}") {
			candidates = append(candidates, line)
		}
	}

	for _, cand := range candidates {
		var obj map[string]any
		if err := json.Unmarshal([]byte(cand), &obj); err == nil && obj != nil {
			for _, k := range []string{"response", "result", "text", "content", "message", "output"} {
				if s, ok := obj[k].(string); ok && strings.TrimSpace(s) != "" {
					text = strings.TrimSpace(s)
					break
				}
			}
			if text == "" {
				text = cand
			}
			tokensUsed = extractTokens(obj)
			return text, tokensUsed
		}
	}

	return trimmed, 0
}

func extractTokens(obj map[string]any) int {
	for _, k := range []string{"tokens_used", "total_tokens"} {
		if v, ok := obj[k].(float64); ok && v > 0 {
			return int(v)
		}
	}
	if usage, ok := obj["usage"].(map[string]any); ok {
		if total, ok := usage["total_tokens"].(float64); ok && total > 0 {
			return int(total)
		}
		var sum int
		if in, ok := usage["input_tokens"].(float64); ok {
			sum += int(in)
		}
		if out, ok := usage["output_tokens"].(float64); ok {
			sum += int(out)
		}
		if sum > 0 {
			return sum
		}
	}
	return 0
}

func writeAtomicGoldReport(dir string, job *db.Job, effort, prompt, response string, tokensUsed int, durationMs int64, runErr error) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	dateStr := db.CurrentDateIST()
	filename := fmt.Sprintf("%s_job_%d.md", dateStr, job.ID)
	finalPath := filepath.Join(dir, filename)
	tmpPath := finalPath + ".tmp"

	status := "DONE"
	errLine := "None"
	if runErr != nil {
		status = "FAILED"
		errLine = runErr.Error()
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("# PihuX v2.0 Agent Run — Job #%d\n\n", job.ID))
	sb.WriteString(fmt.Sprintf("- **Date (IST):** %s\n", dateStr))
	sb.WriteString(fmt.Sprintf("- **Idempotency Key:** `%s`\n", job.IdempotencyKey))
	sb.WriteString(fmt.Sprintf("- **Model:** `%s`\n", HydrogenModel))
	sb.WriteString(fmt.Sprintf("- **Effort:** `%s`\n", effort))
	sb.WriteString(fmt.Sprintf("- **Status:** `%s`\n", status))
	sb.WriteString(fmt.Sprintf("- **Tokens Used:** %d\n", tokensUsed))
	sb.WriteString(fmt.Sprintf("- **Duration:** %d ms\n", durationMs))
	sb.WriteString(fmt.Sprintf("- **Error:** %s\n\n", errLine))
	sb.WriteString("## Prompt\n\n")
	sb.WriteString(prompt + "\n\n")
	sb.WriteString("## Output\n\n")
	sb.WriteString(response + "\n")

	if err := os.WriteFile(tmpPath, []byte(sb.String()), 0o644); err != nil {
		return "", err
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	return finalPath, nil
}
