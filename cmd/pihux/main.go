package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	_ "modernc.org/sqlite"

	"pihux/internal/bridge"
	"pihux/internal/coder"
	"pihux/internal/db"
	"pihux/internal/doctor"
	"pihux/internal/indexer"
	"pihux/internal/router"
	"pihux/internal/rpc"
	"pihux/internal/security"
	"pihux/internal/sop"
	"pihux/internal/worker"
)

//go:embed web/index.html
var webUIHTML []byte

const Banner = `
  ____  _ _           __  __         _  ___  
 |  _ \(_) |__  _   _\ \/ / __   __/ |/ _ \ 
 | |_) | | '_ \| | | |\  /  \ \ / /| | | | |
 |  __/| | | | | |_| |/  \   \ V / | | |_| |
 |_|   |_|_| |_|\__,_/_/\_\   \_/  |_|\___/ 
 PihuX v1.1 - Production Hardened Hybrid Agent (Go + Python RPC + Dual-SQLite)
`

type Orchestrator struct {
	dbMgr     *db.DBManager
	sopGate   *sop.Gate
	router    *router.Router
	rpcClient *rpc.Client
	guard     *security.SecurityGuard
	indexer   *indexer.Indexer
}

func initOrchestrator(dataDir string) (*Orchestrator, error) {
	if dataDir == "" || dataDir == "data" {
		if home, err := os.UserHomeDir(); err == nil {
			pihuxData := filepath.Join(home, ".pihux", "data")
			if _, err := os.Stat(pihuxData); err == nil {
				dataDir = pihuxData
			}
		}
	}
	if dataDir == "" {
		dataDir = filepath.Join(".", "data")
	}

	mgr := db.NewLazyDBManager(dataDir)

	sopGate := sop.NewGate(mgr)
	r := router.NewRouter(&router.RouterConfig{
		DBManager: mgr,
	})

	pythonBin := "python"
	if p, err := os.Stat("/data/data/com.termux/files/usr/bin/python3"); err == nil && !p.IsDir() {
		pythonBin = "/data/data/com.termux/files/usr/bin/python3"
	} else if p, err := os.Stat("/data/data/com.termux/files/usr/bin/python"); err == nil && !p.IsDir() {
		pythonBin = "/data/data/com.termux/files/usr/bin/python"
	}

	workerPath := rpc.FindWorkerScript("")
	rpcClient := rpc.NewClient(pythonBin, workerPath)
	guard := security.NewSecurityGuard("", "")

	fileIndexer, err := indexer.NewIndexer(mgr, os.Getenv("GEMINI_API_KEY"))
	if err != nil {
		log.Printf("[Indexer Warn] Failed to initialize file indexer: %v", err)
	}

	return &Orchestrator{
		dbMgr:     mgr,
		sopGate:   sopGate,
		router:    r,
		rpcClient: rpcClient,
		guard:     guard,
		indexer:   fileIndexer,
	}, nil
}

func (o *Orchestrator) ExecuteQuery(ctx context.Context, query string, interactive bool) (string, error) {
	t0 := time.Now()
	query = strings.TrimSpace(query)
	if query == "" {
		return "Empty query.", nil
	}

	// 1. Deterministic Zero-Token SOP Gate Check (< 5ms cold boot, 0 tokens, no DB overhead)
	if sopRes, ok := o.sopGate.MatchAndExecute(ctx, query); ok {
		sopLatency := time.Since(t0).Milliseconds()
		resBytes, _ := json.MarshalIndent(sopRes, "", "  ")

		// Async token logging so SQLite never blocks fast deterministic responses
		go func() {
			_ = o.dbMgr.RecordTokenUsage(db.TokenRecord{
				DateIST:      db.CurrentDateIST(),
				Mode:         "sop",
				Model:        "zero-token-gate",
				QueryPreview: query,
				PromptTokens: 0,
				OutputTokens: 0,
				TotalTokens:  0,
				LatencyMs:    sopLatency,
			})
		}()

		var outputBody string
		if outStr, ok := sopRes.Data["output"].(string); ok && outStr != "" && (strings.HasPrefix(sopRes.SOPName, "mobile_") || strings.HasPrefix(sopRes.SOPName, "whatsapp_")) {
			outputBody = outStr
		} else {
			outputBody = string(resBytes)
		}
		telemetryFooter := fmt.Sprintf("\n[Route: sop | Tokens: In=0 Out=0 Total=0 | <15ms Cold Boot | %dms]", sopLatency)
		return outputBody + telemetryFooter, nil
	}

	// 2. Inbound Logging with Idempotency Key (Lazily initializes SQLite on first real task)
	inboundID, err := o.dbMgr.EnqueueInbound(query)
	if err != nil {
		log.Printf("[DB Warn] Inbound enqueue error: %v", err)
	}

	// 3. FTS5 BM25 Recipe Search in brain.db (0 tokens)
	matches, _ := o.dbMgr.SearchRecipesFTS(query, 1)
	if len(matches) > 0 && matches[0].Rank < -1.5 { // High relevance match
		ftsLatency := time.Since(t0).Milliseconds()
		recipe := matches[0]
		summary := fmt.Sprintf("[Brain FTS5 Match: %s]\nTrigger Keywords: %s\nSteps:\n%s", recipe.Name, recipe.TriggerKeywords, recipe.ExecutionSteps)

		// Record 0 tokens in token_ledger
		_ = o.dbMgr.RecordTokenUsage(db.TokenRecord{
			DateIST:      db.CurrentDateIST(),
			Mode:         "fts5",
			Model:        "brain-bm25",
			QueryPreview: query,
			PromptTokens: 0,
			OutputTokens: 0,
			TotalTokens:  0,
			LatencyMs:    ftsLatency,
		})

		if inboundID > 0 {
			_ = o.dbMgr.CompleteInbound(inboundID, "completed")
			_, _ = o.dbMgr.EnqueueOutbound(fmt.Sprintf("recipe_%d", inboundID), summary)
		}
		// Update session state entity frame
		_ = o.dbMgr.UpdateSessionState("", "", recipe.Name)

		todayTokens, _ := o.dbMgr.GetTodayTotalTokens("")
		telemetryFooter := fmt.Sprintf("\n[Route: fts5 | Tokens: In=0 Out=0 Total=0 | Today: %d | %dms]", todayTokens, ftsLatency)
		return summary + telemetryFooter, nil
	}

	// 3.5. Intelligent 2-Tier File Hunter (0 tokens for Tier 1 BM25, or Tier 2 Gemini expansion)
	if isFileSearch, searchTarget := isFileSearchQuery(query); isFileSearch && o.indexer != nil {
		fileRes, fileErr := o.indexer.Search(ctx, searchTarget, 10)
		if fileErr == nil && len(fileRes.Hits) > 0 {
			output := formatFileSearchResults(fileRes)
			if inboundID > 0 {
				_ = o.dbMgr.CompleteInbound(inboundID, "completed")
				_, _ = o.dbMgr.EnqueueOutbound(fmt.Sprintf("file_%d", inboundID), output)
			}
			todayTokens, _ := o.dbMgr.GetTodayTotalTokens("")
			telemetryFooter := fmt.Sprintf("\n[Route: %s | Tokens: In=%d Out=%d Total=%d | Today: %d | %dms]",
				fileRes.Tier, fileRes.PromptTokens, fileRes.OutputTokens, fileRes.TotalTokens, todayTokens, fileRes.Duration.Milliseconds())
			return output + telemetryFooter, nil
		}
	}

	// 4. Micro-Prompt Router with Regex Slot-Filling & 60s Circuit Breaker (logs tokens)
	decision, err := o.router.Route(ctx, query)
	if err != nil {
		if inboundID > 0 {
			_ = o.dbMgr.CompleteInbound(inboundID, "failed")
		}
		return "", fmt.Errorf("routing failure: %w", err)
	}

	// 5. Security Path Jail & 3-Tier Risk Gate Authorization
	tier := security.ClassifyAction(decision.Action)
	approved, authErr := o.guard.AuthorizeAction(decision.Action, decision.Target, decision.Params, interactive)

	// Cryptographic tool receipt logged in outbound.db
	taskID := fmt.Sprintf("task_%d", inboundID)
	_, _ = o.guard.LogAndAudit(o.dbMgr, taskID, decision.Action, decision.Target, tier, approved, decision.Params)

	if authErr != nil {
		if inboundID > 0 {
			_ = o.dbMgr.CompleteInbound(inboundID, "rejected_by_security")
		}
		return "", fmt.Errorf("security risk gate rejected action: %w", authErr)
	}

	var executionOutput string

	// 6. Execution based on RouteDecision
	switch decision.Action {
	case "folder_organizer", "auto_backup", "github_manifest_sync", "browser_cdp", "notebooklm_automate",
		"mobile_status", "mobile_unlock", "mobile_lock", "mobile_open", "mobile_swipe",
		"whatsapp_send", "whatsapp_file", "mobile_dial", "sync_contacts":
		if decision.Params == nil {
			decision.Params = make(map[string]any)
		}
		if decision.Target != "" {
			if _, exists := decision.Params["target"]; !exists {
				decision.Params["target"] = decision.Target
			}
		}
		// On-demand Python RPC execution (spawn -> execute -> terminate -> RAM < 10 MB)
		rpcResp, err := o.rpcClient.Execute(ctx, decision.Action, decision.Params)
		if err != nil {
			executionOutput = fmt.Sprintf("Python RPC Worker Error: %v", err)
			if decision.Action == "recipe" {
				_, _ = o.dbMgr.RecordRecipeFailure(decision.Target)
			}
		} else {
			var resultMap map[string]any
			if jsonErr := json.Unmarshal(rpcResp.Result, &resultMap); jsonErr == nil {
				if outStr, ok := resultMap["output"].(string); ok && outStr != "" {
					executionOutput = outStr
				} else if msgStr, ok := resultMap["message"].(string); ok && msgStr != "" {
					executionOutput = msgStr
				} else {
					executionOutput = string(rpcResp.Result)
				}
			} else {
				executionOutput = string(rpcResp.Result)
			}
		}

	case "recipe":
		executionOutput = fmt.Sprintf("Executing automation recipe '%s' with parameters: %+v", decision.Target, decision.Params)

	default: // direct_answer
		if ans, ok := decision.Params["answer"].(string); ok && ans != "" {
			executionOutput = ans
		} else if decision.Target != "" && decision.Target != "orchestrator" {
			executionOutput = decision.Target
		} else {
			executionOutput = fmt.Sprintf("Direct Orchestrator Answer: %s (Target: %s)", query, decision.Target)
		}
	}

	totalLatency := time.Since(t0).Milliseconds()

	// Outbound logging
	if inboundID > 0 {
		_ = o.dbMgr.CompleteInbound(inboundID, "completed")
		_, _ = o.dbMgr.EnqueueOutbound(taskID, executionOutput)
	}

	todayTokens, _ := o.dbMgr.GetTodayTotalTokens("")
	telemetryFooter := fmt.Sprintf("\n[Route: %s | Tokens: In=%d Out=%d Total=%d | Today: %d | %dms]",
		decision.Mode, decision.PromptTokens, decision.CandidatesTokens, decision.TotalTokens, todayTokens, totalLatency)

	return executionOutput + telemetryFooter, nil
}

