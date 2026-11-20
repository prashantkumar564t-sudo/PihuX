package indexer

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"pihux/internal/db"
)

func TestIndexerLifecycle(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "pihux_indexer_test_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	dbMgr, err := db.NewDBManager(tmpDir)
	if err != nil {
		t.Fatalf("Failed to create DBManager: %v", err)
	}
	defer dbMgr.Close()

	idx, err := NewIndexer(dbMgr, "")
	if err != nil {
		t.Fatalf("Failed to create Indexer: %v", err)
	}

	// Create dummy test files
	projDir := filepath.Join(tmpDir, "sample_project")
	_ = os.MkdirAll(projDir, 0755)

	mainGo := filepath.Join(projDir, "main.go")
	_ = os.WriteFile(mainGo, []byte("package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"PihuX High Speed\")\n}\n"), 0644)

	notesMd := filepath.Join(projDir, "notes.md")
	_ = os.WriteFile(notesMd, []byte("# Telegram Alert Integration\nThis module delivers telegram alert messages to users.\n"), 0644)

	// Noise directory that must be skipped
	gitDir := filepath.Join(projDir, ".git")
	_ = os.MkdirAll(gitDir, 0755)
	_ = os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("ref: refs/heads/main\n"), 0644)

	// 1. Initial Indexing
	ctx := context.Background()
	report, err := idx.IndexDirectories(ctx, []string{projDir})
	if err != nil {
		t.Fatalf("IndexDirectories failed: %v", err)
	}

	if report.TotalIndexed < 2 {
		t.Errorf("Expected at least 2 indexed files, got %d", report.TotalIndexed)
	}

	// 2. Incremental Indexing (should skip unchanged files)
	report2, err := idx.IndexDirectories(ctx, []string{projDir})
	if err != nil {
		t.Fatalf("Second IndexDirectories failed: %v", err)
	}
	if report2.TotalSkipped < 2 {
		t.Errorf("Expected at least 2 skipped files on incremental run, got %d", report2.TotalSkipped)
	}

	// 3. Search Tier 1: FTS5 BM25 match
	res, err := idx.Search(ctx, "telegram alert", 5)
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	if len(res.Hits) == 0 {
		t.Fatalf("Expected at least 1 hit for 'telegram alert', got 0")
	}
	if res.Tier != "fts5_file" {
		t.Errorf("Expected tier 'fts5_file', got %s", res.Tier)
	}
	if res.Hits[0].Filename != "notes.md" {
		t.Errorf("Expected top hit notes.md, got %s", res.Hits[0].Filename)
	}

	// 4. Verify session state updated with top hit
	st, err := dbMgr.GetSessionState()
	if err != nil {
		t.Fatalf("GetSessionState failed: %v", err)
	}
	if st.LastFile != res.Hits[0].Path {
		t.Errorf("Expected session_state.last_file=%s, got %s", res.Hits[0].Path, st.LastFile)
	}
}
