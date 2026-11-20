package bridge

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"pihux/internal/db"
)

// PeerStatus represents the diagnostic and discovery state of a peer node.
type PeerStatus struct {
	Online         bool      `json:"online"`
	NodeURL        string    `json:"node_url"`
	DeviceName     string    `json:"device_name"`
	OSArch         string    `json:"os_arch"`
	Role           string    `json:"role"`
	BrainMode      string    `json:"brain_mode"`
	OllamaModel    string    `json:"ollama_model"`
	PendingOutbound int      `json:"pending_outbound"`
	LatencyMs      int64     `json:"latency_ms"`
	LastSeen       time.Time `json:"last_seen"`
	Error          string    `json:"error,omitempty"`
}

// QueryExecutor defines a callback for executing local queries on behalf of a peer.
type QueryExecutor func(ctx context.Context, query string) (string, error)

// PeerManager handles discovery, RPC queries, and background synchronization between nodes.
type PeerManager struct {
	mu           sync.RWMutex
	peerNodeURL  string
	bearerToken  string
	dbMgr        *db.DBManager
	executor     QueryExecutor
	httpClient   *http.Client
	lastHandshake time.Time
}

// NewPeerManager creates a peer bridge manager.
func NewPeerManager(peerNodeURL, bearerToken string, dbMgr *db.DBManager, exec QueryExecutor) *PeerManager {
	if peerNodeURL == "" {
		peerNodeURL = os.Getenv("PEER_NODE_URL")
	}
	if bearerToken == "" {
		bearerToken = os.Getenv("PIHUX_BEARER_TOKEN")
	}

	return &PeerManager{
		peerNodeURL: strings.TrimRight(peerNodeURL, "/"),
		bearerToken: bearerToken,
		dbMgr:       dbMgr,
		executor:    exec,
		httpClient: &http.Client{
			Timeout: 45 * time.Second,
		},
	}
}

// SetPeerURL dynamically updates the target peer URL.
func (p *PeerManager) SetPeerURL(urlStr string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.peerNodeURL = strings.TrimRight(urlStr, "/")
}

// GetPeerURL returns the currently configured target peer URL.
func (p *PeerManager) GetPeerURL() string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.peerNodeURL
}

// AutoDiscoverCandidateURLs returns candidate addresses for the mobile/laptop peer.
func (p *PeerManager) AutoDiscoverCandidateURLs() []string {
	var candidates []string

	p.mu.RLock()
	configured := p.peerNodeURL
	p.mu.RUnlock()

	if configured != "" {
		candidates = append(candidates, configured)
	}

	// 1. Check ~/.ssh/config for termux HostName
	if home, err := os.UserHomeDir(); err == nil {
		sshCfgPath := filepath.Join(home, ".ssh", "config")
		if data, err := os.ReadFile(sshCfgPath); err == nil {
			lines := strings.Split(string(data), "\n")
			for _, line := range lines {
				line = strings.TrimSpace(line)
				if strings.HasPrefix(line, "HostName ") {
					ip := strings.TrimSpace(strings.TrimPrefix(line, "HostName "))
					if ip != "" && !strings.Contains(ip, "localhost") {
						candidates = append(candidates, fmt.Sprintf("http://%s:8765", ip))
					}
				}
			}
		}
	}

	// 2. Default candidate IPs (common local subnet and Android Hotspot gateway IPs)
	defaultCandidates := []string{
		"http://127.0.0.1:8765",
		"http://192.168.43.1:8765",  // Standard Android Wi-Fi hotspot gateway
		"http://192.168.1.100:8765", // Common local LAN node
		"http://192.168.0.100:8765",
	}

	for _, dc := range defaultCandidates {
		alreadyExists := false
		for _, c := range candidates {
			if c == dc {
				alreadyExists = true
				break
			}
		}
		if !alreadyExists {
			candidates = append(candidates, dc)
		}
	}

	return candidates
}

