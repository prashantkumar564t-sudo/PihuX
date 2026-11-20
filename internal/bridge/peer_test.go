package bridge

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPeerManagerStatusAndAuth(t *testing.T) {
	token := "test_secret_token_123"
	execCalled := false
	execFn := func(ctx context.Context, q string) (string, error) {
		execCalled = true
		return "executed: " + q, nil
	}

	mgr := NewPeerManager("", token, nil, execFn)

	// Test 1: HandlePeerStatusHTTP with invalid auth
	req1 := httptest.NewRequest("GET", "/api/peer/status", nil)
	rec1 := httptest.NewRecorder()
	mgr.HandlePeerStatusHTTP(rec1, req1)
	if rec1.Code != http.StatusUnauthorized {
		t.Fatalf("Expected 401 Unauthorized, got %d", rec1.Code)
	}

	// Test 2: HandlePeerStatusHTTP with valid auth
	req2 := httptest.NewRequest("GET", "/api/peer/status", nil)
	req2.Header.Set("Authorization", "Bearer "+token)
	rec2 := httptest.NewRecorder()
	mgr.HandlePeerStatusHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("Expected 200 OK, got %d", rec2.Code)
	}
	if !strings.Contains(rec2.Body.String(), `"online":true`) {
		t.Fatalf("Expected online:true, got %s", rec2.Body.String())
	}

	// Test 3: HandlePeerAskHTTP with valid auth
	req3 := httptest.NewRequest("POST", "/api/peer/ask", strings.NewReader(`{"query":"ping"}`))
	req3.Header.Set("Authorization", "Bearer "+token)
	rec3 := httptest.NewRecorder()
	mgr.HandlePeerAskHTTP(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Fatalf("Expected 200 OK, got %d", rec3.Code)
	}
	if !strings.Contains(rec3.Body.String(), `"output":"executed: ping"`) {
		t.Fatalf("Expected output with executed query, got %s", rec3.Body.String())
	}
	if !execCalled {
		t.Fatal("Expected executor callback to be called")
	}
}