func runChat(o *Orchestrator) {
	fmt.Print(Banner)
	fmt.Println("Interactive REPL active. Type 'exit' or 'quit' to terminate.")
	fmt.Println("------------------------------------------------------------------")

	scanner := bufio.NewScanner(os.Stdin)
	for {
		fmt.Print("PihuX > ")
		if !scanner.Scan() {
			break
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		lower := strings.ToLower(line)
		if lower == "exit" || lower == "quit" {
			fmt.Println("Shutting down PihuX. Goodbye!")
			break
		}
		if lower == "guide" || lower == "pihux-guide" || lower == "manual" || lower == "help" {
			printGuide()
			continue
		}

		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		res, err := o.ExecuteQuery(ctx, line, true)
		cancel()

		if err != nil {
			fmt.Printf("Error: %v\n\n", err)
		} else {
			fmt.Printf("%s\n\n", res)
		}
	}
}

func runOneShot(o *Orchestrator, query string) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	res, err := o.ExecuteQuery(ctx, query, false)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	fmt.Println(res)
}

func runDoctor(dataDir string) {
	orch, err := initOrchestrator(dataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Doctor Init Error: %v\n", err)
		os.Exit(1)
	}
	defer orch.dbMgr.Close()

	doc := doctor.NewDoctor(dataDir, orch.dbMgr)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	report := doc.RunDiagnostics(ctx)
	doc.PrintReport(report)
}

func runTokensStats(dataDir string) {
	orch, err := initOrchestrator(dataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Tokens Stats Init Error: %v\n", err)
		os.Exit(1)
	}
	defer orch.dbMgr.Close()

	today := db.CurrentDateIST()
	stats, err := orch.dbMgr.GetDailyStats(today)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error retrieving token stats: %v\n", err)
		os.Exit(1)
	}

	history, _ := orch.dbMgr.GetLast7DaysStats()
	topQueries, _ := orch.dbMgr.GetTop5HighestTokenQueries()

	fmt.Println("========================================================================================")
	fmt.Printf(" PihuX Exact Token Telemetry & Daily Ledger (IST: %s)\n", today)
	fmt.Println("========================================================================================")

	fmt.Println("\n[1] TODAY'S CONSUMPTION SUMMARY")
	fmt.Printf("  Prompt / Input Tokens:      %d\n", stats.PromptTokens)
	fmt.Printf("  Output / Candidates Tokens: %d\n", stats.OutputTokens)
	fmt.Printf("  Total Tokens Consumed:      %d\n", stats.TotalTokens)
	fmt.Printf("  Total Queries Processed:    %d\n", stats.TotalRequests)
	fmt.Printf("  Zero-Token Resolutions:     %d\n", stats.ZeroTokenRequests)
	fmt.Printf("  Token Savings Ratio:        %.1f%% (resolved with 0 LLM tokens via SOP & FTS5)\n", stats.SavingsRatioPercent)

	fmt.Println("\n[2] LAST 7 DAYS DAILY BREAKDOWN")
	fmt.Printf("  %-12s | %-12s | %-10s | %-12s | %-9s\n", "DATE (IST)", "TOTAL TOKENS", "REQUESTS", "0-TOKEN REQS", "SAVINGS %")
	fmt.Println("  -------------+--------------+------------+--------------+-----------")
	if len(history) == 0 {
		fmt.Printf("  %-12s | %-12d | %-10d | %-12d | %6.1f%%\n", today, stats.TotalTokens, stats.TotalRequests, stats.ZeroTokenRequests, stats.SavingsRatioPercent)
	} else {
		for _, h := range history {
			savPct := 0.0
			if h.Requests > 0 {
				savPct = (float64(h.ZeroTokenReqs) / float64(h.Requests)) * 100.0
			}
			fmt.Printf("  %-12s | %-12d | %-10d | %-12d | %6.1f%%\n", h.DateIST, h.TotalTokens, h.Requests, h.ZeroTokenReqs, savPct)
		}
	}

	fmt.Println("\n[3] TOP 5 HIGHEST-TOKEN QUERIES (Prompt Optimization Candidates)")
	fmt.Printf("  %-3s | %-8s | %-10s | %-18s | %s\n", "#", "TOKENS", "MODE", "MODEL", "QUERY PREVIEW")
	fmt.Println("  ----+----------+------------+--------------------+-------------------------------------")
	if len(topQueries) == 0 {
		fmt.Println("  (No queries logged yet)")
	} else {
		for i, q := range topQueries {
			fmt.Printf("  %-3d | %-8d | %-10s | %-18s | %s\n", i+1, q.TotalTokens, q.Mode, q.Model, q.QueryPreview)
		}
	}
	fmt.Println("========================================================================================")
}

func getContactsMasterDBPath() string {
	candidates := []string{
		`D:\00_WORKSPACE\04_SECRETS_VAULT\contacts_master.db`,
		filepath.Join(os.Getenv("USERPROFILE"), ".pihux", "data", "contacts_master.db"),
		filepath.Join(".", "data", "contacts_master.db"),
	}
	for _, c := range candidates {
		if _, err := os.Stat(filepath.Dir(c)); err == nil {
			return c
		}
	}
	return filepath.Join(".", "data", "contacts_master.db")
}

