package sop

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pihux/internal/db"
)

func TestZeroTokenSOPGate(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "sop_test_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	mgr, err := db.NewDBManager(tmpDir)
	if err != nil {
		t.Fatalf("NewDBManager failed: %v", err)
	}
	defer mgr.Close()

	gate := NewGate(mgr)
	ctx := context.Background()

	// 1. Test system_health
	res, handled := gate.MatchAndExecute(ctx, "system health")
	if !handled || res == nil {
		t.Fatalf("expected system_health to be handled")
	}
	if !res.ZeroTokens || res.SOPName != "system_health" {
		t.Fatalf("expected ZeroTokens=true, got %+v", res)
	}

	// 2. Test check_battery
	res, handled = gate.MatchAndExecute(ctx, "check battery")
	if !handled || res == nil || res.SOPName != "check_battery" {
		t.Fatalf("expected check_battery to be handled, got %+v", res)
	}

	// 3. Test list_skills
	res, handled = gate.MatchAndExecute(ctx, "list skills")
	if !handled || res == nil || res.SOPName != "list_skills" {
		t.Fatalf("expected list_skills to be handled, got %+v", res)
	}

	// 4. Test sync_github_recipes
	res, handled = gate.MatchAndExecute(ctx, "sync github recipes")
	if !handled || res == nil || res.SOPName != "sync_github_recipes" {
		t.Fatalf("expected sync_github_recipes to be handled, got %+v", res)
	}

	// 5. Test unhandled query (should return handled = false)
	res, handled = gate.MatchAndExecute(ctx, "organize my downloads folder please")
	if handled || res != nil {
		t.Fatalf("expected non-SOP query to pass through, got %+v", res)
	}
}

func TestWhatsAppAndSendFileSOP(t *testing.T) {
	mockBridge := t.TempDir()
	fastWaMock := filepath.Join(mockBridge, "fast_wa.py")
	fastCtrlMock := filepath.Join(mockBridge, "fast_ctrl.py")
	sampleFile := filepath.Join(mockBridge, "sample.txt")

	if err := os.WriteFile(fastWaMock, []byte("import sys\nprint('MOCK_WA:' + '|'.join(sys.argv[1:]))\n"), 0o600); err != nil {
		t.Fatalf("write fast_wa mock: %v", err)
	}
	if err := os.WriteFile(fastCtrlMock, []byte("import sys\nprint('MOCK_CTRL:' + '|'.join(sys.argv[1:]))\n"), 0o600); err != nil {
		t.Fatalf("write fast_ctrl mock: %v", err)
	}
	if err := os.WriteFile(sampleFile, []byte("hello"), 0o600); err != nil {
		t.Fatalf("write sample file: %v", err)
	}

	t.Setenv("MOBILE_AI_BRIDGE_DIR", mockBridge)
	gate := NewGate(nil)
	ctx := context.Background()

	// 1. /wa <target> <msg> --dry-run
	res, handled := gate.MatchAndExecute(ctx, "/wa mom Good Morning --dry-run")
	if !handled || res == nil || res.SOPName != "whatsapp_send" || !res.ZeroTokens {
		t.Fatalf("expected /wa to be handled as whatsapp_send, got handled=%v res=%+v", handled, res)
	}
	if !strings.Contains(res.Summary, "MOCK_WA:mom|--text|Good Morning|--dry-run") {
		t.Fatalf("unexpected /wa dry-run summary: %s", res.Summary)
	}

	// 2. wa <target> <msg> (live args)
	res, handled = gate.MatchAndExecute(ctx, "wa bhaiya Reaching in 5 mins")
	if !handled || res == nil || res.SOPName != "whatsapp_send" {
		t.Fatalf("expected wa to be handled as whatsapp_send, got %+v", res)
	}
	if !strings.Contains(res.Summary, "MOCK_WA:bhaiya|--text|Reaching in 5 mins") {
		t.Fatalf("unexpected wa live summary: %s", res.Summary)
	}

	// 3. /sendfile <target> <filepath> --dry-run (valid file)
	res, handled = gate.MatchAndExecute(ctx, "/sendfile mom "+sampleFile+" --dry-run")
	if !handled || res == nil || res.SOPName != "whatsapp_file" || !res.ZeroTokens {
		t.Fatalf("expected /sendfile to be handled as whatsapp_file, got handled=%v res=%+v", handled, res)
	}
	if !strings.Contains(res.Summary, "MOCK_WA:mom|--files|"+sampleFile+"|--dry-run") {
		t.Fatalf("unexpected /sendfile dry-run summary: %s", res.Summary)
	}

	// 4. sendfile <target> <filepath> (live routes to fast_ctrl.py send-file)
	res, handled = gate.MatchAndExecute(ctx, "sendfile mom "+sampleFile)
	if !handled || res == nil || res.SOPName != "whatsapp_file" {
		t.Fatalf("expected sendfile live to be handled, got %+v", res)
	}
	if !strings.Contains(res.Summary, "MOCK_CTRL:send-file|mom|"+sampleFile) {
		t.Fatalf("unexpected sendfile live summary: %s", res.Summary)
	}

	// 5. sendfile missing file edge case
	missingPath := filepath.Join(mockBridge, "does_not_exist.pdf")
	res, handled = gate.MatchAndExecute(ctx, "sendfile mom "+missingPath+" --dry-run")
	if !handled || res == nil || res.SOPName != "whatsapp_file" {
		t.Fatalf("expected missing file to be handled by whatsapp_file SOP, got %+v", res)
	}
	if !strings.Contains(res.Summary, "File not found:") {
		t.Fatalf("expected File not found error summary, got: %s", res.Summary)
	}
}

func TestOpenAppSOP(t *testing.T) {
	mockBridge := t.TempDir()
	fastCtrlMock := filepath.Join(mockBridge, "fast_ctrl.py")
	if err := os.WriteFile(fastCtrlMock, []byte("import sys\nprint('MOCK_OPEN:' + '|'.join(sys.argv[1:]))\n"), 0o600); err != nil {
		t.Fatalf("write fast_ctrl mock: %v", err)
	}
	t.Setenv("MOBILE_AI_BRIDGE_DIR", mockBridge)
	gate := NewGate(nil)
	ctx := context.Background()

	// 1. /open setting --dry-run
	res, handled := gate.MatchAndExecute(ctx, "/open setting --dry-run")
	if !handled || res == nil || res.SOPName != "mobile_open" || !res.ZeroTokens {
		t.Fatalf("expected /open to be handled as mobile_open, got handled=%v res=%+v", handled, res)
	}
	if !strings.Contains(res.Summary, "MOCK_OPEN:open|setting|--dry-run") {
		t.Fatalf("unexpected /open dry-run summary: %s", res.Summary)
	}

	// 2. open whatsapp
	res, handled = gate.MatchAndExecute(ctx, "open whatsapp")
	if !handled || res == nil || res.SOPName != "mobile_open" || !res.ZeroTokens {
		t.Fatalf("expected open whatsapp to be handled as mobile_open, got %+v", res)
	}
	if !strings.Contains(res.Summary, "MOCK_OPEN:open|whatsapp") {
		t.Fatalf("unexpected open whatsapp summary: %s", res.Summary)
	}
}
