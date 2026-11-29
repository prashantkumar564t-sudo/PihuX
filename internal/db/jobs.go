package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	JobStatusPending     = "PENDING"
	JobStatusRunning     = "RUNNING"
	JobStatusDone        = "DONE"
	JobStatusFailed      = "FAILED"
	JobStatusQuarantined = "QUARANTINED"

	MaxJobRetries          = 2
	CircuitBreakerCooldown = 1 * time.Hour
)

// Job represents an autonomous background task stored in brain.db.
type Job struct {
	ID             int64  `json:"id"`
	IdempotencyKey string `json:"idempotency_key"`
	TaskType       string `json:"task_type"`
	Model          string `json:"model"`
	Effort         string `json:"effort"`
	Payload        string `json:"payload"`
	Status         string `json:"status"`
	WorkerID       string `json:"worker_id"`
	Retries        int    `json:"retries"`
	OutputJSON     string `json:"output_json"`
	ReportPath     string `json:"report_path"`
	TokensUsed     int    `json:"tokens_used"`
	CreatedAt      string `json:"created_at"`
	FinishedAt     string `json:"finished_at"`
}

// CircuitBreakerEntry represents a failure cooldown record in brain.db.
type CircuitBreakerEntry struct {
	ErrorSig      string `json:"error_sig"`
	FailCount     int    `json:"fail_count"`
	CooldownUntil string `json:"cooldown_until"`
}

// QueueStats summarizes job queue counts, active circuit breakers, and daily token usage.
type QueueStats struct {
	CountsByStatus  map[string]int        `json:"counts_by_status"`
	TotalJobs       int                   `json:"total_jobs"`
	ActiveBreakers  []CircuitBreakerEntry `json:"active_breakers"`
	TodayTokensUsed int                   `json:"today_tokens_used"`
}

// TaskTypeSlice summarizes jobs for a single task_type in a time window.
type TaskTypeSlice struct {
	TaskType   string `json:"task_type"`
	Count      int    `json:"count"`
	Done       int    `json:"done"`
	Failed     int    `json:"failed"`
	TokensUsed int    `json:"tokens_used"`
}

// SinceStats provides both unified all-time totals and a filtered slice from SinceUTC onward.
type SinceStats struct {
	SinceUTC            string          `json:"since_utc"`
	AllTimeJobs         int             `json:"all_time_jobs"`
	AllTimeJobTokens    int             `json:"all_time_job_tokens"`
	AllTimeLedgerReqs   int             `json:"all_time_ledger_reqs"`
	AllTimeLedgerTokens int             `json:"all_time_ledger_tokens"`
	SliceJobs           int             `json:"slice_jobs"`
	SliceJobTokens      int             `json:"slice_job_tokens"`
	SliceLedgerReqs     int             `json:"slice_ledger_reqs"`
	SliceLedgerTokens   int             `json:"slice_ledger_tokens"`
	ByTaskType          []TaskTypeSlice `json:"by_task_type"`
}

func (m *DBManager) initJobsSchemaInternal() error {
	schema := `
	CREATE TABLE IF NOT EXISTS jobs (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		idempotency_key TEXT UNIQUE NOT NULL,
		task_type TEXT NOT NULL,
		model TEXT NOT NULL DEFAULT 'gemini-4-hydrogen-medium',
		effort TEXT NOT NULL DEFAULT 'medium',
		payload TEXT NOT NULL,
		status TEXT NOT NULL DEFAULT 'PENDING',
		worker_id TEXT NOT NULL DEFAULT '',
		retries INTEGER NOT NULL DEFAULT 0,
		output_json TEXT NOT NULL DEFAULT '',
		report_path TEXT NOT NULL DEFAULT '',
		tokens_used INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL,
		finished_at TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX IF NOT EXISTS idx_jobs_status_created ON jobs(status, created_at);

	CREATE TABLE IF NOT EXISTS circuit_breaker (
		error_sig TEXT PRIMARY KEY,
		fail_count INTEGER NOT NULL DEFAULT 0,
		cooldown_until TEXT NOT NULL DEFAULT ''
	);
	`
	_, err := m.BrainDB.Exec(schema)
	return err
}

// BuildIdempotencyKey computes YYYY-MM-DD:<task_type>:<sha256(payload)[:12]>.
func BuildIdempotencyKey(taskType, payload string, force bool) string {
	h := sha256.Sum256([]byte(payload))
	shortHash := hex.EncodeToString(h[:])[:12]
	key := fmt.Sprintf("%s:%s:%s", CurrentDateIST(), strings.ToLower(strings.TrimSpace(taskType)), shortHash)
	if force {
		key = fmt.Sprintf("%s:%d", key, time.Now().UnixNano())
	}
	return key
}

