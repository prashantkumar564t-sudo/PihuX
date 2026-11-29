package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"pihux/internal/db"
)

const DefaultStrategiesDir = `D:\00_WORKSPACE\01_PROJECTS\strategies`

type discoveryScanResult struct {
	Date            string  `json:"date"`
	ReportPath      string  `json:"report_path"`
	DatasetsScanned int     `json:"datasets_scanned"`
	AnomaliesFound  int     `json:"anomalies_found"`
	TopSharpe       float64 `json:"top_sharpe"`
	Triggered       bool    `json:"triggered"`
	MarkdownSummary string  `json:"markdown_summary"`
}

// SelfHealPayload defines the JSON payload for selfheal jobs.
type SelfHealPayload struct {
	Repo    string `json:"repo"`
	Error   string `json:"error"`
	TestCmd string `json:"test_cmd"`
}

func (p *Pool) runDiscoverTask(ctx context.Context, workerID string, job *db.Job) (string, string, int, error) {
	pyExe := strings.TrimSpace(os.Getenv("PIHUX_QUANT_PYTHON"))
	if pyExe == "" {
		pyExe = DefaultQuantPython
	}
	cmd := exec.CommandContext(ctx, pyExe, "-m", "quant_core.workers.discovery_scanner")
	SetDetachedProcAttr(cmd)
	outBytes, err := cmd.CombinedOutput()
	if err != nil {
		return mustJSON(map[string]any{
			"worker_id": workerID,
			"error":     err.Error(),
			"output":    TruncateLastLines(string(outBytes), DefaultMaxLogLines),
		}), "", 0, err
	}

	var scanRes discoveryScanResult
	if jsonErr := json.Unmarshal([]byte(strings.TrimSpace(string(outBytes))), &scanRes); jsonErr != nil {
		return mustJSON(map[string]any{
			"worker_id": workerID,
			"error":     "invalid discovery_scanner JSON output",
			"output":    TruncateLastLines(string(outBytes), DefaultMaxLogLines),
		}), "", 0, jsonErr
	}

	if !scanRes.Triggered || p.cfg.AgentExec == nil {
		return mustJSON(map[string]any{
			"worker_id":        workerID,
			"datasets_scanned": scanRes.DatasetsScanned,
			"anomalies_found":  scanRes.AnomaliesFound,
			"top_sharpe":       scanRes.TopSharpe,
			"triggered":        scanRes.Triggered,
			"report_path":      scanRes.ReportPath,
		}), scanRes.ReportPath, 0, nil
	}

	// Draft candidate strategy .md in 01_PROJECTS/strategies/DISCOVERY_YYYY-MM-DD.md with status: READY
	stratDir := strings.TrimSpace(os.Getenv("PIHUX_STRATEGIES_DIR"))
	if stratDir == "" {
		stratDir = DefaultStrategiesDir
	}
	candidatePath := filepath.Join(stratDir, fmt.Sprintf("DISCOVERY_%s.md", scanRes.Date))
	compressedSummary := TruncateLastLines(scanRes.MarkdownSummary, DefaultMaxLogLines)

	prompt := fmt.Sprintf(
		"Draft a concise paper-trade candidate strategy rulebook at %s with `status: READY` (for dropzone_worker + verifier.py 70/30 OOS >= 1.15 PF; Hard Capital Air-Gap: NO live orders). "+
			"Base the entry filter on this <=20-line DuckDB anomaly scan:\n\n%s",
		candidatePath, compressedSummary,
	)

	agentJob := &db.Job{
		ID:             job.ID,
		IdempotencyKey: job.IdempotencyKey,
		TaskType:       "agent",
		Model:          HydrogenModel,
		Effort:         "medium",
		Payload:        prompt,
	}
	agentOut, _, tokensUsed, agentErr := p.cfg.AgentExec.Execute(ctx, agentJob)
	return mustJSON(map[string]any{
		"worker_id":      workerID,
		"scan_report":    scanRes.ReportPath,
		"candidate_path": candidatePath,
		"top_sharpe":     scanRes.TopSharpe,
		"tokens_used":    tokensUsed,
		"agent_output":   TruncateLastLines(agentOut, DefaultMaxLogLines),
	}), scanRes.ReportPath, tokensUsed, agentErr
}

