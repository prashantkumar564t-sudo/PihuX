package db

import (
	"os"
	"testing"
	"time"
)

func TestDBManagerLifecycle(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "pihux_db_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	mgr, err := NewDBManager(tmpDir)
	if err != nil {
		t.Fatalf("NewDBManager failed: %v", err)
	}
	defer mgr.Close()

	// Verify PRAGMAs
	var mmapSize int64
	if err := mgr.InboundDB.QueryRow("PRAGMA mmap_size;").Scan(&mmapSize); err != nil {
		t.Fatalf("query mmap_size failed: %v", err)
	}
	if mmapSize < 268435456 {
		t.Logf("mmap_size is %d", mmapSize)
	}

	// 1. Test Inbound Enqueue & Atomic Fetch with Lease
	id, err := mgr.EnqueueInbound("{\"task\":\"test_payload\"}")
	if err != nil {
		t.Fatalf("EnqueueInbound failed: %v", err)
	}
	if id <= 0 {
		t.Fatalf("expected positive id, got %d", id)
	}

	// Test idempotency: inserting exact same payload should return existing ID
	dupID, err := mgr.EnqueueInbound("{\"task\":\"test_payload\"}")
	if err != nil {
		t.Fatalf("EnqueueInbound duplicate failed: %v", err)
	}
	if dupID != id {
		t.Fatalf("expected duplicate id %d, got %d", id, dupID)
	}

	item, err := mgr.FetchNextInboundAtomic()
	if err != nil {
		t.Fatalf("FetchNextInboundAtomic failed: %v", err)
	}
	if item == nil || item.ID != id || item.Status != "processing" {
		t.Fatalf("unexpected item fetched: %+v", item)
	}
	if item.LeaseExpiresAt <= time.Now().UnixMilli() {
		t.Fatalf("expected future lease expiration, got %d", item.LeaseExpiresAt)
	}
	if item.RetryCount != 1 {
		t.Fatalf("expected retry_count 1, got %d", item.RetryCount)
	}

	// Test RenewTaskLease
	err = mgr.RenewTaskLease(id, "default_worker", 60*time.Second)
	if err != nil {
		t.Fatalf("RenewTaskLease failed: %v", err)
	}

	// Second fetch should return nil (no pending items)
	emptyItem, err := mgr.FetchNextInboundAtomic()
	if err != nil {
		t.Fatalf("FetchNextInboundAtomic 2nd call failed: %v", err)
	}
	if emptyItem != nil {
		t.Fatalf("expected nil item, got %+v", emptyItem)
	}

	if err := mgr.CompleteInbound(id, "completed"); err != nil {
		t.Fatalf("CompleteInbound failed: %v", err)
	}

	// 2. Test Outbound Enqueue
	outID, err := mgr.EnqueueOutbound("task_123", "{\"status\":\"ok\"}")
	if err != nil {
		t.Fatalf("EnqueueOutbound failed: %v", err)
	}
	if outID <= 0 {
		t.Fatalf("expected positive outID, got %d", outID)
	}

	// 3. Test Brain FTS5 Search
	starter := []Recipe{
		{
			Name:            "notebooklm_pipeline",
			TriggerKeywords: "notebooklm audio podcast summarize documents research notes",
			ExecutionSteps:  "1. Extract text\n2. Prepare markdown brief\n3. Export to NotebookLM",
			Metadata:        "{\"category\":\"research\"}",
		},
		{
			Name:            "downloads_cleaner",
			TriggerKeywords: "downloads clean organize tidy files folders sort",
			ExecutionSteps:  "1. Locate downloads\n2. Run organizer",
			Metadata:        "{\"category\":\"utility\"}",
		},
	}

	if err := mgr.SeedStarterRecipes(starter); err != nil {
		t.Fatalf("SeedStarterRecipes failed: %v", err)
	}

	// BM25 Search
	matches, err := mgr.SearchRecipesFTS("podcast notes", 3)
	if err != nil {
		t.Fatalf("SearchRecipesFTS failed: %v", err)
	}
	if len(matches) == 0 {
		t.Fatalf("expected at least 1 match for podcast notes")
	}
	if matches[0].Name != "notebooklm_pipeline" {
		t.Fatalf("expected notebooklm_pipeline top match, got %s", matches[0].Name)
	}
}

