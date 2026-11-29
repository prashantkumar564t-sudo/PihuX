package worker

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"pihux/internal/db"
)

type mockBrokenHealAgent struct {
	repo string
}

func (m *mockBrokenHealAgent) Execute(ctx context.Context, job *db.Job) (string, string, int, error) {
	// Simulate an agent edit that breaks app.txt AND leaves an untracked artifact
	if err := os.WriteFile(filepath.Join(m.repo, "app.txt"), []byte("broken_state"), 0o644); err != nil {
		return `{}`, "", 50, err
	}
	err := os.WriteFile(filepath.Join(m.repo, "untracked_artifact.txt"), []byte("junk"), 0o644)
	return `{"status":"edited"}`, "", 50, err
}

func TestSelfHealGitCheckpointAndRollbackOnTestFailure(t *testing.T) {
	repoDir, err := os.MkdirTemp("", "pihux_selfheal_repo_*")
	if err != nil {
		t.Fatalf("MkdirTemp repo failed: %v", err)
	}
	defer os.RemoveAll(repoDir)
	t.Setenv("PIHUX_WORKSPACE_ROOT", filepath.Dir(repoDir))

	// Initialize temp git repo with clean initial commit
	initCmds := [][]string{
		{"git", "init"},
		{"git", "config", "user.email", "test@pihux.local"},
		{"git", "config", "user.name", "PihuX Test"},
	}
	for _, args := range initCmds {
		c := exec.Command(args[0], args[1:]...)
		c.Dir = repoDir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git init step %v failed: %v\n%s", args, err, string(out))
		}
	}

	appFile := filepath.Join(repoDir, "app.txt")
	if err := os.WriteFile(appFile, []byte("healthy_state"), 0o644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	for _, args := range [][]string{{"git", "add", "-A"}, {"git", "commit", "-m", "initial commit"}} {
		c := exec.Command(args[0], args[1:]...)
		c.Dir = repoDir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git commit failed: %v\n%s", err, string(out))
		}
	}

	pool := NewPool(nil, PoolConfig{
		Workers:   1,
		AgentExec: &mockBrokenHealAgent{repo: repoDir},
	})

	payloadBytes, _ := json.Marshal(SelfHealPayload{
		Repo:    repoDir,
		Error:   "AssertionError: expected healthy_state",
		TestCmd: "exit 1",
	})
	job := &db.Job{
		ID:             1,
		IdempotencyKey: "2026-11-28:selfheal:test",
		TaskType:       "selfheal",
		Payload:        string(payloadBytes),
	}

	outJSON, _, tokens, execErr := pool.runSelfHealTask(context.Background(), "worker-1", job)
	if execErr == nil {
		t.Fatalf("expected runSelfHealTask to fail when test_cmd fails")
	}
	if !strings.Contains(outJSON, `"rolled_back":true`) {
		t.Fatalf("expected rolled_back=true in output, got %s (err=%v)", outJSON, execErr)
	}
	if tokens != 50 {
		t.Fatalf("expected tokens=50, got %d (out=%s)", tokens, outJSON)
	}

	// Verify git reset --hard HEAD~1 restored healthy_state
	got, err := os.ReadFile(appFile)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	if string(got) != "healthy_state" {
		t.Fatalf("expected rollback to restore healthy_state, got %q", string(got))
	}
	if _, err := os.Stat(filepath.Join(repoDir, "untracked_artifact.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected untracked_artifact.txt to be cleaned on rollback, got err=%v", err)
	}
}

func TestSelfHealRejectsRepoOutsideWorkspace(t *testing.T) {
	pool := NewPool(nil, PoolConfig{
		Workers:   1,
		AgentExec: &mockBrokenHealAgent{repo: `C:\Windows`},
	})
	payloadBytes, _ := json.Marshal(SelfHealPayload{
		Repo:    `C:\Windows\System32`,
		Error:   "err",
		TestCmd: "echo ok",
	})
	job := &db.Job{
		ID:       2,
		TaskType: "selfheal",
		Payload:  string(payloadBytes),
	}
	outJSON, _, _, err := pool.runSelfHealTask(context.Background(), "worker-1", job)
	if err == nil || !strings.Contains(outJSON, "outside workspace boundary") {
		t.Fatalf("expected outside workspace boundary error, got err=%v out=%s", err, outJSON)
	}
}
