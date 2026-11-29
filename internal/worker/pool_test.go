package worker

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"pihux/internal/db"
)

func TestPoolExecutesFourParallelShellJobs(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "pihux_worker_test_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	mgr, err := db.NewDBManager(tmpDir)
	if err != nil {
		t.Fatalf("NewDBManager failed: %v", err)
	}
	defer mgr.Close()

	for i := 1; i <= 4; i++ {
		_, created, err := mgr.EnqueueJob("shell", fmt.Sprintf("echo pihux_job_%d", i), "low", false)
		if err != nil || !created {
			t.Fatalf("EnqueueJob %d failed: created=%v err=%v", i, created, err)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pool := NewPool(mgr, PoolConfig{
		Workers:      4,
		PollInterval: 30 * time.Millisecond,
		JobTimeout:   10 * time.Second,
	})
	pool.Start(ctx)

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		stats, err := mgr.GetQueueStats()
		if err == nil && stats.CountsByStatus[db.JobStatusDone] == 4 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	cancel()
	pool.Wait()

	stats, err := mgr.GetQueueStats()
	if err != nil {
		t.Fatalf("GetQueueStats failed: %v", err)
	}
	if stats.CountsByStatus[db.JobStatusDone] != 4 {
		t.Fatalf("expected 4 DONE jobs, got %+v", stats.CountsByStatus)
	}
}

func TestPoolAgentPlaceholderError(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "pihux_worker_agent_test_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	mgr, err := db.NewDBManager(tmpDir)
	if err != nil {
		t.Fatalf("NewDBManager failed: %v", err)
	}
	defer mgr.Close()

	_, _, err = mgr.EnqueueJob("agent", "test agent prompt", "medium", false)
	if err != nil {
		t.Fatalf("EnqueueJob failed: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pool := NewPool(mgr, PoolConfig{
		Workers:      1,
		PollInterval: 25 * time.Millisecond,
	})
	pool.Start(ctx)

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		stats, err := mgr.GetQueueStats()
		if err == nil && stats.CountsByStatus[db.JobStatusFailed] == 1 {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}

	cancel()
	pool.Wait()

	jobs, err := mgr.ListRecentJobs(5)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("ListRecentJobs failed: len=%d err=%v", len(jobs), err)
	}
	if !strings.Contains(jobs[0].OutputJSON, "agent executor not wired yet (Step 3)") {
		t.Fatalf("expected Step 3 placeholder message, got %s", jobs[0].OutputJSON)
	}
}

func TestTruncateLastLines(t *testing.T) {
	var lines []string
	for i := 1; i <= 30; i++ {
		lines = append(lines, fmt.Sprintf("line-%d", i))
	}
	got := TruncateLastLines(strings.Join(lines, "\n"), 20)
	gotLines := strings.Split(got, "\n")
	if len(gotLines) != 20 {
		t.Fatalf("expected 20 lines, got %d", len(gotLines))
	}
	if gotLines[0] != "line-11" || gotLines[19] != "line-30" {
		t.Fatalf("unexpected boundary lines: first=%s last=%s", gotLines[0], gotLines[19])
	}
}
