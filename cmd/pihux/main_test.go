package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHTTPDashboardAndAPIs(t *testing.T) {
	tmpDir := t.TempDir()
	mockBridge := t.TempDir()

	// Create mock fast_dial.py and fast_wa.py so POST /api/sop dry_run=true never touches a phone
	if err := os.WriteFile(filepath.Join(mockBridge, "fast_dial.py"), []byte("import sys\nprint('MOCK_DIAL:' + '|'.join(sys.argv[1:]))\n"), 0o600); err != nil {
		t.Fatalf("write fast_dial mock: %v", err)
	}
	if err := os.WriteFile(filepath.Join(mockBridge, "fast_wa.py"), []byte("import sys\nprint('MOCK_WA:' + '|'.join(sys.argv[1:]))\n"), 0o600); err != nil {
		t.Fatalf("write fast_wa mock: %v", err)
	}
	t.Setenv("MOBILE_AI_BRIDGE_DIR", mockBridge)

	orch, err := initOrchestrator(tmpDir)
	if err != nil {
		t.Fatalf("initOrchestrator failed: %v", err)
	}
	defer orch.dbMgr.Close()

	srv := httptest.NewServer(newHTTPHandler(orch, nil))
	defer srv.Close()

	// 1. GET / -> 200 OK HTML
	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatalf("GET / failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on GET /, got %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("expected text/html Content-Type, got %s", ct)
	}

	// 2. GET /api/health -> 200 OK JSON (including watchdog telemetry)
	wdPath := filepath.Join(tmpDir, "watchdog_status.json")
	if err := os.WriteFile(wdPath, []byte(`{"adb_connected":true,"adb_target":"10.234.123.210:5555","termux_ssh_reachable":false,"contacts_sha256":"abc123","last_sync_at":"2026-11-26T15:45:00Z","reconnect_count":1}`), 0o600); err != nil {
		t.Fatalf("write watchdog_status.json: %v", err)
	}
	t.Setenv("PIHUX_WATCHDOG_STATUS_FILE", wdPath)

	hResp, err := http.Get(srv.URL + "/api/health")
	if err != nil {
		t.Fatalf("GET /api/health failed: %v", err)
	}
	defer hResp.Body.Close()
	if hResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on GET /api/health, got %d", hResp.StatusCode)
	}
	var healthBody map[string]any
	if err := json.NewDecoder(hResp.Body).Decode(&healthBody); err != nil {
		t.Fatalf("decode /api/health JSON failed: %v", err)
	}
	if healthBody["status"] != "healthy" {
		t.Fatalf("expected status=healthy, got %v", healthBody["status"])
	}
	for _, key := range []string{"uptime", "adb", "contacts_db", "sop_logs", "watchdog"} {
		if _, ok := healthBody[key]; !ok {
			t.Fatalf("expected key %q in /api/health response", key)
		}
	}

	// 3. POST /api/sop without token -> 401 Unauthorized
	t.Setenv("PIHUX_API_TOKEN", "test-secret-token-123")
	callPayload := []byte(`{"command":"call","target":"mom","dry_run":true}`)
	unauthResp, err := http.Post(srv.URL+"/api/sop", "application/json", bytes.NewReader(callPayload))
	if err != nil {
		t.Fatalf("POST /api/sop unauth failed: %v", err)
	}
	unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized without token, got %d", unauthResp.StatusCode)
	}

	// 4. POST /api/sop with valid Bearer token -> 200 OK (call)
	reqCall, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/sop", bytes.NewReader(callPayload))
	reqCall.Header.Set("Content-Type", "application/json")
	reqCall.Header.Set("Authorization", "Bearer test-secret-token-123")
	sResp, err := http.DefaultClient.Do(reqCall)
	if err != nil {
		t.Fatalf("POST /api/sop call failed: %v", err)
	}
	defer sResp.Body.Close()
	if sResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on POST /api/sop call, got %d", sResp.StatusCode)
	}
	var sopBody map[string]any
	if err := json.NewDecoder(sResp.Body).Decode(&sopBody); err != nil {
		t.Fatalf("decode /api/sop JSON failed: %v", err)
	}
	if sopBody["handled"] != true || sopBody["zero_tokens"] != true {
		t.Fatalf("expected handled=true and zero_tokens=true, got %+v", sopBody)
	}
	if summary, _ := sopBody["summary"].(string); !strings.Contains(summary, "MOCK_DIAL:mom|--dry-run") {
		t.Fatalf("expected dry-run mock dial output, got %q", summary)
	}

	// 5. Rapid duplicate POST /api/sop -> 429 Too Many Requests
	reqDup, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/sop", bytes.NewReader(callPayload))
	reqDup.Header.Set("Content-Type", "application/json")
	reqDup.Header.Set("Authorization", "Bearer test-secret-token-123")
	dupResp, err := http.DefaultClient.Do(reqDup)
	if err != nil {
		t.Fatalf("POST /api/sop dup failed: %v", err)
	}
	dupResp.Body.Close()
	if dupResp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 Too Many Requests on rapid duplicate, got %d", dupResp.StatusCode)
	}

	// 6. POST /api/sop with dry_run=true (wa) -> 200 OK
	waPayload := []byte(`{"command":"wa","target":"mom","message":"Good Morning","dry_run":true}`)
	reqWa, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/sop", bytes.NewReader(waPayload))
	reqWa.Header.Set("Content-Type", "application/json")
	reqWa.Header.Set("Authorization", "Bearer test-secret-token-123")
	wResp, err := http.DefaultClient.Do(reqWa)
	if err != nil {
		t.Fatalf("POST /api/sop wa failed: %v", err)
	}
	defer wResp.Body.Close()
	if wResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on POST /api/sop wa, got %d", wResp.StatusCode)
	}
	var waBody map[string]any
	if err := json.NewDecoder(wResp.Body).Decode(&waBody); err != nil {
		t.Fatalf("decode /api/sop wa JSON failed: %v", err)
	}
	if summary, _ := waBody["summary"].(string); !strings.Contains(summary, "MOCK_WA:mom|--text|Good Morning|--dry-run") {
		t.Fatalf("expected dry-run mock wa output, got %q", summary)
	}
}

