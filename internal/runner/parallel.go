package runner

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// ToolTask defines an independent unit of tool work.
type ToolTask struct {
	ID      string
	Name    string
	Execute func(ctx context.Context) (any, error)
}

// ToolResult represents the execution result of a ToolTask.
type ToolResult struct {
	ID       string        `json:"id"`
	Name     string        `json:"name"`
	Output   any           `json:"output,omitempty"`
	Error    error         `json:"error,omitempty"`
	Duration time.Duration `json:"duration"`
	TimedOut bool          `json:"timed_out"`
}

// ExecuteParallelTools executes tasks concurrently using a semaphore worker pool of size concurrency (default 4).
// Each task is bounded by a 10-second watchdog timeout. Results preserve original input ordering.
func ExecuteParallelTools(ctx context.Context, tasks []ToolTask, concurrency int) []ToolResult {
	if concurrency <= 0 {
		concurrency = 4
	}

	results := make([]ToolResult, len(tasks))
	if len(tasks) == 0 {
		return results
	}

	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup

	for i, task := range tasks {
		wg.Add(1)
		idx := i
		t := task

		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				results[idx] = ToolResult{
					ID:       t.ID,
					Name:     t.Name,
					Error:    ctx.Err(),
					TimedOut: true,
				}
				return
			}

			// 10-second per-task watchdog timeout
			taskCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()

			tStart := time.Now()
			type resType struct {
				out any
				err error
			}
			resChan := make(chan resType, 1)

			go func() {
				defer func() {
					if r := recover(); r != nil {
						resChan <- resType{out: nil, err: fmt.Errorf("task panicked: %v", r)}
					}
				}()
				out, err := t.Execute(taskCtx)
				resChan <- resType{out: out, err: err}
			}()

			select {
			case res := <-resChan:
				results[idx] = ToolResult{
					ID:       t.ID,
					Name:     t.Name,
					Output:   res.out,
					Error:    res.err,
					Duration: time.Since(tStart),
				}
			case <-taskCtx.Done():
				results[idx] = ToolResult{
					ID:       t.ID,
					Name:     t.Name,
					Error:    fmt.Errorf("task watchdog timeout (>10s) exceeded"),
					Duration: time.Since(tStart),
					TimedOut: true,
				}
			}
		}()
	}

	wg.Wait()
	return results
}