// EnqueueJob inserts a new idempotent job into brain.db.
// If an identical idempotency_key already exists (and force is false), it skips silently and returns (existingJob, false, nil).
func (m *DBManager) EnqueueJob(taskType, payload, effort string, force bool) (*Job, bool, error) {
	if err := m.EnsureInitialized(); err != nil {
		return nil, false, err
	}

	taskType = strings.ToLower(strings.TrimSpace(taskType))
	if taskType == "" {
		return nil, false, errors.New("task_type is required")
	}
	effort = strings.ToLower(strings.TrimSpace(effort))
	switch effort {
	case "low", "medium", "high":
	case "":
		effort = "medium"
	default:
		return nil, false, fmt.Errorf("invalid effort %q: must be low, medium, or high", effort)
	}

	idempKey := BuildIdempotencyKey(taskType, payload, force)
	nowStr := time.Now().UTC().Format(time.RFC3339)

	m.jobsMu.Lock()
	defer m.jobsMu.Unlock()

	if !force {
		existing, err := m.getJobByIdempotencyKeyLocked(idempKey)
		if err == nil && existing != nil {
			return existing, false, nil
		}
	}

	res, err := m.BrainDB.Exec(`
		INSERT INTO jobs (idempotency_key, task_type, model, effort, payload, status, created_at)
		VALUES (?, ?, 'gemini-4-hydrogen-medium', ?, ?, ?, ?)
	`, idempKey, taskType, effort, payload, JobStatusPending, nowStr)
	if err != nil {
		// Handle race on UNIQUE idempotency_key
		if existing, getErr := m.getJobByIdempotencyKeyLocked(idempKey); getErr == nil && existing != nil {
			return existing, false, nil
		}
		return nil, false, fmt.Errorf("enqueue job failed: %w", err)
	}

	id, _ := res.LastInsertId()
	return &Job{
		ID:             id,
		IdempotencyKey: idempKey,
		TaskType:       taskType,
		Model:          "gemini-4-hydrogen-medium",
		Effort:         effort,
		Payload:        payload,
		Status:         JobStatusPending,
		CreatedAt:      nowStr,
	}, true, nil
}

func (m *DBManager) getJobByIdempotencyKeyLocked(key string) (*Job, error) {
	var j Job
	err := m.BrainDB.QueryRow(`
		SELECT id, idempotency_key, task_type, model, effort, payload, status, worker_id, retries, output_json, report_path, tokens_used, created_at, finished_at
		FROM jobs WHERE idempotency_key = ?
	`, key).Scan(
		&j.ID, &j.IdempotencyKey, &j.TaskType, &j.Model, &j.Effort, &j.Payload,
		&j.Status, &j.WorkerID, &j.Retries, &j.OutputJSON, &j.ReportPath, &j.TokensUsed,
		&j.CreatedAt, &j.FinishedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &j, nil
}

// ClaimNextJob atomically claims the oldest PENDING job using BEGIN IMMEDIATE so concurrent workers never claim the same job.
func (m *DBManager) ClaimNextJob(workerID string) (*Job, error) {
	if err := m.EnsureInitialized(); err != nil {
		return nil, err
	}

	m.jobsMu.Lock()
	defer m.jobsMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, err := m.BrainDB.Conn(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to acquire sqlite conn: %w", err)
	}
	defer conn.Close()

	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return nil, fmt.Errorf("failed to begin immediate tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		}
	}()

	var j Job
	err = conn.QueryRowContext(ctx, `
		SELECT id, idempotency_key, task_type, model, effort, payload, status, worker_id, retries, output_json, report_path, tokens_used, created_at, finished_at
		FROM jobs
		WHERE status = ?
		ORDER BY id ASC
		LIMIT 1
	`, JobStatusPending).Scan(
		&j.ID, &j.IdempotencyKey, &j.TaskType, &j.Model, &j.Effort, &j.Payload,
		&j.Status, &j.WorkerID, &j.Retries, &j.OutputJSON, &j.ReportPath, &j.TokensUsed,
		&j.CreatedAt, &j.FinishedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("claim select failed: %w", err)
	}

	res, err := conn.ExecContext(ctx, `
		UPDATE jobs SET status = ?, worker_id = ? WHERE id = ? AND status = ?
	`, JobStatusRunning, workerID, j.ID, JobStatusPending)
	if err != nil {
		return nil, fmt.Errorf("claim update failed: %w", err)
	}
	if affected, _ := res.RowsAffected(); affected != 1 {
		return nil, nil
	}

	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return nil, fmt.Errorf("claim commit failed: %w", err)
	}
	committed = true

	j.Status = JobStatusRunning
	j.WorkerID = workerID
	return &j, nil
}

