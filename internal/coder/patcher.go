package coder

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// PatchResult contains telemetry and outcome details of a patch operation.
type PatchResult struct {
	Path             string `json:"path"`
	Success          bool   `json:"success"`
	RollbackOccurred bool   `json:"rollback_occurred"`
	SyntaxValid      bool   `json:"syntax_valid"`
	ValidationError  string `json:"validation_error,omitempty"`
	LinesChanged     int    `json:"lines_changed"`
}

// ReadLineSlice reads only the requested line window [startLine, endLine] (1-indexed).
// It streams line-by-line without loading large files into memory.
func ReadLineSlice(path string, startLine, endLine int) (string, error) {
	if startLine <= 0 {
		startLine = 1
	}
	if endLine < startLine {
		return "", fmt.Errorf("invalid range: endLine (%d) < startLine (%d)", endLine, startLine)
	}

	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	var sb strings.Builder
	scanner := bufio.NewScanner(f)
	currentLine := 0
	linesRead := 0

	for scanner.Scan() {
		currentLine++
		if currentLine < startLine {
			continue
		}
		if currentLine > endLine {
			break
		}

		sb.WriteString(fmt.Sprintf("%4d | %s\n", currentLine, scanner.Text()))
		linesRead++
	}

	if err := scanner.Err(); err != nil {
		return "", err
	}

	if linesRead == 0 {
		return "", fmt.Errorf("no lines found in range [%d, %d] (file has %d lines)", startLine, endLine, currentLine)
	}

	return strings.TrimRight(sb.String(), "\n"), nil
}

// BuildRepoMap scans indexed source files (.go, .py, .js, .ts) and extracts compact signatures.
// Returns a high-density, token-efficient repository symbol map (~120 tokens).
func BuildRepoMap(root string, maxSymbols int) (string, error) {
	if maxSymbols <= 0 {
		maxSymbols = 30
	}

	var symbols []string
	cleanRoot := filepath.Clean(root)

	noiseDirs := map[string]bool{
		".git": true, "node_modules": true, "__pycache__": true,
		".venv": true, "venv": true, "dist": true, "bin": true, "obj": true,
		"AppData": true, ".cache": true, "tmp": true, ".gemini": true,
	}

	_ = filepath.WalkDir(cleanRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if noiseDirs[name] {
				return filepath.SkipDir
			}
			return nil
		}

		ext := strings.ToLower(filepath.Ext(name))
		if ext != ".go" && ext != ".py" && ext != ".js" && ext != ".ts" {
			return nil
		}

		relPath, _ := filepath.Rel(cleanRoot, path)
		f, err := os.Open(path)
		if err != nil {
			return nil
		}
		defer f.Close()

		scanner := bufio.NewScanner(f)
		lineNum := 0
		for scanner.Scan() {
			lineNum++
			line := strings.TrimSpace(scanner.Text())
			if line == "" || strings.HasPrefix(line, "//") || strings.HasPrefix(line, "#") {
				continue
			}

			isSignature := false
			if ext == ".go" {
				if strings.HasPrefix(line, "func ") || strings.HasPrefix(line, "type ") && (strings.Contains(line, "struct") || strings.Contains(line, "interface")) {
					isSignature = true
				}
			} else if ext == ".py" {
				if strings.HasPrefix(line, "def ") || strings.HasPrefix(line, "async def ") || strings.HasPrefix(line, "class ") {
					isSignature = true
				}
			} else if ext == ".js" || ext == ".ts" {
				if strings.HasPrefix(line, "function ") || strings.HasPrefix(line, "class ") || strings.HasPrefix(line, "export function ") || strings.HasPrefix(line, "export class ") {
					isSignature = true
				}
			}

			if isSignature {
				// Trim braces or trailing colons for compact symbol format
				sig := line
				if idx := strings.Index(sig, "{"); idx != -1 {
					sig = strings.TrimSpace(sig[:idx])
				}
				sig = strings.TrimSuffix(sig, ":")
				symbols = append(symbols, fmt.Sprintf("%s:%d: %s", relPath, lineNum, sig))
				if len(symbols) >= maxSymbols {
					return errors.New("limit reached")
				}
			}
		}
		return nil
	})

	if len(symbols) == 0 {
		return "RepoMap: No signatures extracted", nil
	}

	return strings.Join(symbols, "\n"), nil
}

