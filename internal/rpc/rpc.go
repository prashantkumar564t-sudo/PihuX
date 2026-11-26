package rpc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// Request is a standard JSON-RPC 2.0 request.
type Request struct {
	JSONRPC string         `json:"jsonrpc"`
	ID      int64          `json:"id"`
	Method  string         `json:"method"`
	Params  map[string]any `json:"params"`
}

// RPCError is a standard JSON-RPC 2.0 error object.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// Response is a standard JSON-RPC 2.0 response.
type Response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      int64           `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

var reqIDCounter int64 = 0

// Client manages on-demand invocation of Python worker scripts.
type Client struct {
	PythonPath string
	ScriptPath string
	Timeout    time.Duration
}

// FindWorkerScript locates worker.py across candidate locations.
func FindWorkerScript(hint string) string {
	if hint != "" {
		if _, err := os.Stat(hint); err == nil {
			if abs, err := filepath.Abs(hint); err == nil {
				return abs
			}
			return hint
		}
	}
	if envPath := os.Getenv("PIHUX_WORKER_PATH"); envPath != "" {
		if _, err := os.Stat(envPath); err == nil {
			return envPath
		}
	}

	exePath, _ := os.Executable()
	exeDir := filepath.Dir(exePath)

	candidates := []string{
		filepath.Join(".", "worker", "worker.py"),
		filepath.Join(exeDir, "worker", "worker.py"),
		filepath.Join(exeDir, "..", "worker", "worker.py"),
	}

	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates,
			filepath.Join(home, ".pihux", "worker", "worker.py"),
			filepath.Join(home, "projects", "pihux", "worker", "worker.py"),
			filepath.Join(home, "pihux", "worker", "worker.py"),
		)
	}

	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			if abs, err := filepath.Abs(c); err == nil {
				return abs
			}
			return c
		}
	}
	return filepath.Join("worker", "worker.py")
}

// NewClient creates an on-demand RPC client.
func NewClient(pythonPath, scriptPath string) *Client {
	if pythonPath == "" {
		pythonPath = "python"
	}
	scriptPath = FindWorkerScript(scriptPath)
	return &Client{
		PythonPath: pythonPath,
		ScriptPath: scriptPath,
		Timeout:    30 * time.Second,
	}
}

// Execute spawns the Python worker on demand, delivers the JSON-RPC call,
// collects the result, and immediately terminates the subprocess to keep RAM < 10 MB.
func (c *Client) Execute(ctx context.Context, method string, params map[string]any) (*Response, error) {
	if params == nil {
		params = make(map[string]any)
	}

	execCtx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()

	var cmd *exec.Cmd
	linker64 := "/system/bin/linker64"
	if _, err := os.Stat(linker64); err == nil && (strings.Contains(c.PythonPath, "com.termux") || strings.HasPrefix(c.PythonPath, "/data/")) {
		// On Android 10+, direct execution of data binaries without libc is blocked by SELinux;
		// passing via /system/bin/linker64 resolves the execution context cleanly.
		cmd = exec.CommandContext(execCtx, linker64, c.PythonPath, c.ScriptPath)
	} else {
		cmd = exec.CommandContext(execCtx, c.PythonPath, c.ScriptPath)
	}
	cmd.Env = append(os.Environ(), "PYTHONUTF8=1", "PYTHONIOENCODING=utf-8")

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("failed to create stdin pipe: %w", err)
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stdin.Close()
		return nil, fmt.Errorf("failed to create stdout pipe: %w", err)
	}

	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		stdin.Close()
		return nil, fmt.Errorf("failed to start python worker: %w", err)
	}

	reqID := atomic.AddInt64(&reqIDCounter, 1)
	req := Request{
		JSONRPC: "2.0",
		ID:      reqID,
		Method:  method,
		Params:  params,
	}

	reqBytes, err := json.Marshal(req)
	if err != nil {
		_ = cmd.Process.Kill()
		return nil, fmt.Errorf("failed to marshal request: %w", err)
	}

	// Write JSON-RPC payload and newline
	if _, err := stdin.Write(append(reqBytes, '\n')); err != nil {
		_ = cmd.Process.Kill()
		return nil, fmt.Errorf("failed to write to worker stdin: %w", err)
	}
	// Close stdin to signal end of stream to one-shot worker
	stdin.Close()

	// Read response line from stdout
	reader := bufio.NewReader(stdout)
	line, err := reader.ReadBytes('\n')
	if err != nil && err != io.EOF {
		_ = cmd.Process.Kill()
		return nil, fmt.Errorf("failed to read worker response: %w", err)
	}

	// Wait for process to cleanly terminate and reclaim RAM
	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
	}()

	select {
	case <-execCtx.Done():
		_ = cmd.Process.Kill()
		return nil, errors.New("python worker timed out")
	case <-done:
		// Process terminated normally
	}

	if len(line) == 0 {
		if stderrBuf.Len() > 0 {
			return nil, fmt.Errorf("empty response received from worker, stderr: %s", stderrBuf.String())
		}
		return nil, errors.New("empty response received from worker")
	}

	var resp Response
	if err := json.Unmarshal(line, &resp); err != nil {
		return nil, fmt.Errorf("invalid json-rpc response: %w (raw: %s)", err, string(line))
	}

	if resp.Error != nil {
		return &resp, fmt.Errorf("worker error %d: %s", resp.Error.Code, resp.Error.Message)
	}

	return &resp, nil
}