func TestZombieTaskReclamation(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "pihux_zombie_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	mgr, err := NewDBManager(tmpDir)
	if err != nil {
		t.Fatalf("NewDBManager failed: %v", err)
	}
	defer mgr.Close()

	// Insert task with expired lease and retry_count = 1
	pastMs := time.Now().Add(-10 * time.Second).UnixMilli()
	res, err := mgr.InboundDB.Exec(
		"INSERT INTO inbound_queue (payload, status, lease_holder, lease_expires_at, retry_count) VALUES ('task_retry', 'processing', 'worker_old', ?, 1)",
		pastMs,
	)
	if err != nil {
		t.Fatalf("insert failed: %v", err)
	}
	id1, _ := res.LastInsertId()

	// Insert task with expired lease and retry_count = 3 (exhausted)
	res2, err := mgr.InboundDB.Exec(
		"INSERT INTO inbound_queue (payload, status, lease_holder, lease_expires_at, retry_count) VALUES ('task_exhausted', 'processing', 'worker_old', ?, 3)",
		pastMs,
	)
	if err != nil {
		t.Fatalf("insert failed: %v", err)
	}
	id2, _ := res2.LastInsertId()

	// Reclaim with maxRetries=3
	count, err := mgr.ReclaimZombieTasks(3)
	if err != nil {
		t.Fatalf("ReclaimZombieTasks failed: %v", err)
	}
	if count < 2 {
		t.Fatalf("expected at least 2 tasks reclaimed, got %d", count)
	}

	// Check id1: should be reset to 'pending'
	var status1 string
	_ = mgr.InboundDB.QueryRow("SELECT status FROM inbound_queue WHERE id = ?", id1).Scan(&status1)
	if status1 != "pending" {
		t.Fatalf("expected status 'pending' for id1, got '%s'", status1)
	}

	// Check id2: should be 'FAILED_DEAD'
	var status2 string
	_ = mgr.InboundDB.QueryRow("SELECT status FROM inbound_queue WHERE id = ?", id2).Scan(&status2)
	if status2 != "FAILED_DEAD" {
		t.Fatalf("expected status 'FAILED_DEAD' for id2, got '%s'", status2)
	}
}

func TestRecipe3StrikeQuarantine(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "pihux_quarantine_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	mgr, err := NewDBManager(tmpDir)
	if err != nil {
		t.Fatalf("NewDBManager failed: %v", err)
	}
	defer mgr.Close()

	r := Recipe{
		Name:            "flaky_recipe",
		TriggerKeywords: "flaky test fragile unreliable",
		ExecutionSteps:  "step 1",
	}
	if err := mgr.UpsertRecipe(r); err != nil {
		t.Fatalf("UpsertRecipe failed: %v", err)
	}

	// Strike 1
	q1, err := mgr.RecordRecipeFailure("flaky_recipe")
	if err != nil || q1 {
		t.Fatalf("expected not quarantined on strike 1: %v, %v", err, q1)
	}

	// Strike 2
	q2, err := mgr.RecordRecipeFailure("flaky_recipe")
	if err != nil || q2 {
		t.Fatalf("expected not quarantined on strike 2: %v, %v", err, q2)
	}

	// Search should still find it before 3rd strike
	matches, _ := mgr.SearchRecipesFTS("flaky", 1)
	if len(matches) == 0 {
		t.Fatalf("expected match before 3rd strike")
	}

	// Strike 3 (Quarantined!)
	q3, err := mgr.RecordRecipeFailure("flaky_recipe")
	if err != nil || !q3 {
		t.Fatalf("expected quarantined on strike 3: %v, %v", err, q3)
	}

	// Search MUST NOT find it now
	matchesAfter, _ := mgr.SearchRecipesFTS("flaky", 1)
	if len(matchesAfter) != 0 {
		t.Fatalf("expected 0 matches for quarantined recipe, got %d", len(matchesAfter))
	}

	// Reset recipe
	if err := mgr.ResetRecipeFailure("flaky_recipe"); err != nil {
		t.Fatalf("ResetRecipeFailure failed: %v", err)
	}
	matchesReset, _ := mgr.SearchRecipesFTS("flaky", 1)
	if len(matchesReset) == 0 {
		t.Fatalf("expected recipe to be restored after reset")
	}
}