// GetStatus checks candidate URLs and returns the status of the peer node.
func (p *PeerManager) GetStatus(ctx context.Context) *PeerStatus {
	candidates := p.AutoDiscoverCandidateURLs()

	for _, cand := range candidates {
		t0 := time.Now()
		probeCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
		req, err := http.NewRequestWithContext(probeCtx, "GET", cand+"/api/peer/status", nil)
		if err != nil {
			cancel()
			continue
		}

		if p.bearerToken != "" {
			req.Header.Set("Authorization", "Bearer "+p.bearerToken)
		}

		resp, err := p.httpClient.Do(req)
		cancel()
		if err != nil || resp.StatusCode != http.StatusOK {
			if resp != nil {
				resp.Body.Close()
			}
			continue
		}

		var st PeerStatus
		decErr := json.NewDecoder(resp.Body).Decode(&st)
		resp.Body.Close()
		if decErr == nil {
			st.Online = true
			st.NodeURL = cand
			st.LatencyMs = time.Since(t0).Milliseconds()
			st.LastSeen = time.Now()

			p.mu.Lock()
			p.peerNodeURL = cand
			p.lastHandshake = st.LastSeen
			p.mu.Unlock()

			return &st
		}
	}

	return &PeerStatus{
		Online:  false,
		NodeURL: p.GetPeerURL(),
		Error:   "No peer node responded on candidate addresses (:8765)",
	}
}

