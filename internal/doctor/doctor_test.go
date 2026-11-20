package doctor

import (
	"context"
	"os"
	"testing"
	"time"

	"pihux/internal/db"
)

func TestDoctorDiagnostics(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "pihux_doctor_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	mgr, err := db.NewDBManager(tmpDir)
	if err != nil {
		t.Fatalf("NewDBManager failed: %v", err)
	}
	defer mgr.Close()

	doc := NewDoctor(tmpDir, mgr)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	report := doc.RunDiagnostics(ctx)
	if report == nil {
		t.Fatalf("expected non-nil report")
	}

	if len(report.Results) < 4 {
		t.Fatalf("expected at least 4 diagnostic results, got %d", len(report.Results))
	}

	// Verify all critical checks executed under 1s
	if report.TotalDuration > 1500*time.Millisecond {
		t.Fatalf("diagnostics took longer than expected: %v", report.TotalDuration)
	}
}
