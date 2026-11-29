package worker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"pihux/internal/db"
)

const (
	DefaultWorkers      = 4
	DefaultPollInterval = 200 * time.Millisecond
	DefaultJobTimeout   = 300 * time.Second
	DefaultMaxLogLines  = 20
	DefaultQuantPython  = `D:\00_WORKSPACE\02_AREAS\delta-quant-pipeline\.venv\Scripts\python.exe`
)

// AgentExecutor defines the Step 3 adapter interface for headless agy.exe execution.
type AgentExecutor interface {
	Execute(ctx context.Context, job *db.Job) (outputJSON string, reportPath string, tokensUsed int, err error)
}

// PoolConfig configures the concurrent worker goroutine pool.
type PoolConfig struct {
	Workers      int
	PollInterval time.Duration
	JobTimeout   time.Duration
	AgentExec    AgentExecutor
}

// Pool consumes jobs from brain.db using a fixed-size goroutine pool.
type Pool struct {
	dbMgr *db.DBManager
	cfg   PoolConfig
	wg    sync.WaitGroup
}

// NewPool creates a worker pool with sensible production defaults.
func NewPool(dbMgr *db.DBManager, cfg PoolConfig) *Pool {
	if cfg.Workers <= 0 {
		cfg.Workers = DefaultWorkers
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = DefaultPollInterval
	}
	if cfg.JobTimeout <= 0 {
		cfg.JobTimeout = DefaultJobTimeout
	}
	return &Pool{
		dbMgr: dbMgr,
		cfg:   cfg,
	}
}

// Start launches N worker goroutines that stop cleanly when ctx is cancelled.
func (p *Pool) Start(ctx context.Context) {
	for i := 1; i <= p.cfg.Workers; i++ {
		workerID := fmt.Sprintf("worker-%d", i)
		p.wg.Add(1)
		go p.runWorker(ctx, workerID)
	}
}

// Wait blocks until all worker goroutines have exited.
func (p *Pool) Wait() {
	p.wg.Wait()
}

func (p *Pool) runWorker(ctx context.Context, workerID string) {
	defer p.wg.Done()
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		job, err := p.dbMgr.ClaimNextJob(workerID)
		if err != nil {
			if !sleepOrCancel(ctx, p.cfg.PollInterval) {
				return
			}
			continue
		}
		if job == nil {
			if !sleepOrCancel(ctx, p.cfg.PollInterval) {
				return
			}
			continue
		}

		p.executeJob(ctx, workerID, job)
	}
}

func sleepOrCancel(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func (p *Pool) executeJob(parentCtx context.Context, workerID string, job *db.Job) {
	jobCtx, cancel := context.WithTimeout(parentCtx, p.cfg.JobTimeout)
	defer cancel()

	errSig := buildErrorSig(job.TaskType, job.Payload)
	if open, until, _ := p.dbMgr.IsCircuitOpen(errSig); open {
		outJSON := mustJSON(map[string]any{
			"worker_id": workerID,
			"error":     fmt.Sprintf("circuit breaker open until %s", until),
		})
		_ = p.dbMgr.FailJob(job.ID, "", outJSON)
		return
	}

	var (
		outputJSON string
		reportPath string
		tokensUsed int
		execErr    error
	)

	switch strings.ToLower(strings.TrimSpace(job.TaskType)) {
	case "shell":
		outputJSON, execErr = runShellTask(jobCtx, workerID, job.Payload)
	case "backtest":
		outputJSON, execErr = runBacktestTask(jobCtx, workerID)
	case "discover":
		outputJSON, reportPath, tokensUsed, execErr = p.runDiscoverTask(jobCtx, workerID, job)
	case "selfheal":
		outputJSON, reportPath, tokensUsed, execErr = p.runSelfHealTask(jobCtx, workerID, job)
	case "agent":
		if p.cfg.AgentExec == nil {
			execErr = errors.New("agent executor not wired yet (Step 3)")
			outputJSON = mustJSON(map[string]any{
				"worker_id": workerID,
				"error":     execErr.Error(),
			})
		} else {
			outputJSON, reportPath, tokensUsed, execErr = p.cfg.AgentExec.Execute(jobCtx, job)
		}
	default:
		execErr = fmt.Errorf("unsupported task_type %q", job.TaskType)
		outputJSON = mustJSON(map[string]any{
			"worker_id": workerID,
			"error":     execErr.Error(),
		})
	}

	if execErr != nil {
		_ = p.dbMgr.FailJob(job.ID, errSig, outputJSON)
		return
	}
	_ = p.dbMgr.CompleteJob(job.ID, outputJSON, reportPath, tokensUsed)
}

func runShellTask(ctx context.Context, workerID, payload string) (string, error) {
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "cmd", "/C", payload)
	} else {
		cmd = exec.CommandContext(ctx, "sh", "-c", payload)
	}

	outBytes, err := cmd.CombinedOutput()
	compressed := TruncateLastLines(string(outBytes), DefaultMaxLogLines)

	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = 1
		}
	}

	res := map[string]any{
		"worker_id": workerID,
		"exit_code": exitCode,
		"output":    compressed,
	}
	if err != nil {
		res["error"] = err.Error()
	}
	return mustJSON(res), err
}

func runBacktestTask(ctx context.Context, workerID string) (string, error) {
	pyExe := strings.TrimSpace(os.Getenv("PIHUX_QUANT_PYTHON"))
	if pyExe == "" {
		pyExe = DefaultQuantPython
	}
	cmd := exec.CommandContext(ctx, pyExe, "-m", "quant_core.workers.dropzone_worker", "--once")
	outBytes, err := cmd.CombinedOutput()
	compressed := TruncateLastLines(string(outBytes), DefaultMaxLogLines)

	res := map[string]any{
		"worker_id": workerID,
		"output":    compressed,
	}
	if err != nil {
		res["error"] = err.Error()
	}
	return mustJSON(res), err
}

// TruncateLastLines keeps at most maxLines trailing non-empty lines for context compression.
func TruncateLastLines(s string, maxLines int) string {
	if maxLines <= 0 {
		return ""
	}
	normalized := strings.ReplaceAll(s, "\r\n", "\n")
	lines := strings.Split(strings.TrimRight(normalized, "\n"), "\n")
	if len(lines) <= maxLines {
		return strings.Join(lines, "\n")
	}
	return strings.Join(lines[len(lines)-maxLines:], "\n")
}

func buildErrorSig(taskType, payload string) string {
	h := sha256.Sum256([]byte(payload))
	return fmt.Sprintf("%s:%s", strings.ToLower(strings.TrimSpace(taskType)), hex.EncodeToString(h[:])[:12])
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}