// CompleteJob marks a job DONE and records its compressed output, report path, and tokens used.
func (m *DBManager) CompleteJob(jobID int64, outputJSON, reportPath string, tokensUsed int) error {
	if err := m.EnsureInitialized(); err != nil {
		return err
	}
	m.jobsMu.Lock()
	defer m.jobsMu.Unlock()

	nowStr := time.Now().UTC().Format(time.RFC3339)
	_, err := m.BrainDB.Exec(`
		UPDATE jobs
		SET status = ?, output_json = ?, report_path = ?, tokens_used = ?, finished_at = ?
		WHERE id = ?
	`, JobStatusDone, outputJSON, reportPath, tokensUsed, nowStr, jobID)
	return err
}

// FailJob increments retries (max_retries = 2) and records error_sig in circuit_breaker (1-hour cooldown once fail_count >= 2).
func (m *DBManager) FailJob(jobID int64, errorSig, outputJSON string) error {
	if err := m.EnsureInitialized(); err != nil {
		return err
	}
	m.jobsMu.Lock()
	defer m.jobsMu.Unlock()

	var currentRetries int
	if err := m.BrainDB.QueryRow(`SELECT retries FROM jobs WHERE id = ?`, jobID).Scan(&currentRetries); err != nil {
		return fmt.Errorf("lookup job %d failed: %w", jobID, err)
	}

	newRetries := currentRetries + 1
	newStatus := JobStatusPending
	finishedAt := ""
	if newRetries >= MaxJobRetries {
		newStatus = JobStatusFailed
		finishedAt = time.Now().UTC().Format(time.RFC3339)
	}

	if _, err := m.BrainDB.Exec(`
		UPDATE jobs
		SET status = ?, retries = ?, output_json = ?, worker_id = '', finished_at = ?
		WHERE id = ?
	`, newStatus, newRetries, outputJSON, finishedAt, jobID); err != nil {
		return fmt.Errorf("update failed job %d: %w", jobID, err)
	}

	if strings.TrimSpace(errorSig) != "" {
		if err := m.recordCircuitBreakerFailureLocked(errorSig); err != nil {
			return err
		}
	}
	return nil
}

func (m *DBManager) recordCircuitBreakerFailureLocked(errorSig string) error {
	var failCount int
	err := m.BrainDB.QueryRow(`SELECT fail_count FROM circuit_breaker WHERE error_sig = ?`, errorSig).Scan(&failCount)
	if errors.Is(err, sql.ErrNoRows) {
		_, insErr := m.BrainDB.Exec(`
			INSERT INTO circuit_breaker (error_sig, fail_count, cooldown_until) VALUES (?, 1, '')
		`, errorSig)
		return insErr
	}
	if err != nil {
		return err
	}

	newCount := failCount + 1
	cooldownUntil := ""
	if newCount >= MaxJobRetries {
		cooldownUntil = time.Now().UTC().Add(CircuitBreakerCooldown).Format(time.RFC3339)
	}
	_, err = m.BrainDB.Exec(`
		UPDATE circuit_breaker SET fail_count = ?, cooldown_until = ? WHERE error_sig = ?
	`, newCount, cooldownUntil, errorSig)
	return err
}

// IsCircuitOpen returns true if errorSig is currently inside its 1-hour cooldown window.
func (m *DBManager) IsCircuitOpen(errorSig string) (bool, string, error) {
	if err := m.EnsureInitialized(); err != nil {
		return false, "", err
	}
	var cooldownUntil string
	err := m.BrainDB.QueryRow(`SELECT cooldown_until FROM circuit_breaker WHERE error_sig = ?`, errorSig).Scan(&cooldownUntil)
	if errors.Is(err, sql.ErrNoRows) || cooldownUntil == "" {
		return false, "", nil
	}
	if err != nil {
		return false, "", err
	}
	t, parseErr := time.Parse(time.RFC3339, cooldownUntil)
	if parseErr != nil {
		return false, "", nil
	}
	if time.Now().UTC().Before(t) {
		return true, cooldownUntil, nil
	}
	return false, "", nil
}