// Ask sends an autonomous task or prompt to the peer node for execution.
func (p *PeerManager) Ask(ctx context.Context, query string) (string, error) {
	status := p.GetStatus(ctx)
	if !status.Online {
		return "", fmt.Errorf("peer node is offline: %s", status.Error)
	}

	payload := map[string]string{"query": query}
	bodyBytes, _ := json.Marshal(payload)

	req, err := http.NewRequestWithContext(ctx, "POST", status.NodeURL+"/api/peer/ask", bytes.NewReader(bodyBytes))
	if err != nil {
		return "", fmt.Errorf("failed to create peer request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if p.bearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+p.bearerToken)
	}

	resp, err := p.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("peer ask request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("peer returned HTTP %d: %s", resp.StatusCode, string(respBody))
	}

	var res struct {
		Output string `json:"output"`
		Error  string `json:"error,omitempty"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return "", fmt.Errorf("failed to parse peer response: %w", err)
	}
	if res.Error != "" {
		return "", fmt.Errorf("peer error: %s", res.Error)
	}

	return res.Output, nil
}

// SyncPendingOutbound sends un-synced outbound escalation records to the peer node.
func (p *PeerManager) SyncPendingOutbound(ctx context.Context) (int, error) {
	if p.dbMgr == nil || p.dbMgr.OutboundDB == nil {
		return 0, nil
	}

	rows, err := p.dbMgr.OutboundDB.QueryContext(ctx, `
		SELECT id, task_id, output, created_at 
		FROM queue_outbound 
		WHERE status = 'PENDING' OR status = 'ENQUEUED'
		LIMIT 10;
	`)
	if err != nil {
		if err == sql.ErrNoRows {
			return 0, nil
		}
		return 0, err
	}
	defer rows.Close()

	type OutboundItem struct {
		ID        int64  `json:"id"`
		TaskID    string `json:"task_id"`
		Output    string `json:"output"`
		CreatedAt int64  `json:"created_at"`
	}

	var items []OutboundItem
	for rows.Next() {
		var item OutboundItem
		if err := rows.Scan(&item.ID, &item.TaskID, &item.Output, &item.CreatedAt); err == nil {
			items = append(items, item)
		}
	}

	if len(items) == 0 {
		return 0, nil
	}

	status := p.GetStatus(ctx)
	if !status.Online {
		return 0, fmt.Errorf("peer offline, skipping sync")
	}

	payload, _ := json.Marshal(map[string]any{"items": items})
	req, err := http.NewRequestWithContext(ctx, "POST", status.NodeURL+"/api/peer/sync", bytes.NewReader(payload))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if p.bearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+p.bearerToken)
	}

	resp, err := p.httpClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		if resp != nil {
			resp.Body.Close()
		}
		return 0, fmt.Errorf("peer sync call failed")
	}
	resp.Body.Close()

	// Mark synced items as COMPLETED_SYNCED
	for _, it := range items {
		_, _ = p.dbMgr.OutboundDB.ExecContext(ctx, "UPDATE queue_outbound SET status = 'COMPLETED_SYNCED' WHERE id = ?", it.ID)
	}

	return len(items), nil
}

// StartBackgroundSync runs a 30s background ticker probing the peer and syncing pending outbounds.
func (p *PeerManager) StartBackgroundSync(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 30 * time.Second
	}

	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				syncCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
				_, _ = p.SyncPendingOutbound(syncCtx)
				cancel()
			}
		}
	}()
}

// ValidateAuth checks if the incoming request has valid Bearer token credentials.
func (p *PeerManager) ValidateAuth(r *http.Request) bool {
	if p.bearerToken == "" {
		return true // No token configured, allow open local bridge
	}

	authHeader := r.Header.Get("Authorization")
	expected := "Bearer " + p.bearerToken
	return strings.TrimSpace(authHeader) == expected
}

// HandlePeerStatusHTTP returns the local node's telemetry, role, and queue status.
func (p *PeerManager) HandlePeerStatusHTTP(w http.ResponseWriter, r *http.Request) {
	if !p.ValidateAuth(r) {
		http.Error(w, `{"error":"Unauthorized: Invalid Bearer Token"}`, http.StatusUnauthorized)
		return
	}

	pendingCount := 0
	if p.dbMgr != nil && p.dbMgr.OutboundDB != nil {
		_ = p.dbMgr.OutboundDB.QueryRow("SELECT count(*) FROM queue_outbound WHERE status = 'PENDING'").Scan(&pendingCount)
	}

	hostname, _ := os.Hostname()
	role := "laptop"
	if runtime.GOOS == "android" || strings.Contains(os.Getenv("PREFIX"), "com.termux") {
		role = "mobile_termux"
	}

	brainMode := os.Getenv("PIHUX_BRAIN_MODE")
	if brainMode == "" {
		brainMode = "ollama_first"
	}

	ollamaModel := os.Getenv("OLLAMA_MODEL")
	if ollamaModel == "" {
		ollamaModel = "smollm2:360m"
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(PeerStatus{
		Online:          true,
		NodeURL:         fmt.Sprintf("http://%s:8765", r.Host),
		DeviceName:      hostname,
		OSArch:          fmt.Sprintf("%s/%s", runtime.GOOS, runtime.GOARCH),
		Role:            role,
		BrainMode:       brainMode,
		OllamaModel:     ollamaModel,
		PendingOutbound: pendingCount,
		LastSeen:        time.Now(),
	})
}

// HandlePeerAskHTTP executes a query sent from a peer node.
func (p *PeerManager) HandlePeerAskHTTP(w http.ResponseWriter, r *http.Request) {
	if !p.ValidateAuth(r) {
		http.Error(w, `{"error":"Unauthorized: Invalid Bearer Token"}`, http.StatusUnauthorized)
		return
	}

	var req struct {
		Query string `json:"query"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Query) == "" {
		http.Error(w, `{"error":"Missing query parameter"}`, http.StatusBadRequest)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	if p.executor == nil {
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "No query executor configured on node"})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()

	output, err := p.executor(ctx, req.Query)
	if err != nil {
		_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
		return
	}

	_ = json.NewEncoder(w).Encode(map[string]any{"output": output})
}

// HandlePeerSyncHTTP receives synced outbound records from a peer node and queues them.
func (p *PeerManager) HandlePeerSyncHTTP(w http.ResponseWriter, r *http.Request) {
	if !p.ValidateAuth(r) {
		http.Error(w, `{"error":"Unauthorized: Invalid Bearer Token"}`, http.StatusUnauthorized)
		return
	}

	var payload struct {
		Items []struct {
			ID     int64  `json:"id"`
			TaskID string `json:"task_id"`
			Output string `json:"output"`
		} `json:"items"`
	}

	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		http.Error(w, `{"error":"Invalid payload"}`, http.StatusBadRequest)
		return
	}

	if p.dbMgr != nil && p.dbMgr.InboundDB != nil {
		for _, it := range payload.Items {
			payloadStr := fmt.Sprintf("peer_%s: %s", it.TaskID, it.Output)
			_, _ = p.dbMgr.EnqueueInbound(payloadStr)
		}
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status": "synced",
		"count":  len(payload.Items),
	})
}