func upsertContactsToMaster(contacts []any, source string, dbMgr *db.DBManager) (int, error) {
	if len(contacts) == 0 {
		return 0, nil
	}
	dbPath := getContactsMasterDBPath()
	_ = os.MkdirAll(filepath.Dir(dbPath), 0755)

	sqlDB, err := sql.Open("sqlite", dbPath+"?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return 0, fmt.Errorf("failed to open contacts_master.db: %w", err)
	}
	defer sqlDB.Close()

	_, err = sqlDB.Exec(`
		CREATE TABLE IF NOT EXISTS contacts (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL,
			aliases TEXT DEFAULT '',
			phone TEXT NOT NULL UNIQUE,
			whatsapp TEXT DEFAULT '',
			is_primary INTEGER DEFAULT 0
		);
		CREATE INDEX IF NOT EXISTS idx_contacts_name ON contacts(name COLLATE NOCASE);
		CREATE INDEX IF NOT EXISTS idx_contacts_aliases ON contacts(aliases COLLATE NOCASE);
	`)
	if err != nil {
		return 0, fmt.Errorf("failed to init schema in contacts_master.db: %w", err)
	}

	tx, err := sqlDB.Begin()
	if err != nil {
		return 0, fmt.Errorf("failed to begin tx: %w", err)
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare(`
		INSERT INTO contacts (name, aliases, phone, whatsapp, is_primary)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(phone) DO UPDATE SET
			name = CASE WHEN contacts.is_primary = 1 AND excluded.is_primary = 0 THEN contacts.name ELSE excluded.name END,
			aliases = CASE WHEN excluded.aliases != '' THEN excluded.aliases ELSE contacts.aliases END,
			whatsapp = CASE WHEN excluded.whatsapp != '' THEN excluded.whatsapp ELSE contacts.whatsapp END,
			is_primary = CASE WHEN excluded.is_primary = 1 THEN 1 ELSE contacts.is_primary END;
	`)
	if err != nil {
		return 0, fmt.Errorf("failed to prepare upsert: %w", err)
	}
	defer stmt.Close()

	upserted := 0
	for _, c := range contacts {
		cMap, ok := c.(map[string]any)
		if !ok {
			continue
		}
		name, _ := cMap["name"].(string)
		phone, _ := cMap["phone"].(string)
		if phone == "" {
			continue
		}
		aliases, _ := cMap["aliases"].(string)
		whatsapp, _ := cMap["whatsapp"].(string)
		if whatsapp == "" {
			whatsapp = phone
		}
		isPrimary := 0
		if p, ok := cMap["is_primary"].(float64); ok && p > 0 {
			isPrimary = 1
		} else if p, ok := cMap["is_primary"].(bool); ok && p {
			isPrimary = 1
		} else if p, ok := cMap["is_primary"].(int); ok && p > 0 {
			isPrimary = 1
		}

		_, err := stmt.Exec(name, aliases, phone, whatsapp, isPrimary)
		if err == nil {
			upserted++
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("failed to commit tx: %w", err)
	}

	// Log sync receipt in outbound.db
	taskID := fmt.Sprintf("sync_contacts_%d", time.Now().UnixNano())
	syncReceipt := fmt.Sprintf("Successfully upserted %d contact(s) from %s into %s", upserted, source, dbPath)
	_, _ = dbMgr.EnqueueOutbound(taskID, syncReceipt)

	return upserted, nil
}

var serverStartTime = time.Now()

type sopAuditEntry struct {
	SOPName    string `json:"sop_name"`
	Query      string `json:"query"`
	DryRun     bool   `json:"dry_run"`
	DurationMs int64  `json:"duration_ms"`
	Summary    string `json:"summary"`
	ExecutedAt string `json:"executed_at"`
}

var (
	sopAuditMu     sync.Mutex
	sopAuditLogs   []sopAuditEntry
	sopDedupMu     sync.Mutex
	sopRecentCalls = make(map[string]time.Time)
)

func getOrCreateAPIToken() string {
	if envTok := strings.TrimSpace(os.Getenv("PIHUX_API_TOKEN")); envTok != "" {
		return envTok
	}
	tokenFile := strings.TrimSpace(os.Getenv("PIHUX_TOKEN_FILE"))
	if tokenFile == "" {
		tokenFile = `D:\00_WORKSPACE\04_SECRETS_VAULT\.pihux_token`
	}
	if data, err := os.ReadFile(tokenFile); err == nil {
		if tok := strings.TrimSpace(string(data)); tok != "" {
			return tok
		}
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		sum := sha256.Sum256([]byte(fmt.Sprintf("%d-%d-%s", os.Getpid(), time.Now().UnixNano(), tokenFile)))
		return hex.EncodeToString(sum[:])
	}
	tok := hex.EncodeToString(buf)
	_ = os.MkdirAll(filepath.Dir(tokenFile), 0o700)
	_ = os.WriteFile(tokenFile, []byte(tok+"\n"), 0o600)
	return tok
}

func isAuthorizedBearer(r *http.Request) bool {
	expectedTok := getOrCreateAPIToken()
	authHdr := r.Header.Get("Authorization")
	providedTok := ""
	if strings.HasPrefix(authHdr, "Bearer ") {
		providedTok = strings.TrimPrefix(authHdr, "Bearer ")
	}
	return subtle.ConstantTimeCompare([]byte(providedTok), []byte(expectedTok)) == 1
}

func checkAndRecordSOPDedup(key string, cooldown time.Duration) bool {
	sopDedupMu.Lock()
	defer sopDedupMu.Unlock()
	now := time.Now()
	for k, ts := range sopRecentCalls {
		if now.Sub(ts) > 2*cooldown {
			delete(sopRecentCalls, k)
		}
	}
	if last, exists := sopRecentCalls[key]; exists && now.Sub(last) < cooldown {
		return false
	}
	sopRecentCalls[key] = now
	return true
}

func recordSOPAudit(entry sopAuditEntry) {
	sopAuditMu.Lock()
	defer sopAuditMu.Unlock()
	sopAuditLogs = append([]sopAuditEntry{entry}, sopAuditLogs...)
	if len(sopAuditLogs) > 20 {
		sopAuditLogs = sopAuditLogs[:20]
	}
}

func getRecentSOPLogs() []sopAuditEntry {
	sopAuditMu.Lock()
	defer sopAuditMu.Unlock()
	out := make([]sopAuditEntry, len(sopAuditLogs))
	copy(out, sopAuditLogs)
	return out
}

func getADBHealth(ctx context.Context, gate *sop.Gate) map[string]any {
	adbPath := strings.TrimSpace(os.Getenv("ADB_PATH"))
	if adbPath == "" {
		candidate := `D:\00_WORKSPACE\02_AREAS\system_and_mobile\tools\scrcpy\adb.exe`
		if _, err := os.Stat(candidate); err == nil {
			adbPath = candidate
		} else {
			adbPath = "adb"
		}
	}
	tCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(tCtx, adbPath, "devices").CombinedOutput()
	connected := false
	devices := []string{}
	if err == nil {
		for _, line := range strings.Split(string(out), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "List of devices") {
				continue
			}
			devices = append(devices, line)
			if strings.HasSuffix(line, "\tdevice") || strings.Contains(line, " device") {
				connected = true
			}
		}
	}
	res := map[string]any{
		"connected": connected,
		"devices":   devices,
	}
	if gate != nil {
		if batRes, ok := gate.MatchAndExecute(tCtx, "check battery"); ok && batRes != nil {
			res["battery"] = batRes.Data
		}
	}
	return res
}

func getContactsDBHealth() map[string]any {
	dbPath := getContactsMasterDBPath()
	info, err := os.Stat(dbPath)
	if err != nil {
		return map[string]any{
			"path":   dbPath,
			"exists": false,
			"count":  0,
		}
	}
	count := 0
	if cdb, openErr := sql.Open("sqlite3", dbPath+"?mode=ro"); openErr == nil {
		defer cdb.Close()
		_ = cdb.QueryRow("SELECT COUNT(*) FROM contacts").Scan(&count)
	}
	return map[string]any{
		"path":       dbPath,
		"exists":     true,
		"size_bytes": info.Size(),
		"count":      count,
	}
}

func getWatchdogHealth() map[string]any {
	candidates := []string{}
	if envPath := strings.TrimSpace(os.Getenv("PIHUX_WATCHDOG_STATUS_FILE")); envPath != "" {
		candidates = append(candidates, envPath)
	}
	candidates = append(candidates, filepath.Join("logs", "watchdog_status.json"))
	if exePath, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exePath), "..", "logs", "watchdog_status.json"))
	}
	for _, p := range candidates {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var parsed map[string]any
		if json.Unmarshal(data, &parsed) == nil {
			return parsed
		}
	}
	return nil
}