func TestPOSTAPIJobsAuthAndNoHardcodedFallbacks(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("PIHUX_API_TOKEN", "test-jobs-bearer-token")

	orch, err := initOrchestrator(tmpDir)
	if err != nil {
		t.Fatalf("initOrchestrator failed: %v", err)
	}
	defer orch.dbMgr.Close()

	srv := httptest.NewServer(newHTTPHandler(orch, nil))
	defer srv.Close()

	jobPayload := []byte(`{"task_type":"shell","payload":"echo auth_test","effort":"low"}`)

	// 1. Unauthenticated POST /api/jobs -> 401 Unauthorized, no wildcard CORS
	unauthResp, err := http.Post(srv.URL+"/api/jobs", "application/json", bytes.NewReader(jobPayload))
	if err != nil {
		t.Fatalf("unauth POST /api/jobs failed: %v", err)
	}
	unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized on unauth POST /api/jobs, got %d", unauthResp.StatusCode)
	}
	if cors := unauthResp.Header.Get("Access-Control-Allow-Origin"); cors == "*" {
		t.Fatalf("expected no wildcard CORS on POST /api/jobs, got %q", cors)
	}

	// 2. Authenticated POST /api/jobs -> 201 Created
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/jobs", bytes.NewReader(jobPayload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer test-jobs-bearer-token")
	authResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("auth POST /api/jobs failed: %v", err)
	}
	authResp.Body.Close()
	if authResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 Created on auth POST /api/jobs, got %d", authResp.StatusCode)
	}

	// 3. Verify getOrCreateAPIToken never returns static fallback literals
	t.Setenv("PIHUX_API_TOKEN", "")
	t.Setenv("PIHUX_TOKEN_FILE", tmpDir+"\\.pihux_token")
	tok := getOrCreateAPIToken()
	if tok == "" || tok == "pihux-fallback-token" || tok == "pihux-secret-token" {
		t.Fatalf("unexpected static fallback token: %q", tok)
	}
}
