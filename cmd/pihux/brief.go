package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"pihux/internal/db"
)

const (
	defaultGoldHealthReport    = `D:\00_WORKSPACE\03_RESOURCES\Data_Vault\03_GOLD\HEALTH_REPORT.md`
	defaultGoldDiscoveryDir    = `D:\00_WORKSPACE\03_RESOURCES\Data_Vault\03_GOLD\discovery_scans`
	defaultGoldStrategyReports = `D:\00_WORKSPACE\03_RESOURCES\Data_Vault\03_GOLD\strategy_reports`
	defaultGoldDailyRunsDir    = `D:\00_WORKSPACE\03_RESOURCES\Data_Vault\03_GOLD\daily_runs`
)

func generateMorningBrief(o *Orchestrator) (string, string, map[string]any, error) {
	dateStr := db.CurrentDateIST()
	dailyDir := strings.TrimSpace(os.Getenv("PIHUX_GOLD_DAILY_RUNS_DIR"))
	if dailyDir == "" {
		dailyDir = defaultGoldDailyRunsDir
	}
	if err := os.MkdirAll(dailyDir, 0o755); err != nil {
		return "", "", nil, err
	}

	stats, err := o.dbMgr.GetQueueStats()
	if err != nil {
		return "", "", nil, err
	}
	recentJobs, _ := o.dbMgr.ListRecentJobs(10)

	healthSummary := readFirstLines(defaultGoldHealthReport, 12)
	if healthSummary == "" {
		healthSummary = "_No HEALTH_REPORT.md found yet._"
	}

	discPath := filepath.Join(defaultGoldDiscoveryDir, dateStr+"_anomalies.md")
	discSummary := readFirstLines(discPath, 15)
	if discSummary == "" {
		discSummary = "_No discovery scan generated today._"
	}

	stratFiles := listNewestMarkdown(defaultGoldStrategyReports, 5)

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("# PihuX v2.0 Morning Brief — %s (IST)\n\n", dateStr))
	sb.WriteString("## 1. Worker Queue & Token Ledger\n\n")
	sb.WriteString(fmt.Sprintf("- **PENDING:** %d | **RUNNING:** %d | **DONE:** %d | **FAILED:** %d | **QUARANTINED:** %d\n",
		stats.CountsByStatus[db.JobStatusPending],
		stats.CountsByStatus[db.JobStatusRunning],
		stats.CountsByStatus[db.JobStatusDone],
		stats.CountsByStatus[db.JobStatusFailed],
		stats.CountsByStatus[db.JobStatusQuarantined],
	))
	sb.WriteString(fmt.Sprintf("- **Today Tokens Used:** %d\n", stats.TodayTokensUsed))
	sb.WriteString(fmt.Sprintf("- **Active Circuit Breakers:** %d\n\n", len(stats.ActiveBreakers)))

	if len(recentJobs) > 0 {
		sb.WriteString("### Recent Jobs\n\n")
		sb.WriteString("| ID | Type | Effort | Status | Tokens | Report |\n")
		sb.WriteString("| ---: | :--- | :--- | :--- | ---: | :--- |\n")
		for _, j := range recentJobs {
			rep := j.ReportPath
			if rep == "" {
				rep = "-"
			}
			sb.WriteString(fmt.Sprintf("| %d | `%s` | %s | `%s` | %d | `%s` |\n",
				j.ID, j.TaskType, j.Effort, j.Status, j.TokensUsed, rep))
		}
		sb.WriteString("\n")
	}

	sb.WriteString("## 2. Data Vault Watchdog Health\n\n")
	sb.WriteString(healthSummary + "\n\n")

	sb.WriteString("## 3. Market Discovery Scan\n\n")
	sb.WriteString(discSummary + "\n\n")

	sb.WriteString("## 4. Latest Strategy Reports (`03_GOLD/strategy_reports`)\n\n")
	if len(stratFiles) == 0 {
		sb.WriteString("- _No strategy reports found._\n")
	} else {
		for _, sf := range stratFiles {
			sb.WriteString(fmt.Sprintf("- `%s`\n", sf))
		}
	}

	content := sb.String()
	finalPath := filepath.Join(dailyDir, dateStr+"_morning_brief.md")
	tmpPath := finalPath + ".tmp"
	if err := os.WriteFile(tmpPath, []byte(content), 0o644); err != nil {
		return "", "", nil, err
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", "", nil, err
	}

	meta := map[string]any{
		"date_ist":         dateStr,
		"generated_at":     time.Now().UTC().Format(time.RFC3339),
		"stats":            stats,
		"strategy_reports": stratFiles,
	}
	return finalPath, content, meta, nil
}

func readFirstLines(path string, maxLines int) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.ReplaceAll(strings.TrimSpace(string(data)), "\r\n", "\n"), "\n")
	if len(lines) > maxLines {
		lines = lines[:maxLines]
	}
	return strings.Join(lines, "\n")
}

func listNewestMarkdown(dir string, limit int) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	type fileItem struct {
		name string
		mod  time.Time
	}
	var items []fileItem
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".md") {
			continue
		}
		if info, err := e.Info(); err == nil {
			items = append(items, fileItem{name: e.Name(), mod: info.ModTime()})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].mod.After(items[j].mod)
	})
	if len(items) > limit {
		items = items[:limit]
	}
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.name)
	}
	return out
}