// ListRecentJobs returns up to limit recent jobs ordered newest first.
func (m *DBManager) ListRecentJobs(limit int) ([]Job, error) {
	if err := m.EnsureInitialized(); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 20
	}
	rows, err := m.BrainDB.Query(`
		SELECT id, idempotency_key, task_type, model, effort, payload, status, worker_id, retries, output_json, report_path, tokens_used, created_at, finished_at
		FROM jobs
		ORDER BY id DESC
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var jobs []Job
	for rows.Next() {
		var j Job
		if err := rows.Scan(
			&j.ID, &j.IdempotencyKey, &j.TaskType, &j.Model, &j.Effort, &j.Payload,
			&j.Status, &j.WorkerID, &j.Retries, &j.OutputJSON, &j.ReportPath, &j.TokensUsed,
			&j.CreatedAt, &j.FinishedAt,
		); err != nil {
			return nil, err
		}
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}

// TodayISTBoundsUTC returns the [start, end) UTC RFC3339 boundaries for the current IST calendar day.
func TodayISTBoundsUTC(now time.Time) (string, string) {
	nowIST := now.In(istLocation)
	istStart := time.Date(nowIST.Year(), nowIST.Month(), nowIST.Day(), 0, 0, 0, 0, istLocation)
	return istStart.UTC().Format(time.RFC3339), istStart.Add(24 * time.Hour).UTC().Format(time.RFC3339)
}

// GetQueueStats returns job counts by status, active circuit breakers, and today's total tokens used.
func (m *DBManager) GetQueueStats() (*QueueStats, error) {
	if err := m.EnsureInitialized(); err != nil {
		return nil, err
	}

	stats := &QueueStats{
		CountsByStatus: map[string]int{
			JobStatusPending:     0,
			JobStatusRunning:     0,
			JobStatusDone:        0,
			JobStatusFailed:      0,
			JobStatusQuarantined: 0,
		},
		ActiveBreakers: []CircuitBreakerEntry{},
	}

	rows, err := m.BrainDB.Query(`SELECT status, COUNT(*) FROM jobs GROUP BY status`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var st string
		var cnt int
		if err := rows.Scan(&st, &cnt); err == nil {
			stats.CountsByStatus[st] = cnt
			stats.TotalJobs += cnt
		}
	}
	rows.Close()

	nowUTC := time.Now().UTC()
	cbRows, err := m.BrainDB.Query(`SELECT error_sig, fail_count, cooldown_until FROM circuit_breaker WHERE cooldown_until != ''`)
	if err == nil {
		for cbRows.Next() {
			var cb CircuitBreakerEntry
			if err := cbRows.Scan(&cb.ErrorSig, &cb.FailCount, &cb.CooldownUntil); err == nil {
				if t, parseErr := time.Parse(time.RFC3339, cb.CooldownUntil); parseErr == nil && nowUTC.Before(t) {
					stats.ActiveBreakers = append(stats.ActiveBreakers, cb)
				}
			}
		}
		cbRows.Close()
	}

	ledgerTokens, _ := m.GetTodayTotalTokens("")
	var jobTokens int
	utcStart, utcEnd := TodayISTBoundsUTC(time.Now())
	_ = m.BrainDB.QueryRow(`SELECT COALESCE(SUM(tokens_used), 0) FROM jobs WHERE created_at >= ? AND created_at < ?`, utcStart, utcEnd).Scan(&jobTokens)
	stats.TodayTokensUsed = ledgerTokens + jobTokens

	return stats, nil
}

// GetStatsSince returns unified all-time token totals alongside the slice starting at sinceUTC.
func (m *DBManager) GetStatsSince(sinceUTC time.Time) (*SinceStats, error) {
	if err := m.EnsureInitialized(); err != nil {
		return nil, err
	}
	sinceUTC = sinceUTC.UTC()
	sinceRFC := sinceUTC.Format(time.RFC3339)
	sinceSQL := sinceUTC.Format("2006-01-02 15:04:05")

	out := &SinceStats{
		SinceUTC:   sinceRFC,
		ByTaskType: []TaskTypeSlice{},
	}

	_ = m.BrainDB.QueryRow(`SELECT COUNT(*), COALESCE(SUM(tokens_used), 0) FROM jobs`).Scan(&out.AllTimeJobs, &out.AllTimeJobTokens)
	_ = m.BrainDB.QueryRow(`SELECT COUNT(*), COALESCE(SUM(total_tokens), 0) FROM token_ledger`).Scan(&out.AllTimeLedgerReqs, &out.AllTimeLedgerTokens)

	rows, err := m.BrainDB.Query(`
		SELECT task_type,
		       COUNT(*),
		       SUM(CASE WHEN status = 'DONE' THEN 1 ELSE 0 END),
		       SUM(CASE WHEN status = 'FAILED' OR status = 'QUARANTINED' THEN 1 ELSE 0 END),
		       COALESCE(SUM(tokens_used), 0)
		FROM jobs
		WHERE created_at >= ?
		GROUP BY task_type
		ORDER BY task_type ASC
	`, sinceRFC)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var s TaskTypeSlice
		if err := rows.Scan(&s.TaskType, &s.Count, &s.Done, &s.Failed, &s.TokensUsed); err == nil {
			out.ByTaskType = append(out.ByTaskType, s)
			out.SliceJobs += s.Count
			out.SliceJobTokens += s.TokensUsed
		}
	}

	_ = m.BrainDB.QueryRow(`
		SELECT COUNT(*), COALESCE(SUM(total_tokens), 0)
		FROM token_ledger
		WHERE timestamp >= ?
	`, sinceSQL).Scan(&out.SliceLedgerReqs, &out.SliceLedgerTokens)

	return out, nil
}