func newHTTPHandler(o *Orchestrator, peerMgr *bridge.PeerManager) http.Handler {
	mux := http.NewServeMux()

	// CORS Middleware
	enableCORS := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Access-Control-Allow-Origin", "*")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Accel-Buffering")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusOK)
				return
			}
			next(w, r)
		}
	}

	// Embedded Web UI at GET /
	mux.HandleFunc("/", enableCORS(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(webUIHTML)
	}))

	mux.HandleFunc("/health", enableCORS(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":    "healthy",
			"version":   "1.1.0",
			"framework": "PihuX Production Hardened Hybrid Agent",
			"timestamp": time.Now().UTC().Format(time.RFC3339),
		})
	}))

	mux.HandleFunc("/api/health", enableCORS(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{
			"status":      "healthy",
			"version":     "1.1.0",
			"uptime":      time.Since(serverStartTime).Truncate(time.Second).String(),
			"timestamp":   time.Now().UTC().Format(time.RFC3339),
			"adb":         getADBHealth(r.Context(), o.sopGate),
			"contacts_db": getContactsDBHealth(),
			"sop_logs":    getRecentSOPLogs(),
		}
		if wd := getWatchdogHealth(); wd != nil {
			resp["watchdog"] = wd
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))

	mux.HandleFunc("/api/sop", enableCORS(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		if !isAuthorizedBearer(r) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "unauthorized: valid Bearer token required"})
			return
		}
		var req struct {
			Command  string `json:"command"`
			Target   string `json:"target"`
			Message  string `json:"message"`
			Filepath string `json:"filepath"`
			Query    string `json:"query"`
			DryRun   bool   `json:"dry_run"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "invalid JSON payload"})
			return
		}
		dedupKey := fmt.Sprintf("%s|%s|%s|%s", strings.ToLower(strings.TrimSpace(req.Command)), strings.ToLower(strings.TrimSpace(req.Target)), strings.TrimSpace(req.Message), strings.TrimSpace(req.Query))
		if !checkAndRecordSOPDedup(dedupKey, 5*time.Second) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "duplicate SOP dispatch blocked within 5s cooldown"})
			return
		}
		q := strings.TrimSpace(req.Query)
		if q == "" {
			cmdName := strings.ToLower(strings.TrimSpace(req.Command))
			target := strings.TrimSpace(req.Target)
			switch cmdName {
			case "call":
				if target == "" {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadRequest)
					_ = json.NewEncoder(w).Encode(map[string]any{"error": "target is required for call"})
					return
				}
				q = "call " + target
			case "wa":
				if target == "" || strings.TrimSpace(req.Message) == "" {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadRequest)
					_ = json.NewEncoder(w).Encode(map[string]any{"error": "target and message are required for wa"})
					return
				}
				q = "wa " + target + " " + strings.TrimSpace(req.Message)
			case "sendfile":
				if target == "" || strings.TrimSpace(req.Filepath) == "" {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadRequest)
					_ = json.NewEncoder(w).Encode(map[string]any{"error": "target and filepath are required for sendfile"})
					return
				}
				q = "sendfile " + target + " " + strings.TrimSpace(req.Filepath)
			case "open":
				if target == "" {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadRequest)
					_ = json.NewEncoder(w).Encode(map[string]any{"error": "target app is required for open"})
					return
				}
				q = "open " + target
			default:
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "unsupported command; expected call, wa, sendfile, or open"})
				return
			}
		}
		if req.DryRun && !strings.Contains(strings.ToLower(q), "--dry-run") {
			q += " --dry-run"
		}
		sopRes, ok := o.sopGate.MatchAndExecute(r.Context(), q)
		if !ok || sopRes == nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"handled": false, "error": "query did not match a zero-token SOP"})
			return
		}
		recordSOPAudit(sopAuditEntry{
			SOPName:    sopRes.SOPName,
			Query:      q,
			DryRun:     req.DryRun || strings.Contains(strings.ToLower(q), "--dry-run"),
			DurationMs: sopRes.DurationMs,
			Summary:    sopRes.Summary,
			ExecutedAt: sopRes.ExecutedAt,
		})
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(sopRes)
	}))

	// Cloudflare SSE Stream endpoint: GET /stream?trace_id=...
	mux.HandleFunc("/stream", enableCORS(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}

		// Bearer Token Auth via subtle.ConstantTimeCompare
		expectedToken := os.Getenv("PIHUX_BEARER_TOKEN")
		if expectedToken == "" {
			expectedToken = os.Getenv("PIHUX_AUTH_TOKEN")
			if expectedToken == "" {
				expectedToken = getOrCreateAPIToken()
			}
		}

		authHeader := r.Header.Get("Authorization")
		token := ""
		if strings.HasPrefix(authHeader, "Bearer ") {
			token = strings.TrimPrefix(authHeader, "Bearer ")
		} else {
			token = r.URL.Query().Get("token")
		}

		if subtle.ConstantTimeCompare([]byte(token), []byte(expectedToken)) != 1 {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}

		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "Streaming unsupported", http.StatusInternalServerError)
			return
		}

		traceID := r.URL.Query().Get("trace_id")
		if traceID == "" {
			traceID = fmt.Sprintf("trace_%d", time.Now().UnixNano())
		}

		// Set SSE and Cloudflare headers
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")

		// Send initial connect frame
		fmt.Fprintf(w, "event: connect\ndata: {\"trace_id\":\"%s\",\"status\":\"connected\",\"timestamp\":\"%s\"}\n\n",
			traceID, time.Now().UTC().Format(time.RFC3339))
		flusher.Flush()

		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()

		notify := r.Context().Done()
		for {
			select {
			case <-notify:
				return
			case t := <-ticker.C:
				// 15s keep-alive tick
				fmt.Fprintf(w, ": keep-alive\nevent: ping\ndata: {\"trace_id\":\"%s\",\"timestamp\":\"%s\"}\n\n",
					traceID, t.UTC().Format(time.RFC3339))
				flusher.Flush()
			}
		}
	}))

	mux.HandleFunc("/rpc", enableCORS(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}

		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "Failed to read body", http.StatusBadRequest)
			return
		}

		var req struct {
			JSONRPC string         `json:"jsonrpc"`
			ID      any            `json:"id"`
			Method  string         `json:"method"`
			Params  map[string]any `json:"params"`
		}

		if err := json.Unmarshal(body, &req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      nil,
				"error":   map[string]any{"code": -32700, "message": "Parse error"},
			})
			return
		}

		w.Header().Set("Content-Type", "application/json")
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()

		var result any
		var rpcErr any

		switch req.Method {
		case "execute", "run":
			query, _ := req.Params["query"].(string)
			out, err := o.ExecuteQuery(ctx, query, false)
			if err != nil {
				rpcErr = map[string]any{"code": -32603, "message": err.Error()}
			} else {
				result = map[string]any{"output": out}
			}

		case "health":
			sopRes, _ := o.sopGate.MatchAndExecute(ctx, "system health")
			result = sopRes

		case "sync_contacts":
			rawList, _ := req.Params["contacts"].([]any)
			source, _ := req.Params["source"].(string)
			if source == "" {
				source = "termux_watchdog"
			}
			synced, err := upsertContactsToMaster(rawList, source, o.dbMgr)
			if err != nil {
				rpcErr = map[string]any{"code": -32603, "message": err.Error()}
			} else {
				result = map[string]any{
					"synced":  synced,
					"source":  source,
					"db_path": getContactsMasterDBPath(),
					"status":  "ok",
				}
			}

		default:
			rpcErr = map[string]any{"code": -32601, "message": "Method not found"}
		}

		resp := map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
		}
		if rpcErr != nil {
			resp["error"] = rpcErr
		} else {
			resp["result"] = result
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))

	mux.HandleFunc("/api/jobs", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodGet:
			w.Header().Set("Access-Control-Allow-Origin", "*")
			stats, err := o.dbMgr.GetQueueStats()
			if err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
				return
			}
			jobs, err := o.dbMgr.ListRecentJobs(25)
			if err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"stats": stats,
				"jobs":  jobs,
			})
		case http.MethodPost:
			if !isAuthorizedBearer(r) {
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "unauthorized: valid Bearer token required"})
				return
			}
			var req struct {
				TaskType string `json:"task_type"`
				Payload  string `json:"payload"`
				Effort   string `json:"effort"`
				Force    bool   `json:"force"`
			}
			if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "invalid JSON payload"})
				return
			}
			job, created, err := o.dbMgr.EnqueueJob(req.TaskType, req.Payload, req.Effort, req.Force)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
				return
			}
			if created {
				w.WriteHeader(http.StatusCreated)
			} else {
				w.WriteHeader(http.StatusOK)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"created": created,
				"job":     job,
			})
		default:
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		}
	})

	mux.HandleFunc("/api/brief", enableCORS(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodPost {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		reportPath, content, meta, err := generateMorningBrief(o)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"report_path": reportPath,
			"markdown":    content,
			"meta":        meta,
		})
	}))

	if peerMgr != nil {
		mux.HandleFunc("/api/peer/status", enableCORS(peerMgr.HandlePeerStatusHTTP))
		mux.HandleFunc("/api/peer/ask", enableCORS(peerMgr.HandlePeerAskHTTP))
		mux.HandleFunc("/api/peer/sync", enableCORS(peerMgr.HandlePeerSyncHTTP))
	}
	return mux
}

func runServer(o *Orchestrator, port int, workers int) {
	if workers <= 0 {
		workers = worker.DefaultWorkers
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	peerMgr := bridge.NewPeerManager("", "", o.dbMgr, func(ctx context.Context, q string) (string, error) {
		return o.ExecuteQuery(ctx, q, false)
	})
	handler := newHTTPHandler(o, peerMgr)

	// Start 30s background peer discovery & escalation sync loop
	peerMgr.StartBackgroundSync(ctx, 30*time.Second)

	// Start N-worker concurrent job pool with headless Hydrogen executor
	pool := worker.NewPool(o.dbMgr, worker.PoolConfig{
		Workers:   workers,
		AgentExec: worker.NewHydrogenExecutor(),
	})
	pool.Start(ctx)

	addr := fmt.Sprintf(":%d", port)
	fmt.Printf("%s\nStarting PihuX v2.0 Daemon on http://localhost%s (workers=%d)\nWeb UI active at http://localhost%s\nCORS enabled for Web UI & Cloudflare Tunnel.\nSSE stream available at http://localhost%s/stream?trace_id=...\n[INFO] To chat in CLI, open a new terminal and run: pihux chat\n", Banner, addr, workers, addr, addr)
	server := &http.Server{
		Addr:         addr,
		Handler:      handler,
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 30 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		if err != nil {
			log.Fatalf("Server failed: %v", err)
		}
	case <-ctx.Done():
		log.Println("[Daemon] Shutdown signal received, draining workers and HTTP server...")
		shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = server.Shutdown(shutCtx)
		pool.Wait()
		log.Println("[Daemon] Clean shutdown complete.")
	}
}

func loadEnvFiles() {
	loadEnvFile(".env")
	if home, err := os.UserHomeDir(); err == nil {
		loadEnvFile(filepath.Join(home, ".pihux", ".env"))
	}
}

func loadEnvFile(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	lines := strings.Split(string(data), "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) == 2 {
			k := strings.TrimSpace(parts[0])
			v := strings.Trim(strings.TrimSpace(parts[1]), "\"'")
			if os.Getenv(k) == "" {
				_ = os.Setenv(k, v)
			}
		}
	}
}

func main() {
	// Normalize Android Termux linker artifact where argv[1] is the duplicate absolute binary path
	if len(os.Args) >= 2 {
		base0 := filepath.Base(os.Args[0])
		base1 := filepath.Base(os.Args[1])
		if base0 == base1 && (os.Args[0] != os.Args[1] || len(os.Args) > 2) {
			os.Args = append([]string{os.Args[0]}, os.Args[2:]...)
		}
	}

	if len(os.Args) >= 2 {
		arg := strings.ToLower(os.Args[1])
		if arg == "--version" || arg == "-v" || arg == "version" {
			fmt.Println("PihuX v1.1-hardened (Go 1.27.4 + SQLite WAL + Sub-15ms Agent Engine)")
			return
		}
		if arg == "--help" || arg == "-h" || arg == "help" {
			printUsage()
			return
		}
	} else {
		printUsage()
		return
	}

	loadEnvFiles()
	// Auto-activate Android Termux wake-lock if running in Termux
	doctor.HandleTermuxWakeLock(true)
	defer doctor.HandleTermuxWakeLock(false)

	if len(os.Args) < 2 {
		printUsage()
		return
	}

	dataDir := flag.String("data", "data", "Path to SQLite database directory")

	subcommand := os.Args[1]
	switch subcommand {
	case "chat":
		orch, err := initOrchestrator(*dataDir)
		if err != nil {
			log.Fatalf("Init failed: %v", err)
		}
		defer orch.dbMgr.Close()
		runChat(orch)

	case "run":
		runCmd := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
		runCmd.StringVar(dataDir, "data", "data", "Path to SQLite database directory")
		_ = runCmd.Parse(os.Args[2:])
		args := runCmd.Args()
		if len(args) == 0 {
			fmt.Printf("Usage: pihux %s \"<query>\"\n", os.Args[1])
			os.Exit(1)
		}
		orch, err := initOrchestrator(*dataDir)
		if err != nil {
			log.Fatalf("Init failed: %v", err)
		}
		defer orch.dbMgr.Close()
		runOneShot(orch, strings.Join(args, " "))

	case "call":
		callCmd := flag.NewFlagSet("call", flag.ExitOnError)
		callCmd.StringVar(dataDir, "data", "data", "Path to SQLite database directory")
		dryRun := callCmd.Bool("dry-run", false, "Simulate contact lookup without dialing")
		_ = callCmd.Parse(os.Args[2:])
		args := callCmd.Args()
		if len(args) == 0 {
			fmt.Println("Usage: pihux call <phone_number_or_contact> [--dry-run]")
			os.Exit(1)
		}
		target := strings.Join(args, " ")
		query := "call " + target
		if *dryRun {
			query += " --dry-run"
		}
		orch, err := initOrchestrator(*dataDir)
		if err != nil {
			log.Fatalf("Init failed: %v", err)
		}
		defer orch.dbMgr.Close()
		runOneShot(orch, query)

	case "wa":
		waCmd := flag.NewFlagSet("wa", flag.ExitOnError)
		waCmd.StringVar(dataDir, "data", "data", "Path to SQLite database directory")
		dryRun := waCmd.Bool("dry-run", false, "Simulate WhatsApp contact lookup without sending")
		_ = waCmd.Parse(os.Args[2:])
		args := waCmd.Args()
		if len(args) < 2 {
			fmt.Println("Usage: pihux wa <target> <message> [--dry-run]")
			os.Exit(1)
		}
		query := "wa " + args[0] + " " + strings.Join(args[1:], " ")
		if *dryRun {
			query += " --dry-run"
		}
		orch, err := initOrchestrator(*dataDir)
		if err != nil {
			log.Fatalf("Init failed: %v", err)
		}
		defer orch.dbMgr.Close()
		runOneShot(orch, query)

	case "sendfile":
		sfCmd := flag.NewFlagSet("sendfile", flag.ExitOnError)
		sfCmd.StringVar(dataDir, "data", "data", "Path to SQLite database directory")
		dryRun := sfCmd.Bool("dry-run", false, "Validate file and contact lookup without sending")
		_ = sfCmd.Parse(os.Args[2:])
		args := sfCmd.Args()
		if len(args) < 2 {
			fmt.Println("Usage: pihux sendfile <target> <filepath> [--dry-run]")
			os.Exit(1)
		}
		query := "sendfile " + args[0] + " " + strings.Join(args[1:], " ")
		if *dryRun {
			query += " --dry-run"
		}
		orch, err := initOrchestrator(*dataDir)
		if err != nil {
			log.Fatalf("Init failed: %v", err)
		}
		defer orch.dbMgr.Close()
		runOneShot(orch, query)

	case "open":
		openCmd := flag.NewFlagSet("open", flag.ExitOnError)
		openCmd.StringVar(dataDir, "data", "data", "Path to SQLite database directory")
		dryRun := openCmd.Bool("dry-run", false, "Resolve app alias/package without launching on device")
		_ = openCmd.Parse(os.Args[2:])
		args := openCmd.Args()
		if len(args) == 0 {
			fmt.Println("Usage: pihux open <app> [--dry-run]")
			os.Exit(1)
		}
		query := "open " + strings.Join(args, " ")
		if *dryRun {
			query += " --dry-run"
		}
		orch, err := initOrchestrator(*dataDir)
		if err != nil {
			log.Fatalf("Init failed: %v", err)
		}
		defer orch.dbMgr.Close()
		runOneShot(orch, query)

	case "mirror":
		mirrorCmd := flag.NewFlagSet("mirror", flag.ExitOnError)
		mirrorCmd.StringVar(dataDir, "data", "data", "Path to SQLite database directory")
		dryRun := mirrorCmd.Bool("dry-run", false, "Preview scrcpy side-window command without launching")
		_ = mirrorCmd.Parse(os.Args[2:])
		query := "mirror"
		if *dryRun {
			query += " --dry-run"
		}
		orch, err := initOrchestrator(*dataDir)
		if err != nil {
			log.Fatalf("Init failed: %v", err)
		}
		defer orch.dbMgr.Close()
		runOneShot(orch, query)

	case "find":
		findCmd := flag.NewFlagSet("find", flag.ExitOnError)
		findCmd.StringVar(dataDir, "data", "data", "Path to SQLite database directory")
		_ = findCmd.Parse(os.Args[2:])
		args := findCmd.Args()
		if len(args) == 0 {
			fmt.Println("Usage: pihux find \"<query>\"")
			os.Exit(1)
		}
		orch, err := initOrchestrator(*dataDir)
		if err != nil {
			log.Fatalf("Init failed: %v", err)
		}
		defer orch.dbMgr.Close()
		runFind(orch, strings.Join(args, " "))

	case "index":
		indexCmd := flag.NewFlagSet("index", flag.ExitOnError)
		indexCmd.StringVar(dataDir, "data", "data", "Path to SQLite database directory")
		_ = indexCmd.Parse(os.Args[2:])
		dirs := indexCmd.Args()
		if len(dirs) == 0 {
			fmt.Println("Usage: pihux index <dir1> [dir2 ...]")
			os.Exit(1)
		}
		orch, err := initOrchestrator(*dataDir)
		if err != nil {
			log.Fatalf("Init failed: %v", err)
		}
		defer orch.dbMgr.Close()
		runIndex(orch, dirs)

	case "slice":
		if len(os.Args) < 5 {
			fmt.Println("Usage: pihux slice <filepath> <startLine> <endLine>")
			os.Exit(1)
		}
		filePath := os.Args[2]
		start, _ := strconv.Atoi(os.Args[3])
		end, _ := strconv.Atoi(os.Args[4])
		slice, err := coder.ReadLineSlice(filePath, start, end)
		if err != nil {
			log.Fatalf("Slice error: %v", err)
		}
		fmt.Println(slice)

	case "repomap":
		root := "."
		if len(os.Args) > 2 {
			root = os.Args[2]
		}
		repoMap, err := coder.BuildRepoMap(root, 35)
		if err != nil {
			log.Fatalf("RepoMap error: %v", err)
		}
		fmt.Println(repoMap)

	case "stream-search":
		if len(os.Args) < 4 {
			fmt.Println("Usage: pihux stream-search <filepath> <pattern>")
			os.Exit(1)
		}
		filePath := os.Args[2]
		pattern := os.Args[3]
		matches, err := indexer.StreamSearchLargeFile(filePath, pattern, 50)
		if err != nil {
			log.Fatalf("StreamSearch error: %v", err)
		}
		fmt.Printf("Found %d match(es) for %q in %s:\n", len(matches), pattern, filePath)
		for _, m := range matches {
			fmt.Printf("Line %4d: %s\n", m.LineNumber, m.LineText)
		}

	case "patch":
		if len(os.Args) < 5 {
			fmt.Println("Usage: pihux patch <filepath> <searchBlock> <replaceBlock>")
			os.Exit(1)
		}
		filePath := os.Args[2]
		searchBlock := os.Args[3]
		replaceBlock := os.Args[4]
		res, err := coder.ApplyPatchWithRollback(filePath, searchBlock, replaceBlock)
		if err != nil {
			log.Fatalf("Patch failed (rollback=%v): %v", res != nil && res.RollbackOccurred, err)
		}
		fmt.Printf("[OK] Patched %s successfully (lines changed: %d)\n", filePath, res.LinesChanged)

	case "doctor":
		docCmd := flag.NewFlagSet("doctor", flag.ExitOnError)
		docCmd.StringVar(dataDir, "data", "data", "Path to SQLite database directory")
		_ = docCmd.Parse(os.Args[2:])
		runDoctor(*dataDir)

	case "tokens", "stats":
		tokensCmd := flag.NewFlagSet("tokens", flag.ExitOnError)
		tokensCmd.StringVar(dataDir, "data", "data", "Path to SQLite database directory")
		_ = tokensCmd.Parse(os.Args[2:])
		runTokensStats(*dataDir)

	case "serve":
		serveCmd := flag.NewFlagSet("serve", flag.ExitOnError)
		port := serveCmd.Int("port", 8765, "HTTP server port")
		workers := serveCmd.Int("workers", 4, "Number of concurrent background workers")
		serveCmd.StringVar(dataDir, "data", "data", "Path to SQLite database directory")
		_ = serveCmd.Parse(os.Args[2:])

		orch, err := initOrchestrator(*dataDir)
		if err != nil {
			log.Fatalf("Init failed: %v", err)
		}
		defer orch.dbMgr.Close()
		runServer(orch, *port, *workers)

	case "enqueue":
		enqCmd := flag.NewFlagSet("enqueue", flag.ExitOnError)
		taskType := enqCmd.String("type", "shell", "Job task type: shell, backtest, agent, discover, or selfheal")
		payload := enqCmd.String("payload", "", "Job payload (command, strategy, or prompt)")
		effort := enqCmd.String("effort", "medium", "Effort level: low, medium, or high")
		force := enqCmd.Bool("force", false, "Bypass daily idempotency deduplication")
		enqCmd.StringVar(dataDir, "data", "data", "Path to SQLite database directory")
		_ = enqCmd.Parse(os.Args[2:])

		if strings.TrimSpace(*payload) == "" && len(enqCmd.Args()) > 0 {
			*payload = strings.Join(enqCmd.Args(), " ")
		}
		tLower := strings.ToLower(strings.TrimSpace(*taskType))
		if strings.TrimSpace(*payload) == "" && tLower != "backtest" && tLower != "discover" {
			fmt.Println("Usage: pihux enqueue --type <shell|backtest|agent|discover|selfheal> --payload <str> [--effort low|medium|high] [--force]")
			os.Exit(1)
		}
		orch, err := initOrchestrator(*dataDir)
		if err != nil {
			log.Fatalf("Init failed: %v", err)
		}
		defer orch.dbMgr.Close()
		job, created, err := orch.dbMgr.EnqueueJob(*taskType, *payload, *effort, *force)
		if err != nil {
			log.Fatalf("Enqueue failed: %v", err)
		}
		action := "DEDUPLICATED"
		if created {
			action = "ENQUEUED"
		}
		fmt.Printf("[%s] id=%d type=%s effort=%s status=%s key=%s\n", action, job.ID, job.TaskType, job.Effort, job.Status, job.IdempotencyKey)

	case "status":
		stCmd := flag.NewFlagSet("status", flag.ExitOnError)
		sinceStr := stCmd.String("since", "", "Filter fresh-account token slice from timestamp (e.g. 2026-11-29T10:12:00+05:30)")
		stCmd.StringVar(dataDir, "data", "data", "Path to SQLite database directory")
		_ = stCmd.Parse(os.Args[2:])
		orch, err := initOrchestrator(*dataDir)
		if err != nil {
			log.Fatalf("Init failed: %v", err)
		}
		defer orch.dbMgr.Close()
		runStatus(orch, *sinceStr)

	case "start":
		startCmd := flag.NewFlagSet("start", flag.ExitOnError)
		port := startCmd.Int("port", 8765, "HTTP server port")
		workers := startCmd.Int("workers", 4, "Number of concurrent background workers")
		startCmd.StringVar(dataDir, "data", "data", "Path to SQLite database directory")
		_ = startCmd.Parse(os.Args[2:])
		runStartDaemon(*port, *workers, *dataDir)

	case "discover":
		dCmd := flag.NewFlagSet("discover", flag.ExitOnError)
		dCmd.StringVar(dataDir, "data", "data", "Path to SQLite database directory")
		_ = dCmd.Parse(os.Args[2:])
		enqueueShortcut(*dataDir, "discover", "scan", "medium", false)

	case "backtest":
		bCmd := flag.NewFlagSet("backtest", flag.ExitOnError)
		bCmd.StringVar(dataDir, "data", "data", "Path to SQLite database directory")
		_ = bCmd.Parse(os.Args[2:])
		enqueueShortcut(*dataDir, "backtest", "run", "medium", false)

	case "check":
		cCmd := flag.NewFlagSet("check", flag.ExitOnError)
		cCmd.StringVar(dataDir, "data", "data", "Path to SQLite database directory")
		_ = cCmd.Parse(os.Args[2:])
		enqueueShortcut(*dataDir, "shell", `D:\00_WORKSPACE\02_AREAS\delta-quant-pipeline\.venv\Scripts\python.exe -m quant_core.workers.watchdog_worker`, "low", false)

	case "ask":
		askCmd := flag.NewFlagSet("ask", flag.ExitOnError)
		effort := askCmd.String("effort", "medium", "Effort level: low, medium, or high")
		force := askCmd.Bool("force", false, "Bypass daily idempotency deduplication")
		askCmd.StringVar(dataDir, "data", "data", "Path to SQLite database directory")
		_ = askCmd.Parse(os.Args[2:])
		prompt := strings.TrimSpace(strings.Join(askCmd.Args(), " "))
		if prompt == "" {
			fmt.Println("Usage: pihux ask \"<prompt>\" [--effort low|medium|high] [--force]")
			os.Exit(1)
		}
		enqueueShortcut(*dataDir, "agent", prompt, *effort, *force)

	case "brief":
		brCmd := flag.NewFlagSet("brief", flag.ExitOnError)
		brCmd.StringVar(dataDir, "data", "data", "Path to SQLite database directory")
		_ = brCmd.Parse(os.Args[2:])
		orch, err := initOrchestrator(*dataDir)
		if err != nil {
			log.Fatalf("Init failed: %v", err)
		}
		defer orch.dbMgr.Close()
		reportPath, content, _, err := generateMorningBrief(orch)
		if err != nil {
			log.Fatalf("Brief generation failed: %v", err)
		}
		fmt.Printf("[OK] Morning brief written to: %s\n\n%s", reportPath, content)

	case "peer":
		if len(os.Args) < 3 {
			fmt.Println("Usage:")
			fmt.Println("  pihux peer status")
			fmt.Println("  pihux peer ask \"<query>\"")
			fmt.Println("  pihux peer sync")
			os.Exit(1)
		}
		peerSub := strings.ToLower(os.Args[2])
		orch, err := initOrchestrator(*dataDir)
		if err != nil {
			log.Fatalf("Init failed: %v", err)
		}
		defer orch.dbMgr.Close()

		peerMgr := bridge.NewPeerManager("", "", orch.dbMgr, func(ctx context.Context, q string) (string, error) {
			return orch.ExecuteQuery(ctx, q, false)
		})
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		switch peerSub {
		case "status":
			st := peerMgr.GetStatus(ctx)
			printPeerStatus(st)

		case "ask":
			if len(os.Args) < 4 {
				fmt.Println("Usage: pihux peer ask \"<query>\"")
				os.Exit(1)
			}
			query := strings.Join(os.Args[3:], " ")
			fmt.Printf("[Peer Bridge] Sending query to active peer node: %q\n", query)
			ans, err := peerMgr.Ask(ctx, query)
			if err != nil {
				fmt.Printf("[Peer Bridge Error] %v\n", err)
				os.Exit(1)
			}
			fmt.Printf("[Peer Response]\n%s\n", ans)

		case "sync":
			synced, err := peerMgr.SyncPendingOutbound(ctx)
			if err != nil {
				fmt.Printf("[Peer Sync Error] %v\n", err)
				os.Exit(1)
			}
			fmt.Printf("[Peer Sync OK] Successfully synchronized %d pending escalation item(s)\n", synced)

		default:
			fmt.Printf("Unknown peer subcommand: %s (choose: status, ask, sync)\n", peerSub)
			os.Exit(1)
		}

	case "guide":
		printGuide()

	default:
		printUsage()
	}
}

func isFileSearchQuery(q string) (bool, string) {
	lower := strings.ToLower(strings.TrimSpace(q))
	prefixes := []string{
		"find file ", "find files ", "find ", "search file ", "search files ",
		"locate file ", "locate files ", "locate ", "where is file ", "where is ",
		"where are ", "which script ", "which file ", "show me the file ", "kahan hai file ", "file dhundo ",
	}
	for _, p := range prefixes {
		if strings.HasPrefix(lower, p) {
			target := strings.TrimSpace(q[len(p):])
			if target != "" {
				return true, target
			}
		}
	}
	return false, ""
}

func formatFileSearchResults(res *indexer.SearchResult) string {
	if len(res.Hits) == 0 {
		return fmt.Sprintf("No matching files found for: %q", res.Query)
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Found %d matching file(s) for: %q (Tier: %s)\n", len(res.Hits), res.Query, res.Tier))
	if len(res.ExpandedFrom) > 0 {
		sb.WriteString(fmt.Sprintf("  (Expanded via Gemini: %s)\n", strings.Join(res.ExpandedFrom, ", ")))
	}
	sb.WriteString("--------------------------------------------------------------------------------\n")
	for i, h := range res.Hits {
		timeAgo := formatTimeAgo(h.ModTime)
		sb.WriteString(fmt.Sprintf("[%d] %s (%s | %s)\n", i+1, h.Path, indexer.FormatBytes(h.SizeBytes), timeAgo))
		if h.Snippet != "" {
			snippet := h.Snippet
			if len(snippet) > 120 {
				snippet = snippet[:120] + "..."
			}
			sb.WriteString(fmt.Sprintf("    Snippet: %s\n", snippet))
		}
	}
	return strings.TrimRight(sb.String(), "\n")
}

func formatTimeAgo(t time.Time) string {
	diff := time.Since(t)
	if diff < time.Minute {
		return "just now"
	}
	if diff < time.Hour {
		return fmt.Sprintf("%dm ago", int(diff.Minutes()))
	}
	if diff < 24*time.Hour {
		return fmt.Sprintf("%dh ago", int(diff.Hours()))
	}
	days := int(diff.Hours() / 24)
	return fmt.Sprintf("%dd ago", days)
}

func runIndex(o *Orchestrator, dirs []string) {
	fmt.Printf("[*] Starting FTS5 Incremental Indexing across %d directories...\n", len(dirs))
	report, err := o.indexer.IndexDirectories(context.Background(), dirs)
	if err != nil {
		log.Fatalf("Indexing failed: %v", err)
	}
	fmt.Println("==================================================================")
	fmt.Println(" PihuX Sub-Millisecond FTS5 File Indexer Report")
	fmt.Println("==================================================================")
	fmt.Printf("  Directories Scanned: %s\n", strings.Join(report.DirectoriesScanned, ", "))
	fmt.Printf("  Total Files Scanned: %d\n", report.TotalScanned)
	fmt.Printf("  Total Files Indexed: %d\n", report.TotalIndexed)
	fmt.Printf("  Unchanged / Skipped: %d\n", report.TotalSkipped)
	fmt.Printf("  Indexing Duration:   %s\n", report.Duration)
	fmt.Printf("  Indexing Speed:      %.1f files/sec\n", report.FilesPerSec)
	fmt.Println("==================================================================")
}

func runFind(o *Orchestrator, query string) {
	res, err := o.indexer.Search(context.Background(), query, 10)
	if err != nil {
		log.Fatalf("Search failed: %v", err)
	}
	output := formatFileSearchResults(res)
	todayTokens, _ := o.dbMgr.GetTodayTotalTokens("")
	telemetryFooter := fmt.Sprintf("\n[Route: %s | Tokens: In=%d Out=%d Total=%d | Today: %d | %dms]",
		res.Tier, res.PromptTokens, res.OutputTokens, res.TotalTokens, todayTokens, res.Duration.Milliseconds())
	fmt.Println(output + telemetryFooter)
}

func printPeerStatus(st *bridge.PeerStatus) {
	fmt.Println("==================================================================")
	fmt.Println(" PihuX Peer Bridge Status & Mesh Telemetry")
	fmt.Println("==================================================================")
	fmt.Printf("  Target Node URL:    %s\n", st.NodeURL)
	fmt.Printf("  Online Status:      %v\n", st.Online)
	if st.Online {
		fmt.Printf("  Device Name:        %s\n", st.DeviceName)
		fmt.Printf("  OS / Architecture:  %s\n", st.OSArch)
		fmt.Printf("  Role:               %s\n", st.Role)
		fmt.Printf("  Brain Mode:         %s\n", st.BrainMode)
		fmt.Printf("  Ollama Model:       %s\n", st.OllamaModel)
		fmt.Printf("  Round-Trip Latency: %d ms\n", st.LatencyMs)
		fmt.Printf("  Last Seen:          %s\n", st.LastSeen.Format(time.RFC3339))
	} else if st.Error != "" {
		fmt.Printf("  Error / Offline:    %s\n", st.Error)
	}
	fmt.Printf("  Pending Escalations:%d\n", st.PendingOutbound)
	fmt.Println("==================================================================")
}

func printGuide() {
	guidePaths := []string{
		"HOW_TO_USE_PIHUX.md",
		filepath.Join(os.Getenv("USERPROFILE"), "projects", "pihux", "HOW_TO_USE_PIHUX.md"),
		filepath.Join(os.Getenv("HOME"), "projects", "pihux", "HOW_TO_USE_PIHUX.md"),
		filepath.Join(os.Getenv("HOME"), ".pihux", "HOW_TO_USE_PIHUX.md"),
	}
	for _, p := range guidePaths {
		if p == "" {
			continue
		}
		if data, err := os.ReadFile(p); err == nil {
			fmt.Println(string(data))
			return
		}
	}
	fmt.Println("Guide file HOW_TO_USE_PIHUX.md not found. Run 'pihux doctor' to check installation.")
}

func enqueueShortcut(dataDir, taskType, payload, effort string, force bool) {
	orch, err := initOrchestrator(dataDir)
	if err != nil {
		log.Fatalf("Init failed: %v", err)
	}
	defer orch.dbMgr.Close()
	job, created, err := orch.dbMgr.EnqueueJob(taskType, payload, effort, force)
	if err != nil {
		log.Fatalf("Enqueue failed: %v", err)
	}
	action := "DEDUPLICATED"
	if created {
		action = "ENQUEUED"
	}
	fmt.Printf("[%s] id=%d type=%s effort=%s status=%s key=%s\n", action, job.ID, job.TaskType, job.Effort, job.Status, job.IdempotencyKey)
}

func runStartDaemon(port, workers int, dataDir string) {
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	if conn, err := net.DialTimeout("tcp", addr, 350*time.Millisecond); err == nil {
		_ = conn.Close()
		fmt.Printf("PihuX v2.0 running on http://%s (%d workers)\n", addr, workers)
		return
	}
	exePath, err := os.Executable()
	if err != nil {
		log.Fatalf("Failed to resolve executable path: %v", err)
	}
	args := []string{"serve", "--port", strconv.Itoa(port), "--workers", strconv.Itoa(workers)}
	if dataDir != "" && dataDir != "data" {
		args = append(args, "--data", dataDir)
	}
	cmd := exec.Command(exePath, args...)
	worker.SetDetachedProcAttr(cmd)
	if err := cmd.Start(); err != nil {
		log.Fatalf("Failed to start background daemon: %v", err)
	}
	_ = cmd.Process.Release()
	fmt.Printf("PihuX v2.0 running on http://%s (%d workers)\n", addr, workers)
}

func parseSinceTimestamp(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	layouts := []string{
		time.RFC3339,
		"2006-01-02 15:04:05-07:00",
		"2006-01-02 15:04:05Z07:00",
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05",
		"2006-01-02",
	}
	for _, layout := range layouts {
		if t, err := time.ParseInLocation(layout, raw, time.Local); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("unrecognized --since timestamp %q (use YYYY-MM-DD HH:MM:SS+05:30 or RFC3339)", raw)
}

func runStatus(o *Orchestrator, sinceRaw string) {
	stats, err := o.dbMgr.GetQueueStats()
	if err != nil {
		log.Fatalf("Status failed: %v", err)
	}
	fmt.Println("==================================================================")
	fmt.Println(" PihuX v2.0 Autonomous Queue & Worker Status")
	fmt.Println("==================================================================")
	fmt.Printf("  %-14s %d\n", "PENDING:", stats.CountsByStatus[db.JobStatusPending])
	fmt.Printf("  %-14s %d\n", "RUNNING:", stats.CountsByStatus[db.JobStatusRunning])
	fmt.Printf("  %-14s %d\n", "DONE:", stats.CountsByStatus[db.JobStatusDone])
	fmt.Printf("  %-14s %d\n", "FAILED:", stats.CountsByStatus[db.JobStatusFailed])
	fmt.Printf("  %-14s %d\n", "QUARANTINED:", stats.CountsByStatus[db.JobStatusQuarantined])
	fmt.Printf("  %-14s %d\n", "TOTAL JOBS:", stats.TotalJobs)
	fmt.Printf("  %-14s %d\n", "TODAY TOKENS:", stats.TodayTokensUsed)
	if len(stats.ActiveBreakers) == 0 {
		fmt.Println("  ACTIVE BREAKERS: 0")
	} else {
		fmt.Printf("  ACTIVE BREAKERS: %d\n", len(stats.ActiveBreakers))
		for _, cb := range stats.ActiveBreakers {
			fmt.Printf("    - %s (fails=%d, cooldown_until=%s)\n", cb.ErrorSig, cb.FailCount, cb.CooldownUntil)
		}
	}

	if strings.TrimSpace(sinceRaw) != "" {
		sinceUTC, parseErr := parseSinceTimestamp(sinceRaw)
		if parseErr != nil {
			log.Fatalf("Invalid --since: %v", parseErr)
		}
		slice, sErr := o.dbMgr.GetStatsSince(sinceUTC)
		if sErr != nil {
			log.Fatalf("Since stats failed: %v", sErr)
		}
		fmt.Println("------------------------------------------------------------------")
		fmt.Printf(" Unified All-Time History: %d jobs (%d tokens) | %d ledger reqs (%d tokens)\n",
			slice.AllTimeJobs, slice.AllTimeJobTokens, slice.AllTimeLedgerReqs, slice.AllTimeLedgerTokens)
		fmt.Printf(" Fresh Slice (>= %s):\n", sinceRaw)
		fmt.Printf("   Jobs: %d (%d tokens) | Ledger Reqs: %d (%d tokens) | Combined: %d tokens\n",
			slice.SliceJobs, slice.SliceJobTokens, slice.SliceLedgerReqs, slice.SliceLedgerTokens,
			slice.SliceJobTokens+slice.SliceLedgerTokens)
		if len(slice.ByTaskType) > 0 {
			for _, tt := range slice.ByTaskType {
				fmt.Printf("   - %-10s count=%d done=%d failed=%d tokens=%d\n",
					tt.TaskType, tt.Count, tt.Done, tt.Failed, tt.TokensUsed)
			}
		} else {
			fmt.Println("   - No jobs recorded in fresh window yet.")
		}
	}
	fmt.Println("==================================================================")
}

func printUsage() {
	fmt.Print(Banner)
	fmt.Println("Usage:")
	fmt.Println("  pihux chat                          Start interactive REPL terminal")
	fmt.Println("  pihux run \"<query>\"                 Execute single autonomous task")
	fmt.Println("  pihux ask \"<query>\"                 Headless natural language query alias")
	fmt.Println("  pihux call <target> [--dry-run]     Directly dial contact or phone number via Mobile Bridge")
	fmt.Println("  pihux guide                         Print comprehensive user manual & cheat sheet")
	fmt.Println("  pihux find \"<query>\"                2-Tier sub-ms file search (< 5ms BM25 + Gemini expansion)")
	fmt.Println("  pihux index <dir1> [dir2..]         Incrementally index local directories with SQLite FTS5")
	fmt.Println("  pihux slice <file> <start> <end>    Stream line-bounded window without loading whole file")
	fmt.Println("  pihux repomap [path]                Generate ultra-compact ~120-token repository symbol map")
	fmt.Println("  pihux stream-search <file> <regex>  Memory-bounded (<15MB RAM) stream search in 100MB+ logs/CSVs")
	fmt.Println("  pihux patch <file> <search> <repl>  Unique search-replace with syntax verification & auto-rollback")
	fmt.Println("  pihux doctor                        Execute full system health diagnostics")
	fmt.Println("  pihux tokens (or stats)             Display exact token consumption, savings ratio & 7-day ledger")
	fmt.Println("  pihux peer status                   Inspect peer bridge connection & latency to mobile/laptop")
	fmt.Println("  pihux peer ask \"<query>\"            Send query over authenticated bridge to active peer node")
	fmt.Println("  pihux peer sync                     Synchronize offline queued outbound escalation requests")
	fmt.Println("  pihux start                         Start headless daemon silently on :8765 (4 workers)")
	fmt.Println("  pihux status                        Show queue counts, circuit breakers & daily tokens")
	fmt.Println("  pihux check                         Enqueue 0-token Data Vault watchdog health check")
	fmt.Println("  pihux discover                      Enqueue 0-token DuckDB market anomaly scan")
	fmt.Println("  pihux backtest                      Enqueue 0-token strategy dropzone walk-forward sweep")
	fmt.Println("  pihux ask \"<prompt>\"                Enqueue headless Hydrogen agent task")
	fmt.Println("  pihux brief                         Generate 0-token daily morning brief in 03_GOLD/daily_runs")
	fmt.Println("  pihux serve --port 8765 --workers 4 Run HTTP server & 4-worker pool in foreground")
	fmt.Println("  pihux enqueue --type <t> \"<payload>\" Enqueue custom job (shell|backtest|agent|discover|selfheal)")
}
