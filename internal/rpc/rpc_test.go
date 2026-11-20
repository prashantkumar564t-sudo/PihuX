package rpc

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestRPCOnDemandExecution(t *testing.T) {
	// Create a minimal mock python worker script for testing
	tmpDir, err := os.MkdirTemp("", "rpc_test_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	mockWorker := filepath.Join(tmpDir, "mock_worker.py")
	mockCode := `import sys, json

for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    req = json.loads(line)
    method = req.get("method")
    params = req.get("params", {})
    req_id = req.get("id", 1)
    
    if method == "echo":
        resp = {"jsonrpc": "2.0", "id": req_id, "result": {"echoed": params.get("message", "")}}
    else:
        resp = {"jsonrpc": "2.0", "id": req_id, "result": {"status": "ok", "method": method}}
        
    sys.stdout.write(json.dumps(resp) + "\n")
    sys.stdout.flush()
    break
`
	if err := os.WriteFile(mockWorker, []byte(mockCode), 0644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	client := NewClient("python", mockWorker)
	ctx := context.Background()

	resp, err := client.Execute(ctx, "echo", map[string]any{"message": "hello pihux"})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}

	if resp == nil || string(resp.Result) == "" {
		t.Fatalf("expected non-empty result, got %+v", resp)
	}
}
