package db

import (
	"database/sql"
	"strings"
	"time"
)

var istLocation = time.FixedZone("IST", 5*3600+1800)

// CurrentDateIST returns current date in YYYY-MM-DD (IST).
func CurrentDateIST() string {
	return time.Now().In(istLocation).Format("2006-01-02")
}

// TokenRecord represents a single recorded telemetry event.
type TokenRecord struct {
	ID           int64     `json:"id,omitempty"`
	DateIST      string    `json:"date_ist"`
	Timestamp    time.Time `json:"timestamp"`
	Mode         string    `json:"mode"` // sop, fts5, gemini, colab, ollama, heuristic
	Model        string    `json:"model"`
	QueryPreview string    `json:"query_preview"`
	PromptTokens int       `json:"prompt_tokens"`
	OutputTokens int       `json:"output_tokens"`
	TotalTokens  int       `json:"total_tokens"`
	LatencyMs    int64     `json:"latency_ms"`
}

// DailyTokenStats contains aggregated daily usage and savings.
type DailyTokenStats struct {
	DateIST             string  `json:"date_ist"`
	PromptTokens        int     `json:"prompt_tokens"`
	OutputTokens        int     `json:"output_tokens"`
	TotalTokens         int     `json:"total_tokens"`
	TotalRequests       int     `json:"total_requests"`
	ZeroTokenRequests   int     `json:"zero_token_requests"`
	SavingsRatioPercent float64 `json:"savings_ratio_percent"`
}

// DailySummary represents a historical row in the 7-day breakdown.
type DailySummary struct {
	DateIST       string `json:"date_ist"`
	TotalTokens   int    `json:"total_tokens"`
	Requests      int    `json:"requests"`
	ZeroTokenReqs int    `json:"zero_token_reqs"`
}

// InitTokenLedgerSchema initializes the token_ledger table in brain.db.
func (m *DBManager) InitTokenLedgerSchema() error {
	if err := m.EnsureInitialized(); err != nil {
		return err
	}
	return m.initTokenLedgerSchemaInternal()
}

func (m *DBManager) initTokenLedgerSchemaInternal() error {
	schema := `
	CREATE TABLE IF NOT EXISTS token_ledger (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		date_ist TEXT NOT NULL,
		timestamp DATETIME DEFAULT CURRENT_TIMESTAMP,
		mode TEXT NOT NULL,
		model TEXT NOT NULL,
		query_preview TEXT NOT NULL,
		prompt_tokens INTEGER NOT NULL DEFAULT 0,
		output_tokens INTEGER NOT NULL DEFAULT 0,
		total_tokens INTEGER NOT NULL DEFAULT 0,
		latency_ms INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX IF NOT EXISTS idx_ledger_date ON token_ledger(date_ist);
	CREATE INDEX IF NOT EXISTS idx_ledger_mode ON token_ledger(mode);
	`
	_, err := m.BrainDB.Exec(schema)
	return err
}

// RecordTokenUsage logs exact token consumption into brain.db.
func (m *DBManager) RecordTokenUsage(r TokenRecord) error {
	if err := m.EnsureInitialized(); err != nil {
		return err
	}
	if r.DateIST == "" {
		r.DateIST = CurrentDateIST()
	}
	if len(r.QueryPreview) > 80 {
		r.QueryPreview = strings.TrimSpace(r.QueryPreview[:77]) + "..."
	}

	query := `
	INSERT INTO token_ledger (date_ist, mode, model, query_preview, prompt_tokens, output_tokens, total_tokens, latency_ms)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?);
	`
	_, err := m.BrainDB.Exec(
		query,
		r.DateIST,
		r.Mode,
		r.Model,
		r.QueryPreview,
		r.PromptTokens,
		r.OutputTokens,
		r.TotalTokens,
		r.LatencyMs,
	)
	return err
}

// GetTodayTotalTokens returns today's cumulative token count.
func (m *DBManager) GetTodayTotalTokens(dateIST string) (int, error) {
	if err := m.EnsureInitialized(); err != nil {
		return 0, err
	}
	if dateIST == "" {
		dateIST = CurrentDateIST()
	}
	var total int
	err := m.BrainDB.QueryRow(
		"SELECT COALESCE(SUM(total_tokens), 0) FROM token_ledger WHERE date_ist = ?",
		dateIST,
	).Scan(&total)
	return total, err
}

// GetDailyStats aggregates today's token telemetry and zero-token savings ratio.
func (m *DBManager) GetDailyStats(dateIST string) (*DailyTokenStats, error) {
	if err := m.EnsureInitialized(); err != nil {
		return nil, err
	}
	if dateIST == "" {
		dateIST = CurrentDateIST()
	}

	query := `
	SELECT 
		COALESCE(SUM(prompt_tokens), 0),
		COALESCE(SUM(output_tokens), 0),
		COALESCE(SUM(total_tokens), 0),
		COUNT(*),
		COALESCE(SUM(CASE WHEN total_tokens = 0 THEN 1 ELSE 0 END), 0)
	FROM token_ledger
	WHERE date_ist = ?;
	`
	var stats DailyTokenStats
	stats.DateIST = dateIST

	err := m.BrainDB.QueryRow(query, dateIST).Scan(
		&stats.PromptTokens,
		&stats.OutputTokens,
		&stats.TotalTokens,
		&stats.TotalRequests,
		&stats.ZeroTokenRequests,
	)
	if err != nil && err != sql.ErrNoRows {
		return nil, err
	}

	if stats.TotalRequests > 0 {
		stats.SavingsRatioPercent = (float64(stats.ZeroTokenRequests) / float64(stats.TotalRequests)) * 100.0
	}

	return &stats, nil
}

// GetLast7DaysStats returns daily token breakdowns for the last 7 recorded dates.
func (m *DBManager) GetLast7DaysStats() ([]DailySummary, error) {
	if err := m.EnsureInitialized(); err != nil {
		return nil, err
	}
	query := `
	SELECT 
		date_ist,
		COALESCE(SUM(total_tokens), 0) as total,
		COUNT(*) as reqs,
		COALESCE(SUM(CASE WHEN total_tokens = 0 THEN 1 ELSE 0 END), 0) as zeros
	FROM token_ledger
	GROUP BY date_ist
	ORDER BY date_ist DESC
	LIMIT 7;
	`
	rows, err := m.BrainDB.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var summaries []DailySummary
	for rows.Next() {
		var s DailySummary
		if err := rows.Scan(&s.DateIST, &s.TotalTokens, &s.Requests, &s.ZeroTokenReqs); err != nil {
			return nil, err
		}
		summaries = append(summaries, s)
	}
	return summaries, nil
}

// GetTop5HighestTokenQueries returns the 5 most expensive queries logged.
func (m *DBManager) GetTop5HighestTokenQueries() ([]TokenRecord, error) {
	if err := m.EnsureInitialized(); err != nil {
		return nil, err
	}
	query := `
	SELECT id, date_ist, timestamp, mode, model, query_preview, prompt_tokens, output_tokens, total_tokens, latency_ms
	FROM token_ledger
	ORDER BY total_tokens DESC, id DESC
	LIMIT 5;
	`
	rows, err := m.BrainDB.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var records []TokenRecord
	for rows.Next() {
		var r TokenRecord
		if err := rows.Scan(&r.ID, &r.DateIST, &r.Timestamp, &r.Mode, &r.Model, &r.QueryPreview, &r.PromptTokens, &r.OutputTokens, &r.TotalTokens, &r.LatencyMs); err != nil {
			return nil, err
		}
		records = append(records, r)
	}
	return records, nil
}
