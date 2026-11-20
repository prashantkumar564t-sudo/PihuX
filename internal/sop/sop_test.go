package sop

import (
	"context"
	"os"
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
