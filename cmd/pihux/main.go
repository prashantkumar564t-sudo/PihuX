package main

import (
	"bufio"
	"context"
	"crypto/subtle"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"pihux/internal/bridge"
	"pihux/internal/coder"
	"pihux/internal/db"
	"pihux/internal/doctor"
	"pihux/internal/indexer"
	"pihux/internal/router"
	"pihux/internal/rpc"
	"pihux/internal/security"
	"pihux/internal/sop"
)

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

	pythonBin := "python3"
	if p, err := os.Stat("/data/data/com.termux/files/usr/bin/python3"); err == nil && !p.IsDir() {
		pythonBin = "/data/data/com.termux/files/usr/bin/python3"
	} else if p, err := os.Stat("/data/data/com.termux/files/usr/bin/python"); err == nil && !p.IsDir() {
		pythonBin = "/data/data/com.termux/files/usr/bin/python"
	}

	workerPath := filepath.Join("worker", "worker.py")
	if _, err := os.Stat(workerPath); err != nil {
		if home, err := os.UserHomeDir(); err == nil {
			alt := filepath.Join(home, "pihux", "worker", "worker.py")
			if _, statErr := os.Stat(alt); statErr == nil {
				workerPath = alt
			}
		}
	}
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

		telemetryFooter := fmt.Sprintf("\n[Route: sop | Tokens: In=0 Out=0 Total=0 | <15ms Cold Boot | %dms]", sopLatency)
		return string(resBytes) + telemetryFooter, nil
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
	case "folder_organizer", "auto_backup", "github_manifest_sync", "browser_cdp", "notebooklm_automate":
		// On-demand Python RPC execution (spawn -> execute -> terminate -> RAM < 10 MB)
		rpcResp, err := o.rpcClient.Execute(ctx, decision.Action, decision.Params)
		if err != nil {
			executionOutput = fmt.Sprintf("Python RPC Worker Error: %v", err)
			if decision.Action == "recipe" {
				_, _ = o.dbMgr.RecordRecipeFailure(decision.Target)
			}
		} else {
			executionOutput = string(rpcResp.Result)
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
		if line == "exit" || line == "quit" {
			fmt.Println("Shutting down PihuX. Goodbye!")
			break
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

func runServer(o *Orchestrator, port int) {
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

	mux.HandleFunc("/health", enableCORS(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":    "healthy",
			"version":   "1.1.0",
			"framework": "PihuX Production Hardened Hybrid Agent",
			"timestamp": time.Now().UTC().Format(time.RFC3339),
		})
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
				expectedToken = "pihux-secret-token"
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

	peerMgr := bridge.NewPeerManager("", "", o.dbMgr, func(ctx context.Context, q string) (string, error) {
		return o.ExecuteQuery(ctx, q, false)
	})

	mux.HandleFunc("/api/peer/status", enableCORS(peerMgr.HandlePeerStatusHTTP))
	mux.HandleFunc("/api/peer/ask", enableCORS(peerMgr.HandlePeerAskHTTP))
	mux.HandleFunc("/api/peer/sync", enableCORS(peerMgr.HandlePeerSyncHTTP))

	// Start 30s background peer discovery & escalation sync loop
	peerMgr.StartBackgroundSync(context.Background(), 30*time.Second)

	addr := fmt.Sprintf(":%d", port)
	fmt.Printf("%s\nStarting PihuX JSON-RPC HTTP Server on http://localhost%s\nCORS enabled for Web UI & Cloudflare Tunnel.\nSSE stream available at http://localhost%s/stream?trace_id=...\n", Banner, addr, addr)
	server := &http.Server{
		Addr:         addr,
		Handler:      mux,
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 30 * time.Second,
	}

	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("Server failed: %v", err)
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
		runCmd := flag.NewFlagSet("run", flag.ExitOnError)
		runCmd.StringVar(dataDir, "data", "data", "Path to SQLite database directory")
		_ = runCmd.Parse(os.Args[2:])
		args := runCmd.Args()
		if len(args) == 0 {
			fmt.Println("Usage: pihux run \"<query>\"")
			os.Exit(1)
		}
		orch, err := initOrchestrator(*dataDir)
		if err != nil {
			log.Fatalf("Init failed: %v", err)
		}
		defer orch.dbMgr.Close()
		runOneShot(orch, strings.Join(args, " "))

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
		serveCmd.StringVar(dataDir, "data", "data", "Path to SQLite database directory")
		_ = serveCmd.Parse(os.Args[2:])

		orch, err := initOrchestrator(*dataDir)
		if err != nil {
			log.Fatalf("Init failed: %v", err)
		}
		defer orch.dbMgr.Close()
		runServer(orch, *port)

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

func printUsage() {
	fmt.Print(Banner)
	fmt.Println("Usage:")
	fmt.Println("  pihux chat                          Start interactive REPL terminal")
	fmt.Println("  pihux run \"<query>\"                 Execute single autonomous task")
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
	fmt.Println("  pihux serve --port 8765             Start CORS-enabled JSON-RPC HTTP server & SSE stream")
}
