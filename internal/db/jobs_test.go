package db

import (
	"fmt"
	"os"
	"sync"
	"testing"
	"time"
)

func TestJobsWALConcurrencyAndDeduplication(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "pihux_jobs_test_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	mgr, err := NewDBManager(tmpDir)
	if err != nil {
		t.Fatalf("NewDBManager failed: %v", err)
	}
	defer mgr.Close()

	// Verify WAL mode on brain.db
	var journalMode string
	if err := mgr.BrainDB.QueryRow("PRAGMA journal_mode;").Scan(&journalMode); err != nil {
		t.Fatalf("PRAGMA journal_mode failed: %v", err)
	}
	if journalMode != "wal" {
		t.Fatalf("expected wal journal_mode, got %q", journalMode)
	}

	// Idempotency deduplication
	j1, created1, err := mgr.EnqueueJob("shell", "echo hello", "low", false)
	if err != nil || !created1 {
		t.Fatalf("first EnqueueJob failed: created=%v err=%v", created1, err)
	}
	j2, created2, err := mgr.EnqueueJob("shell", "echo hello", "low", false)
	if err != nil || created2 || j2.ID != j1.ID {
		t.Fatalf("expected deduplicated job %d, got created=%v id=%d err=%v", j1.ID, created2, j2.ID, err)
	}

	// Force flag creates a new job
	j3, created3, err := mgr.EnqueueJob("shell", "echo hello", "low", true)
	if err != nil || !created3 || j3.ID == j1.ID {
		t.Fatalf("expected forced new job, got created=%v id=%d err=%v", created3, j3.ID, err)
	}

	// Enqueue 8 more unique jobs (total 10 pending)
	for i := 0; i < 8; i++ {
		if _, created, err := mgr.EnqueueJob("shell", fmt.Sprintf("echo task_%d", i), "medium", false); err != nil || !created {
			t.Fatalf("EnqueueJob %d failed: created=%v err=%v", i, created, err)
		}
	}

	// 4 concurrent workers claiming 10 parallel jobs without SQLITE_BUSY or duplicates
	var mu sync.Mutex
	claimed := make(map[int64]string)
	var wg sync.WaitGroup
	for w := 1; w <= 4; w++ {
		workerID := fmt.Sprintf("worker-%d", w)
		wg.Add(1)
		go func(wid string) {
			defer wg.Done()
			for {
				job, err := mgr.ClaimNextJob(wid)
				if err != nil {
					t.Errorf("worker %s ClaimNextJob error: %v", wid, err)
					return
				}
				if job == nil {
					return
				}
				mu.Lock()
				if prev, exists := claimed[job.ID]; exists {
					t.Errorf("duplicate claim on job %d by %s (already claimed by %s)", job.ID, wid, prev)
				}
				claimed[job.ID] = wid
				mu.Unlock()
				if err := mgr.CompleteJob(job.ID, `{"ok":true}`, "", 0); err != nil {
					t.Errorf("CompleteJob %d failed: %v", job.ID, err)
				}
			}
		}(workerID)
	}
	wg.Wait()

	if len(claimed) != 10 {
		t.Fatalf("expected 10 unique claimed jobs, got %d", len(claimed))
	}
}

func TestCircuitBreakerRetryCapAndCooldown(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "pihux_cb_test_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	mgr, err := NewDBManager(tmpDir)
	if err != nil {
		t.Fatalf("NewDBManager failed: %v", err)
	}
	defer mgr.Close()

	job, _, err := mgr.EnqueueJob("shell", "exit 1", "low", false)
	if err != nil {
		t.Fatalf("EnqueueJob failed: %v", err)
	}

	errSig := "shell:deadbeef"
	// Failure 1 -> retries=1, back to PENDING, circuit still closed
	if _, err := mgr.ClaimNextJob("worker-1"); err != nil {
		t.Fatalf("ClaimNextJob 1 failed: %v", err)
	}
	if err := mgr.FailJob(job.ID, errSig, `{"exit_code":1}`); err != nil {
		t.Fatalf("FailJob 1 failed: %v", err)
	}
	open, _, err := mgr.IsCircuitOpen(errSig)
	if err != nil || open {
		t.Fatalf("expected circuit closed after 1 failure, got open=%v err=%v", open, err)
	}

	// Failure 2 -> retries=2 (max_retries), status=FAILED, circuit open for 1h
	if _, err := mgr.ClaimNextJob("worker-2"); err != nil {
		t.Fatalf("ClaimNextJob 2 failed: %v", err)
	}
	if err := mgr.FailJob(job.ID, errSig, `{"exit_code":1}`); err != nil {
		t.Fatalf("FailJob 2 failed: %v", err)
	}
	open, until, err := mgr.IsCircuitOpen(errSig)
	if err != nil || !open || until == "" {
		t.Fatalf("expected circuit open after 2 failures, got open=%v until=%q err=%v", open, until, err)
	}

	stats, err := mgr.GetQueueStats()
	if err != nil {
		t.Fatalf("GetQueueStats failed: %v", err)
	}
	if stats.CountsByStatus[JobStatusFailed] != 1 || len(stats.ActiveBreakers) != 1 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
}