func TestSessionStateEntityFrame(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "pihux_session_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	mgr, err := NewDBManager(tmpDir)
	if err != nil {
		t.Fatalf("NewDBManager failed: %v", err)
	}
	defer mgr.Close()

	if err := mgr.UpdateSessionState("report.pdf", "https://example.com/doc", "downloads_cleaner"); err != nil {
		t.Fatalf("UpdateSessionState failed: %v", err)
	}

	frame, err := mgr.FormatEntityFrame()
	if err != nil {
		t.Fatalf("FormatEntityFrame failed: %v", err)
	}
	expected := "Frame: file=report.pdf url=https://example.com/doc recipe=downloads_cleaner"
	if frame != expected {
		t.Fatalf("expected '%s', got '%s'", expected, frame)
	}
}

func TestToolReceipts(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "pihux_receipt_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	mgr, err := NewDBManager(tmpDir)
	if err != nil {
		t.Fatalf("NewDBManager failed: %v", err)
	}
	defer mgr.Close()

	rcpt := &ToolReceipt{
		ReceiptID:  "rcpt_test_001",
		TaskID:     "task_99",
		Action:     "file_delete",
		Target:     "~/.pihux/workspace/junk.txt",
		Tier:       3,
		Approved:   true,
		ParamsHash: ComputeSHA256("{\"path\":\"junk.txt\"}"),
		Signature:  ComputeSHA256("secret_sig"),
	}

	if err := mgr.LogToolReceipt(rcpt); err != nil {
		t.Fatalf("LogToolReceipt failed: %v", err)
	}

	fetched, err := mgr.GetToolReceipt("rcpt_test_001")
	if err != nil {
		t.Fatalf("GetToolReceipt failed: %v", err)
	}
	if fetched == nil || fetched.Action != "file_delete" || !fetched.Approved {
		t.Fatalf("unexpected fetched receipt: %+v", fetched)
	}
}

func TestTokenLedger(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "pihux_ledger_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	mgr, err := NewDBManager(tmpDir)
	if err != nil {
		t.Fatalf("NewDBManager failed: %v", err)
	}
	defer mgr.Close()

	// 1. Log Zero-Token SOP
	err = mgr.RecordTokenUsage(TokenRecord{
		Mode:         "sop",
		Model:        "zero-token-gate",
		QueryPreview: "system health",
		PromptTokens: 0,
		OutputTokens: 0,
		TotalTokens:  0,
		LatencyMs:    2,
	})
	if err != nil {
		t.Fatalf("RecordTokenUsage failed: %v", err)
	}

	// 2. Log Gemini query with tokens
	err = mgr.RecordTokenUsage(TokenRecord{
		Mode:         "gemini",
		Model:        "gemini-1.5-flash",
		QueryPreview: "plan trip",
		PromptTokens: 30,
		OutputTokens: 15,
		TotalTokens:  45,
		LatencyMs:    450,
	})
	if err != nil {
		t.Fatalf("RecordTokenUsage failed: %v", err)
	}

	today := CurrentDateIST()
	stats, err := mgr.GetDailyStats(today)
	if err != nil {
		t.Fatalf("GetDailyStats failed: %v", err)
	}
	if stats.TotalTokens != 45 {
		t.Fatalf("expected total tokens 45, got %d", stats.TotalTokens)
	}
	if stats.TotalRequests != 2 {
		t.Fatalf("expected 2 requests, got %d", stats.TotalRequests)
	}
	if stats.ZeroTokenRequests != 1 {
		t.Fatalf("expected 1 zero token request, got %d", stats.ZeroTokenRequests)
	}
	if stats.SavingsRatioPercent != 50.0 {
		t.Fatalf("expected 50%% savings ratio, got %f", stats.SavingsRatioPercent)
	}

	// 7 days breakdown
	history, err := mgr.GetLast7DaysStats()
	if err != nil || len(history) == 0 {
		t.Fatalf("GetLast7DaysStats failed: %v", err)
	}

	// Top 5 queries
	top, err := mgr.GetTop5HighestTokenQueries()
	if err != nil || len(top) == 0 {
		t.Fatalf("GetTop5HighestTokenQueries failed: %v", err)
	}
	if top[0].TotalTokens != 45 {
		t.Fatalf("expected top query to have 45 tokens, got %d", top[0].TotalTokens)
	}
}
