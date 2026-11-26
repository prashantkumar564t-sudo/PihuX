package security

import (
	"bufio"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"pihux/internal/db"
)

// RiskTier represents the risk level of an action.
type RiskTier int

const (
	Tier1Safe       RiskTier = 1 // Read-only / inspection (system_health, battery, skills)
	Tier2Controlled RiskTier = 2 // Structured automation inside workspace (folder_organizer, backup)
	Tier3Dangerous  RiskTier = 3 // Destructive / arbitrary execution (file_delete, shell, external write)
)

// SecurityGuard enforces path jail restrictions and 3-tier risk confirmation.
type SecurityGuard struct {
	WorkspaceRoot string
	SigningKey    string
	Stdin         io.Reader
	Stdout        io.Writer
}

// NewSecurityGuard initializes the security manager.
func NewSecurityGuard(workspaceRoot, signingKey string) *SecurityGuard {
	if workspaceRoot == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			home = "."
		}
		workspaceRoot = filepath.Join(home, ".pihux", "workspace")
	}
	_ = os.MkdirAll(workspaceRoot, 0755)

	if signingKey == "" {
		signingKey = "pihux_default_hmac_secret_v1.1"
	}

	return &SecurityGuard{
		WorkspaceRoot: filepath.Clean(workspaceRoot),
		SigningKey:    signingKey,
		Stdin:         os.Stdin,
		Stdout:        os.Stdout,
	}
}

// ValidateSafePath locks file writes/deletes strictly inside ~/.pihux/workspace using Clean & Rel.
func (g *SecurityGuard) ValidateSafePath(targetPath string) (string, error) {
	if strings.TrimSpace(targetPath) == "" {
		return "", fmt.Errorf("empty path provided")
	}

	// Expand ~ to user home
	if strings.HasPrefix(targetPath, "~/") || strings.HasPrefix(targetPath, "~\\") {
		home, err := os.UserHomeDir()
		if err == nil {
			targetPath = filepath.Join(home, targetPath[2:])
		}
	}

	// If relative path, join with WorkspaceRoot
	var absTarget string
	if filepath.IsAbs(targetPath) {
		absTarget = filepath.Clean(targetPath)
	} else {
		absTarget = filepath.Clean(filepath.Join(g.WorkspaceRoot, targetPath))
	}

	// Compute relative path from WorkspaceRoot
	rel, err := filepath.Rel(g.WorkspaceRoot, absTarget)
	if err != nil {
		return "", fmt.Errorf("path evaluation error: %w", err)
	}

	// Reject parent directory escapes
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("security path jail violation: '%s' escapes workspace jail '%s'", targetPath, g.WorkspaceRoot)
	}

	return absTarget, nil
}

// ClassifyAction classifies an action into Tier 1, 2, or 3.
func ClassifyAction(action string) RiskTier {
	action = strings.ToLower(strings.TrimSpace(action))
	switch action {
	case "system_health", "check_battery", "list_skills", "sync_github_recipes", "inspect", "direct_answer",
		"mobile_status", "sync_contacts":
		return Tier1Safe
	case "folder_organizer", "auto_backup", "github_manifest_sync", "browser_cdp", "recipe",
		"mobile_unlock", "mobile_lock", "mobile_open", "mobile_swipe", "whatsapp_send", "whatsapp_file", "mobile_dial":
		return Tier2Controlled
	case "file_delete", "delete", "rm", "shell", "exec", "eval", "notebooklm_automate":
		return Tier3Dangerous
	default:
		if strings.Contains(action, "delete") || strings.Contains(action, "exec") || strings.Contains(action, "rm") {
			return Tier3Dangerous
		}
		return Tier2Controlled
	}
}

// AuthorizeAction checks permission and prompts for Tier-3 actions if interactive.
func (g *SecurityGuard) AuthorizeAction(action, target string, params map[string]any, interactive bool) (bool, error) {
	tier := ClassifyAction(action)

	switch tier {
	case Tier1Safe:
		return true, nil

	case Tier2Controlled:
		// Verify target is inside safe path if a path is specified
		if targetPath, ok := params["path"].(string); ok && targetPath != "" && targetPath != "default_downloads" {
			if _, err := g.ValidateSafePath(targetPath); err != nil {
				return false, err
			}
		}
		return true, nil

	case Tier3Dangerous:
		// If explicitly approved in params
		if approved, ok := params["approved"].(bool); ok && approved {
			return true, nil
		}

		if !interactive {
			return false, fmt.Errorf("tier-3 dangerous action '%s' requires explicit approval flag (approved=true)", action)
		}

		// Interactive CLI confirmation: Approve? (y/N)
		fmt.Fprintf(g.Stdout, "\n[SECURITY RISK GATE] Tier-3 Dangerous Action Requested: '%s' on Target: '%s'\n", action, target)
		fmt.Fprintf(g.Stdout, "Approve? (y/N): ")

		reader := bufio.NewReader(g.Stdin)
		input, err := reader.ReadString('\n')
		if err != nil && err != io.EOF {
			return false, fmt.Errorf("failed to read approval confirmation: %w", err)
		}

		input = strings.TrimSpace(strings.ToLower(input))
		if input == "y" || input == "yes" {
			return true, nil
		}

		return false, fmt.Errorf("action '%s' rejected by user", action)
	}

	return false, fmt.Errorf("unrecognized tier for action: %s", action)
}

// GenerateToolReceipt creates and signs a cryptographic ToolReceipt record.
func (g *SecurityGuard) GenerateToolReceipt(taskID, action, target string, tier RiskTier, approved bool, params map[string]any) *db.ToolReceipt {
	paramsBytes, _ := json.Marshal(params)
	h := sha256.Sum256(paramsBytes)
	paramsHash := hex.EncodeToString(h[:])

	// Compute HMAC-SHA256 signature
	mac := hmac.New(sha256.New, []byte(g.SigningKey))
	sigData := fmt.Sprintf("%s:%s:%s:%d:%t:%s", taskID, action, target, tier, approved, paramsHash)
	mac.Write([]byte(sigData))
	signature := hex.EncodeToString(mac.Sum(nil))

	receiptID := fmt.Sprintf("rcpt_%d_%s", time.Now().UnixNano(), signature[:8])

	return &db.ToolReceipt{
		ReceiptID:  receiptID,
		TaskID:     taskID,
		Action:     action,
		Target:     target,
		Tier:       int(tier),
		Approved:   approved,
		ParamsHash: paramsHash,
		Signature:  signature,
	}
}

// LogAndAudit logs the cryptographic ToolReceipt to outbound.db.
func (g *SecurityGuard) LogAndAudit(dbMgr *db.DBManager, taskID, action, target string, tier RiskTier, approved bool, params map[string]any) (*db.ToolReceipt, error) {
	receipt := g.GenerateToolReceipt(taskID, action, target, tier, approved, params)
	if dbMgr != nil {
		if err := dbMgr.LogToolReceipt(receipt); err != nil {
			return receipt, fmt.Errorf("failed to log tool receipt: %w", err)
		}
	}
	return receipt, nil
}