func (p *Pool) runSelfHealTask(ctx context.Context, workerID string, job *db.Job) (string, string, int, error) {
	var req SelfHealPayload
	if err := json.Unmarshal([]byte(job.Payload), &req); err != nil {
		errOut := mustJSON(map[string]any{"worker_id": workerID, "error": "invalid selfheal JSON payload"})
		return errOut, "", 0, err
	}
	req.Repo = strings.TrimSpace(req.Repo)
	req.TestCmd = strings.TrimSpace(req.TestCmd)
	if req.Repo == "" || req.TestCmd == "" {
		err := errors.New("selfheal payload requires repo and test_cmd")
		return mustJSON(map[string]any{"worker_id": workerID, "error": err.Error()}), "", 0, err
	}
	if p.cfg.AgentExec == nil {
		err := errors.New("agent executor not wired for selfheal")
		return mustJSON(map[string]any{"worker_id": workerID, "error": err.Error()}), "", 0, err
	}

	safeRepo, err := validateRepoWithinWorkspace(req.Repo)
	if err != nil {
		return mustJSON(map[string]any{"worker_id": workerID, "error": err.Error()}), "", 0, err
	}
	req.Repo = safeRepo

	// Verify git repository
	if out, err := runGitInDir(ctx, req.Repo, "rev-parse", "--is-inside-work-tree"); err != nil {
		return mustJSON(map[string]any{"worker_id": workerID, "error": "not a git repo: " + out}), "", 0, err
	}

	// Mandatory Git safety checkpoint before any edit
	if out, err := runGitInDir(ctx, req.Repo, "add", "-A"); err != nil {
		return mustJSON(map[string]any{"worker_id": workerID, "error": "git add failed: " + out}), "", 0, err
	}
	if out, err := runGitInDir(ctx, req.Repo, "commit", "--allow-empty", "-m", "chore(pihux): pre-selfheal checkpoint"); err != nil {
		return mustJSON(map[string]any{"worker_id": workerID, "error": "git checkpoint failed: " + out}), "", 0, err
	}

	compressedErr := TruncateLastLines(req.Error, DefaultMaxLogLines)
	prompt := fmt.Sprintf(
		"Fix the failing test in repo %s with a minimal, safe diff. Test command: `%s`.\n\nError summary (<=20 lines):\n%s",
		req.Repo, req.TestCmd, compressedErr,
	)

	healJob := &db.Job{
		ID:             job.ID,
		IdempotencyKey: job.IdempotencyKey,
		TaskType:       "agent",
		Model:          HydrogenModel,
		Effort:         "high",
		Payload:        prompt,
	}
	agentOut, reportPath, tokensUsed, agentErr := p.cfg.AgentExec.Execute(ctx, healJob)
	if agentErr != nil {
		rollbackSelfHealRepo(req.Repo)
		return mustJSON(map[string]any{
			"worker_id":   workerID,
			"rolled_back": true,
			"error":       agentErr.Error(),
		}), reportPath, tokensUsed, agentErr
	}

	testOut, testErr := runCmdInDir(ctx, req.Repo, req.TestCmd)
	if testErr != nil {
		rollbackSelfHealRepo(req.Repo)
		return mustJSON(map[string]any{
			"worker_id":   workerID,
			"rolled_back": true,
			"error":       "test_cmd failed after selfheal; rolled back to pre-checkpoint",
			"test_output": TruncateLastLines(testOut, DefaultMaxLogLines),
		}), reportPath, tokensUsed, fmt.Errorf("selfheal test gate failed: %w", testErr)
	}

	return mustJSON(map[string]any{
		"worker_id":    workerID,
		"rolled_back":  false,
		"tokens_used":  tokensUsed,
		"test_output":  TruncateLastLines(testOut, DefaultMaxLogLines),
		"agent_output": TruncateLastLines(agentOut, DefaultMaxLogLines),
	}), reportPath, tokensUsed, nil
}

func validateRepoWithinWorkspace(repo string) (string, error) {
	wsRoot := strings.TrimSpace(os.Getenv("PIHUX_WORKSPACE_ROOT"))
	if wsRoot == "" {
		wsRoot = DefaultWorkspaceAddDir
	}
	absRoot, err := filepath.Abs(filepath.Clean(wsRoot))
	if err != nil {
		return "", fmt.Errorf("invalid workspace root: %w", err)
	}
	absRepo, err := filepath.Abs(filepath.Clean(repo))
	if err != nil {
		return "", fmt.Errorf("invalid repo path: %w", err)
	}
	rel, err := filepath.Rel(absRoot, absRepo)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("repo %q is outside workspace boundary %q", absRepo, absRoot)
	}
	return absRepo, nil
}

func rollbackSelfHealRepo(repo string) {
	ctx := context.Background()
	if _, err := runGitInDir(ctx, repo, "reset", "--hard", "HEAD~1"); err != nil {
		_, _ = runGitInDir(ctx, repo, "reset", "--hard", "HEAD")
	}
	_, _ = runGitInDir(ctx, repo, "clean", "-fd")
}

func runGitInDir(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	SetDetachedProcAttr(cmd)
	out, err := cmd.CombinedOutput()
	return TruncateLastLines(string(out), DefaultMaxLogLines), err
}

func runCmdInDir(ctx context.Context, dir, command string) (string, error) {
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "cmd", "/C", command)
	} else {
		cmd = exec.CommandContext(ctx, "sh", "-c", command)
	}
	cmd.Dir = dir
	SetDetachedProcAttr(cmd)
	out, err := cmd.CombinedOutput()
	return TruncateLastLines(string(out), DefaultMaxLogLines), err
}