func TestGetStatsSincePreservesHistoryAndSlicesFreshWindow(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "pihux_since_test_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	mgr, err := NewDBManager(tmpDir)
	if err != nil {
		t.Fatalf("NewDBManager failed: %v", err)
	}
	defer mgr.Close()

	// Insert 1 historical job before cutoff and 1 fresh job after cutoff
	cutoff := time.Now().UTC().Add(1 * time.Hour)
	jOld, _, err := mgr.EnqueueJob("agent", "old prompt", "low", false)
	if err != nil {
		t.Fatalf("EnqueueJob old failed: %v", err)
	}
	_ = mgr.CompleteJob(jOld.ID, `{}`, "", 500)

	jNew, _, err := mgr.EnqueueJob("agent", "fresh prompt", "medium", false)
	if err != nil {
		t.Fatalf("EnqueueJob new failed: %v", err)
	}
	_, _ = mgr.BrainDB.Exec(`UPDATE jobs SET created_at = ? WHERE id = ?`, cutoff.Add(5*time.Minute).Format(time.RFC3339), jNew.ID)
	_ = mgr.CompleteJob(jNew.ID, `{}`, "", 250)

	s, err := mgr.GetStatsSince(cutoff)
	if err != nil {
		t.Fatalf("GetStatsSince failed: %v", err)
	}
	if s.AllTimeJobs != 2 || s.AllTimeJobTokens != 750 {
		t.Fatalf("expected all-time 2 jobs / 750 tokens, got %+v", s)
	}
	if s.SliceJobs != 1 || s.SliceJobTokens != 250 {
		t.Fatalf("expected slice 1 job / 250 tokens, got %+v", s)
	}
}

func TestTodayISTBoundsUTCAcrossMidnightBoundary(t *testing.T) {
	// 00:30 IST on 2026-11-29 is 2026-11-28T19:00:00Z in UTC
	ist0030 := time.Date(2026, 11, 29, 0, 30, 0, 0, istLocation)
	startStr, endStr := TodayISTBoundsUTC(ist0030)
	if startStr != "2026-11-28T18:30:00Z" || endStr != "2026-11-29T18:30:00Z" {
		t.Fatalf("unexpected UTC bounds for 00:30 IST: start=%s end=%s", startStr, endStr)
	}

	tmpDir := t.TempDir()
	mgr, err := NewDBManager(tmpDir)
	if err != nil {
		t.Fatalf("NewDBManager failed: %v", err)
	}
	defer mgr.Close()

	// Insert a job whose created_at falls inside today's IST window (e.g. start + 5m)
	nowStart, _ := TodayISTBoundsUTC(time.Now())
	startT, _ := time.Parse(time.RFC3339, nowStart)
	j, _, err := mgr.EnqueueJob("agent", "ist midnight job", "low", false)
	if err != nil {
		t.Fatalf("EnqueueJob failed: %v", err)
	}
	_, _ = mgr.BrainDB.Exec(`UPDATE jobs SET created_at = ? WHERE id = ?`, startT.Add(5*time.Minute).Format(time.RFC3339), j.ID)
	_ = mgr.CompleteJob(j.ID, `{}`, "", 321)

	stats, err := mgr.GetQueueStats()
	if err != nil {
		t.Fatalf("GetQueueStats failed: %v", err)
	}
	if stats.TodayTokensUsed != 321 {
		t.Fatalf("expected TodayTokensUsed=321 across IST midnight UTC boundary, got %d", stats.TodayTokensUsed)
	}
}
