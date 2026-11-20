package indexer

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestStreamSearchLargeFile(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "pihux_stream_test_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	logPath := filepath.Join(tmpDir, "server.log")
	f, err := os.Create(logPath)
	if err != nil {
		t.Fatalf("Failed to create file: %v", err)
	}

	// Write 500 lines with a few target ERROR lines
	for i := 1; i <= 500; i++ {
		if i == 42 {
			_, _ = f.WriteString(fmt.Sprintf("[%d] 2026-11-20 ERROR Database connection pool exhausted\n", i))
		} else if i == 250 {
			_, _ = f.WriteString(fmt.Sprintf("[%d] 2026-11-20 ERROR Timeout connecting to Delta Exchange API\n", i))
		} else {
			_, _ = f.WriteString(fmt.Sprintf("[%d] 2026-11-20 INFO Routine health heartbeat normal\n", i))
		}
	}
	_ = f.Close()

	matches, err := StreamSearchLargeFile(logPath, "ERROR", 10)
	if err != nil {
		t.Fatalf("StreamSearchLargeFile failed: %v", err)
	}

	if len(matches) != 2 {
		t.Fatalf("Expected 2 matches, got %d", len(matches))
	}

	if matches[0].LineNumber != 42 || matches[1].LineNumber != 250 {
		t.Errorf("Unexpected matched line numbers: %+v", matches)
	}
}
