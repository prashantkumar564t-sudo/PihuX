package security

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestPathJailValidation(t *testing.T) {
	tmpWorkspace, err := os.MkdirTemp("", "pihux_workspace_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpWorkspace)

	guard := NewSecurityGuard(tmpWorkspace, "test_secret_key")

	// 1. Safe path inside workspace
	safeFile := filepath.Join(tmpWorkspace, "notes", "todo.txt")
	validated, err := guard.ValidateSafePath("notes/todo.txt")
	if err != nil {
		t.Fatalf("ValidateSafePath failed for safe relative path: %v", err)
	}
	if filepath.Clean(validated) != filepath.Clean(safeFile) {
		t.Fatalf("expected '%s', got '%s'", safeFile, validated)
	}

	// 2. Traversal attempt using ../
	_, err = guard.ValidateSafePath("../../secret.txt")
	if err == nil {
		t.Fatalf("expected error for path traversal ../../secret.txt, got nil")
	}

	// 3. Absolute path outside workspace
	outsidePath := filepath.Join(os.TempDir(), "malicious.sh")
	_, err = guard.ValidateSafePath(outsidePath)
	if err == nil {
		t.Fatalf("expected error for outside path '%s', got nil", outsidePath)
	}
}

func TestRiskTierClassification(t *testing.T) {
	if ClassifyAction("system_health") != Tier1Safe {
		t.Fatalf("expected Tier1Safe for system_health")
	}
	if ClassifyAction("folder_organizer") != Tier2Controlled {
		t.Fatalf("expected Tier2Controlled for folder_organizer")
	}
	if ClassifyAction("file_delete") != Tier3Dangerous {
		t.Fatalf("expected Tier3Dangerous for file_delete")
	}
}

func TestRiskGateInteractiveApproval(t *testing.T) {
	guard := NewSecurityGuard("", "test_secret")

	// Simulate interactive "y\n"
	guard.Stdin = bytes.NewBufferString("y\n")
	guard.Stdout = &bytes.Buffer{}

	approved, err := guard.AuthorizeAction("file_delete", "important.txt", nil, true)
	if err != nil || !approved {
		t.Fatalf("expected approval on 'y': %v, %v", err, approved)
	}

	// Simulate interactive "n\n"
	guard.Stdin = bytes.NewBufferString("n\n")
	approved, err = guard.AuthorizeAction("file_delete", "important.txt", nil, true)
	if err == nil || approved {
		t.Fatalf("expected rejection on 'n'")
	}

	// Non-interactive without approved=true should fail
	approved, err = guard.AuthorizeAction("file_delete", "important.txt", nil, false)
	if err == nil || approved {
		t.Fatalf("expected rejection on non-interactive without flag")
	}

	// Non-interactive with approved=true should pass
	approved, err = guard.AuthorizeAction("file_delete", "important.txt", map[string]any{"approved": true}, false)
	if err != nil || !approved {
		t.Fatalf("expected approval with approved=true param: %v", err)
	}
}

func TestCryptographicToolReceipt(t *testing.T) {
	guard := NewSecurityGuard("", "my_key")
	rcpt := guard.GenerateToolReceipt("task_1", "file_delete", "test.txt", Tier3Dangerous, true, map[string]any{"force": true})

	if rcpt.Signature == "" || rcpt.ParamsHash == "" {
		t.Fatalf("expected non-empty signature and params hash")
	}
	if rcpt.Tier != int(Tier3Dangerous) {
		t.Fatalf("expected tier 3, got %d", rcpt.Tier)
	}
}