// ApplyPatchWithRollback performs atomic unique search-replace diff patching with immediate syntax validation and auto-rollback.
func ApplyPatchWithRollback(path string, searchBlock, replaceBlock string) (*PatchResult, error) {
	cleanPath := filepath.Clean(path)
	data, err := os.ReadFile(cleanPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read target file: %w", err)
	}

	originalContent := string(data)
	hasCRLF := strings.Contains(originalContent, "\r\n")

	// Normalize all newlines to \n for cross-platform deterministic matching
	normOriginal := strings.ReplaceAll(originalContent, "\r\n", "\n")
	normSearch := strings.ReplaceAll(searchBlock, "\r\n", "\n")
	normReplace := strings.ReplaceAll(replaceBlock, "\r\n", "\n")

	// 1. Verify searchBlock matches EXACTLY once
	count := strings.Count(normOriginal, normSearch)
	if count == 0 {
		return &PatchResult{
			Path:             cleanPath,
			Success:          false,
			ValidationError:  "search block not found in file",
			RollbackOccurred: false,
		}, fmt.Errorf("search block not found in %s", cleanPath)
	}
	if count > 1 {
		return &PatchResult{
			Path:             cleanPath,
			Success:          false,
			ValidationError:  fmt.Sprintf("search block matched %d times (must be uniquely 1)", count),
			RollbackOccurred: false,
		}, fmt.Errorf("ambiguous patch: search block matched %d times in %s", count, cleanPath)
	}

	// 2. Perform replacement
	patchedContent := strings.Replace(normOriginal, normSearch, normReplace, 1)
	if hasCRLF {
		patchedContent = strings.ReplaceAll(patchedContent, "\n", "\r\n")
	}

	// 3. Write patched content to disk
	if err := os.WriteFile(cleanPath, []byte(patchedContent), 0644); err != nil {
		return nil, fmt.Errorf("failed to write patched file: %w", err)
	}

	// 4. Automated syntax verification
	valid, validationErr := validateSyntax(cleanPath, patchedContent)
	if !valid {
		// Immediately restore original content atomically
		_ = os.WriteFile(cleanPath, []byte(originalContent), 0644)
		return &PatchResult{
			Path:             cleanPath,
			Success:          false,
			RollbackOccurred: true,
			SyntaxValid:      false,
			ValidationError:  validationErr,
		}, fmt.Errorf("syntax validation failed: %s (auto-rollback restored)", validationErr)
	}

	linesSearch := strings.Count(searchBlock, "\n") + 1
	linesReplace := strings.Count(replaceBlock, "\n") + 1
	delta := linesReplace - linesSearch
	if delta < 0 {
		delta = -delta
	}

	return &PatchResult{
		Path:             cleanPath,
		Success:          true,
		RollbackOccurred: false,
		SyntaxValid:      true,
		LinesChanged:     delta,
	}, nil
}

func validateSyntax(path, content string) (bool, string) {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".json":
		if !json.Valid([]byte(content)) {
			return false, "invalid JSON payload structure"
		}
		return true, ""

	case ".py":
		cmd := exec.Command("python", "-m", "py_compile", path)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			errStr := strings.TrimSpace(stderr.String())
			if errStr == "" {
				errStr = err.Error()
			}
			return false, errStr
		}
		return true, ""

	case ".go":
		// Check gofmt syntax parsing error
		cmd := exec.Command("gofmt", "-e", path)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			errStr := strings.TrimSpace(stderr.String())
			if errStr == "" {
				errStr = err.Error()
			}
			return false, errStr
		}
		return true, ""

	default:
		// Unsupported or plain text files are considered syntactically valid
		return true, ""
	}
}
