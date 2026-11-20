package runner

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"
)

func TestExecuteParallelTools_ConcurrencyAndOrdering(t *testing.T) {
	var activeGoroutines int64
	var maxObserved int64

	tasks := make([]ToolTask, 12)
	for i := 0; i < 12; i++ {
		idx := i
		tasks[i] = ToolTask{
			ID:   fmt.Sprintf("task_%d", idx),
			Name: fmt.Sprintf("Worker %d", idx),
			Execute: func(ctx context.Context) (any, error) {
				curr := atomic.AddInt64(&activeGoroutines, 1)
				// Track peak concurrency
				for {
					old := atomic.LoadInt64(&maxObserved)
					if curr <= old || atomic.CompareAndSwapInt64(&maxObserved, old, curr) {
						break
					}
				}
				time.Sleep(20 * time.Millisecond)
				atomic.AddInt64(&activeGoroutines, -1)
				return fmt.Sprintf("result_%d", idx), nil
			},
		}
	}

	results := ExecuteParallelTools(context.Background(), tasks, 4)

	if len(results) != 12 {
		t.Fatalf("Expected 12 results, got %d", len(results))
	}

	// Verify peak concurrency did not exceed pool size
	if maxObserved > 4 {
		t.Errorf("Concurrency semaphore breached: observed %d concurrent workers (limit: 4)", maxObserved)
	}

	// Verify deterministic result ordering
	for i, res := range results {
		expectedID := fmt.Sprintf("task_%d", i)
		expectedOut := fmt.Sprintf("result_%d", i)
		if res.ID != expectedID || res.Output != expectedOut {
			t.Errorf("Ordering mismatch at index %d: got ID=%s Out=%v, expected ID=%s Out=%s", i, res.ID, res.Output, expectedID, expectedOut)
		}
	}
}

func TestExecuteParallelTools_PanicRecovery(t *testing.T) {
	tasks := []ToolTask{
		{
			ID:   "task_panic",
			Name: "Panic Task",
			Execute: func(ctx context.Context) (any, error) {
				panic("deliberate test panic")
			},
		},
		{
			ID:   "task_normal",
			Name: "Normal Task",
			Execute: func(ctx context.Context) (any, error) {
				return "ok", nil
			},
		},
	}

	results := ExecuteParallelTools(context.Background(), tasks, 2)
	if len(results) != 2 {
		t.Fatalf("Expected 2 results, got %d", len(results))
	}

	if results[0].Error == nil {
		t.Errorf("Expected panic error on task 0, got nil")
	}
	if results[1].Output != "ok" {
		t.Errorf("Expected normal output on task 1, got %v", results[1].Output)
	}
}

func TestExecuteParallelTools_TimeoutWatchdog(t *testing.T) {
	tasks := []ToolTask{
		{
			ID:   "task_slow",
			Name: "Slow Task",
			Execute: func(ctx context.Context) (any, error) {
				select {
				case <-time.After(15 * time.Second):
					return "done", nil
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			},
		},
	}

	// Use an already-cancelled or tight context to verify watchdog
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	results := ExecuteParallelTools(ctx, tasks, 1)
	if len(results) != 1 {
		t.Fatalf("Expected 1 result, got %d", len(results))
	}

	if !results[0].TimedOut && !errors.Is(results[0].Error, context.DeadlineExceeded) {
		t.Errorf("Expected timeout on task, got: %v", results[0].Error)
	}
}
