package coder

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadLineSlice(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "pihux_slice_test_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	samplePath := filepath.Join(tmpDir, "sample.txt")
	lines := "line 1\nline 2\nline 3\nline 4\nline 5\nline 6\nline 7\nline 8\nline 9\nline 10\n"
	if err := os.WriteFile(samplePath, []byte(lines), 0644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	slice, err := ReadLineSlice(samplePath, 3, 5)
	if err != nil {
		t.Fatalf("ReadLineSlice failed: %v", err)
	}

	if !strings.Contains(slice, "line 3") || !strings.Contains(slice, "line 5") {
		t.Errorf("Expected lines 3 to 5, got:\n%s", slice)
	}
	if strings.Contains(slice, "line 2") || strings.Contains(slice, "line 6") {
		t.Errorf("Unexpected lines outside window in slice:\n%s", slice)
	}
}

func TestBuildRepoMap(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "pihux_repomap_test_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	goFile := filepath.Join(tmpDir, "service.go")
	goCode := "package main\n\ntype Config struct {\n\tPort int\n}\n\nfunc RunServer() error {\n\treturn nil\n}\n"
	_ = os.WriteFile(goFile, []byte(goCode), 0644)

	pyFile := filepath.Join(tmpDir, "client.py")
	pyCode := "def fetch_data(url: str):\n    pass\n\nclass DataClient:\n    pass\n"
	_ = os.WriteFile(pyFile, []byte(pyCode), 0644)

	repoMap, err := BuildRepoMap(tmpDir, 10)
	if err != nil {
		t.Fatalf("BuildRepoMap failed: %v", err)
	}

	if !strings.Contains(repoMap, "RunServer") || !strings.Contains(repoMap, "fetch_data") {
		t.Errorf("Expected extracted symbols in repo map, got:\n%s", repoMap)
	}
}

func TestApplyPatchWithRollback_Success(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "pihux_patch_test_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	jsonFile := filepath.Join(tmpDir, "config.json")
	initialJSON := "{\n  \"status\": \"init\",\n  \"retries\": 3\n}\n"
	_ = os.WriteFile(jsonFile, []byte(initialJSON), 0644)

	res, err := ApplyPatchWithRollback(jsonFile, "\"status\": \"init\"", "\"status\": \"active\"")
	if err != nil {
		t.Fatalf("Expected patch success, got: %v", err)
	}
	if !res.Success || res.RollbackOccurred {
		t.Errorf("Unexpected patch result: %+v", res)
	}

	updated, _ := os.ReadFile(jsonFile)
	if !strings.Contains(string(updated), "\"status\": \"active\"") {
		t.Errorf("Patched content missing in file: %s", string(updated))
	}
}

func TestApplyPatchWithRollback_SyntaxErrorRollback(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "pihux_patch_rollback_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	jsonFile := filepath.Join(tmpDir, "invalid.json")
	initialJSON := "{\n  \"valid\": true\n}\n"
	_ = os.WriteFile(jsonFile, []byte(initialJSON), 0644)

	// Deliberate invalid JSON syntax
	res, err := ApplyPatchWithRollback(jsonFile, "\"valid\": true", "\"valid\": true, broken_unquoted:")
	if err == nil {
		t.Fatalf("Expected patch failure due to invalid JSON syntax")
	}
	if !res.RollbackOccurred {
		t.Errorf("Expected RollbackOccurred=true, got false")
	}

	restored, _ := os.ReadFile(jsonFile)
	if string(restored) != initialJSON {
		t.Errorf("File was not restored to exact initial content:\n%s", string(restored))
	}
}

func TestApplyPatchWithRollback_AmbiguousMatch(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "pihux_patch_ambiguous_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	txtFile := filepath.Join(tmpDir, "repeat.txt")
	txt := "repeat\nrepeat\nrepeat\n"
	_ = os.WriteFile(txtFile, []byte(txt), 0644)

	res, err := ApplyPatchWithRollback(txtFile, "repeat", "replaced")
	if err == nil {
		t.Fatalf("Expected failure due to ambiguous matches (count=3)")
	}
	if res.Success {
		t.Errorf("Expected Success=false")
	}
}
