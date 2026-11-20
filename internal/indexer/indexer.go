package indexer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"pihux/internal/db"
)

var textExtensions = map[string]bool{
	".py": true, ".go": true, ".js": true, ".ts": true, ".jsx": true, ".tsx": true,
	".md": true, ".json": true, ".txt": true, ".csv": true, ".ps1": true, ".sh": true,
	".yaml": true, ".yml": true, ".html": true, ".css": true, ".toml": true, ".sql": true,
	".rs": true, ".c": true, ".cpp": true, ".h": true, ".java": true, ".kt": true,
	".env": true, ".ini": true, ".xml": true, ".proto": true,
}

var noiseDirs = map[string]bool{
	".git": true, "node_modules": true, "__pycache__": true,
	".venv": true, "venv": true, "dist": true, "bin": true, "obj": true,
	"appdata": true, ".cache": true, "tmp": true, "temp": true,
	".gemini": true, ".system_generated": true, ".vscode": true,
	".idea": true, "build": true,
}

// FileHit represents a matched file from the FTS5 file index.
type FileHit struct {
	ID        int64     `json:"id"`
	Path      string    `json:"path"`
	Filename  string    `json:"filename"`
	Ext       string    `json:"ext"`
	SizeBytes int64     `json:"size_bytes"`
	ModTime   time.Time `json:"mod_time"`
	Snippet   string    `json:"snippet"`
	Rank      float64   `json:"rank"`
	Tier      string    `json:"tier"` // "fts5_file" or "gemini_file_hunter"
}

// SearchResult aggregates file hits, token metrics, and search latency.
type SearchResult struct {
	Query        string        `json:"query"`
	Tier         string        `json:"tier"` // "fts5_file" or "gemini_file_hunter"
	Hits         []FileHit     `json:"hits"`
	PromptTokens int           `json:"prompt_tokens"`
	OutputTokens int           `json:"output_tokens"`
	TotalTokens  int           `json:"total_tokens"`
	Duration     time.Duration `json:"duration"`
	ExpandedFrom []string      `json:"expanded_from,omitempty"`
}

// IndexReport summarizes a directory crawl.
type IndexReport struct {
	DirectoriesScanned []string      `json:"directories_scanned"`
	TotalScanned       int           `json:"total_scanned"`
	TotalIndexed       int           `json:"total_indexed"`
	TotalSkipped       int           `json:"total_skipped"`
	Duration           time.Duration `json:"duration"`
	FilesPerSec        float64       `json:"files_per_sec"`
}

// Indexer manages SQLite FTS5 file indexing and 2-tier search intelligence.
type Indexer struct {
	dbMgr      *db.DBManager
	geminiKey  string
	httpClient *http.Client
	mu         sync.RWMutex
}

// NewIndexer constructs a new File Indexer.
func NewIndexer(dbMgr *db.DBManager, geminiKey string) (*Indexer, error) {
	if dbMgr == nil {
		return nil, errors.New("dbMgr cannot be nil")
	}
	if geminiKey == "" {
		geminiKey = os.Getenv("GEMINI_API_KEY")
	}

	idx := &Indexer{
		dbMgr:      dbMgr,
		geminiKey:  geminiKey,
		httpClient: &http.Client{Timeout: 10 * time.Second},
	}

	if err := idx.InitFileIndexSchema(); err != nil {
		return nil, fmt.Errorf("failed to init file index schema: %w", err)
	}

	return idx, nil
}

// InitFileIndexSchema initializes file_index and file_index_fts in brain.db.
func (idx *Indexer) InitFileIndexSchema() error {
	return idx.dbMgr.InitFileIndexSchema()
}

type fileCacheMeta struct {
	modTime   int64
	sizeBytes int64
}

// IndexDirectories scans directories incrementally and populates FTS5 file index.
func (idx *Indexer) IndexDirectories(ctx context.Context, dirs []string) (*IndexReport, error) {
	t0 := time.Now()
	report := &IndexReport{
		DirectoriesScanned: dirs,
	}

	for _, dir := range dirs {
		cleanDir := filepath.Clean(dir)
		info, err := os.Stat(cleanDir)
		if err != nil || !info.IsDir() {
			continue
		}

		// Preload cached file metadata under this directory prefix for instant in-memory comparison
		cache := make(map[string]fileCacheMeta)
		rows, err := idx.dbMgr.BrainDB.QueryContext(ctx, "SELECT path, mod_time, size_bytes FROM file_index WHERE path LIKE ?;", cleanDir+"%")
		if err == nil {
			for rows.Next() {
				var p string
				var m, s int64
				if err := rows.Scan(&p, &m, &s); err == nil {
					cache[filepath.Clean(p)] = fileCacheMeta{modTime: m, sizeBytes: s}
				}
			}
			rows.Close()
		}

		type pendingFile struct {
			path      string
			filename  string
			ext       string
			sizeBytes int64
			modTime   int64
			snippet   string
		}

		pending := make([]pendingFile, 0, 500)

		flushBatch := func() error {
			if len(pending) == 0 {
				return nil
			}
			tx, err := idx.dbMgr.BrainDB.BeginTx(ctx, nil)
			if err != nil {
				return err
			}
			stmt, err := tx.PrepareContext(ctx, `
				INSERT INTO file_index (path, filename, ext, size_bytes, mod_time, snippet, indexed_at)
				VALUES (?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT(path) DO UPDATE SET
					filename = excluded.filename,
					ext = excluded.ext,
					size_bytes = excluded.size_bytes,
					mod_time = excluded.mod_time,
					snippet = excluded.snippet,
					indexed_at = excluded.indexed_at;
			`)
			if err != nil {
				_ = tx.Rollback()
				return err
			}
			defer stmt.Close()

			now := time.Now().Unix()
			for _, item := range pending {
				if _, err := stmt.ExecContext(ctx, item.path, item.filename, item.ext, item.sizeBytes, item.modTime, item.snippet, now); err != nil {
					_ = tx.Rollback()
					return err
				}
			}
			if err := tx.Commit(); err != nil {
				return err
			}
			report.TotalIndexed += len(pending)
			pending = pending[:0]
			return nil
		}

		err = filepath.WalkDir(cleanDir, func(path string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return nil
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			default:
			}

			name := d.Name()
			if d.IsDir() {
				if isNoiseDir(name) {
					return filepath.SkipDir
				}
				return nil
			}

			report.TotalScanned++
			cleanPath := filepath.Clean(path)
			info, err := d.Info()
			if err != nil {
				return nil
			}

			modTime := info.ModTime().Unix()
			size := info.Size()

			// Fast cache check: if mod_time and size are unchanged, skip re-indexing!
			if cached, exists := cache[cleanPath]; exists {
				if cached.modTime == modTime && cached.sizeBytes == size {
					report.TotalSkipped++
					return nil
				}
			}

			ext := strings.ToLower(filepath.Ext(name))
			snippet := extractSnippet(cleanPath, ext, size)

			pending = append(pending, pendingFile{
				path:      cleanPath,
				filename:  name,
				ext:       strings.TrimPrefix(ext, "."),
				sizeBytes: size,
				modTime:   modTime,
				snippet:   snippet,
			})

			if len(pending) >= 400 {
				if err := flushBatch(); err != nil {
					return err
				}
			}

			return nil
		})

		_ = flushBatch()
		if err != nil && !errors.Is(err, context.Canceled) {
			return nil, err
		}
	}

	report.Duration = time.Since(t0)
	if report.Duration.Seconds() > 0 {
		report.FilesPerSec = float64(report.TotalScanned) / report.Duration.Seconds()
	}

	return report, nil
}

// Search executes the 2-Tier File Hunter: Tier 1 (0 Tokens FTS5 BM25) -> Tier 2 (Gemini Query Expansion).
func (idx *Indexer) Search(ctx context.Context, query string, limit int) (*SearchResult, error) {
	t0 := time.Now()
	query = strings.TrimSpace(query)
	if query == "" {
		return &SearchResult{Query: query, Duration: time.Since(t0)}, nil
	}
	if limit <= 0 {
		limit = 10
	}

	// --- TIER 1: SQLite FTS5 BM25 Search (< 5ms, 0 Tokens) ---
	// 1a. Try precise AND prefix match
	ftsExpr := buildFTSExpression(query, false)
	hits, err := idx.queryFTS5(ctx, ftsExpr, limit)

	// 1b. If no hits and multiple terms, fallback to OR matching within Tier 1
	if (err != nil || len(hits) == 0) && strings.Contains(query, " ") {
		orExpr := buildFTSExpression(query, true)
		if orExpr != "" && orExpr != ftsExpr {
			hits, err = idx.queryFTS5(ctx, orExpr, limit)
		}
	}

	if err == nil && len(hits) > 0 {
		dur := time.Since(t0)
		for i := range hits {
			hits[i].Tier = "fts5_file"
		}
		res := &SearchResult{
			Query:        query,
			Tier:         "fts5_file",
			Hits:         hits,
			PromptTokens: 0,
			OutputTokens: 0,
			TotalTokens:  0,
			Duration:     dur,
		}

		// Update session_state.last_file with top hit
		_ = idx.dbMgr.UpdateSessionState(hits[0].Path, "", "")
		// Record 0 tokens in token_ledger
		_ = idx.dbMgr.RecordTokenUsage(db.TokenRecord{
			DateIST:      db.CurrentDateIST(),
			Mode:         "fts5_file",
			Model:        "brain-bm25",
			QueryPreview: query,
			PromptTokens: 0,
			OutputTokens: 0,
			TotalTokens:  0,
			LatencyMs:    dur.Milliseconds(),
		})

		return res, nil
	}

	// --- TIER 2: Gemini Query Expansion (< 90 Tokens) ---
	// If Tier 1 returned 0 hits, ask Gemini for 3 compact keywords/extensions
	if idx.geminiKey != "" {
		expandedKeywords, pTok, cTok, tTok, geminiErr := idx.expandQueryWithGemini(ctx, query)
		if geminiErr == nil && len(expandedKeywords) > 0 {
			expExpr := buildFTSExpression(strings.Join(expandedKeywords, " "), true)
			hits2, err2 := idx.queryFTS5(ctx, expExpr, limit)
			dur := time.Since(t0)
			if err2 == nil && len(hits2) > 0 {
				for i := range hits2 {
					hits2[i].Tier = "gemini_file_hunter"
				}
				res := &SearchResult{
					Query:        query,
					Tier:         "gemini_file_hunter",
					Hits:         hits2,
					PromptTokens: pTok,
					OutputTokens: cTok,
					TotalTokens:  tTok,
					Duration:     dur,
					ExpandedFrom: expandedKeywords,
				}

				_ = idx.dbMgr.UpdateSessionState(hits2[0].Path, "", "")
				_ = idx.dbMgr.RecordTokenUsage(db.TokenRecord{
					DateIST:      db.CurrentDateIST(),
					Mode:         "gemini_file_hunter",
					Model:        "gemini-3.5-flash-lite",
					QueryPreview: query,
					PromptTokens: pTok,
					OutputTokens: cTok,
					TotalTokens:  tTok,
					LatencyMs:    dur.Milliseconds(),
				})

				return res, nil
			}
		}
	}

	// No hits found in both tiers
	return &SearchResult{
		Query:    query,
		Tier:     "none",
		Hits:     []FileHit{},
		Duration: time.Since(t0),
	}, nil
}

func (idx *Indexer) queryFTS5(ctx context.Context, ftsMatch string, limit int) ([]FileHit, error) {
	if ftsMatch == "" {
		return nil, nil
	}

	// Weighted BM25: filename (10.0), path (5.0), snippet (1.0), ext (2.0)
	// Lower BM25 rank value is a closer match in FTS5
	querySQL := `
		SELECT f.id, f.path, f.filename, f.ext, f.size_bytes, f.mod_time, f.snippet,
		       bm25(file_index_fts, 10.0, 5.0, 1.0, 2.0) as rank
		FROM file_index_fts fts
		JOIN file_index f ON f.id = fts.rowid
		WHERE file_index_fts MATCH ?
		ORDER BY rank ASC, f.mod_time DESC
		LIMIT ?;
	`

	rows, err := idx.dbMgr.BrainDB.QueryContext(ctx, querySQL, ftsMatch, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var hits []FileHit
	for rows.Next() {
		var h FileHit
		var modUnix int64
		if err := rows.Scan(&h.ID, &h.Path, &h.Filename, &h.Ext, &h.SizeBytes, &modUnix, &h.Snippet, &h.Rank); err != nil {
			continue
		}
		h.ModTime = time.Unix(modUnix, 0)
		hits = append(hits, h)
	}

	return hits, nil
}

func buildFTSExpression(input string, forceOr bool) string {
	input = strings.TrimSpace(input)
	var tokens []string
	curr := ""
	for _, r := range input {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
			curr += string(r)
		} else {
			if len(curr) > 0 {
				tokens = append(tokens, curr)
			}
			curr = ""
		}
	}
	if len(curr) > 0 {
		tokens = append(tokens, curr)
	}

	if len(tokens) == 0 {
		return ""
	}

	var clauses []string
	for _, t := range tokens {
		t = strings.TrimSpace(t)
		if len(t) == 0 {
			continue
		}
		clauses = append(clauses, fmt.Sprintf("%s*", t))
	}

	if len(clauses) == 0 {
		return ""
	}

	if forceOr {
		return strings.Join(clauses, " OR ")
	}

	return strings.Join(clauses, " ")
}

func (idx *Indexer) expandQueryWithGemini(ctx context.Context, query string) ([]string, int, int, int, error) {
	models := []string{"gemini-3.5-flash-lite", "gemini-flash-latest", "gemini-3.8-flash"}
	prompt := fmt.Sprintf("User is searching files on disk with query: %q. Output strictly a JSON array of up to 3 compact search keywords or extensions to locate it. Example: [\"telegram\", \"alert\", \"py\"]. Do not explain.", query)

	payload := map[string]any{
		"contents": []map[string]any{
			{"parts": []map[string]string{{"text": prompt}}},
		},
		"generationConfig": map[string]any{
			"temperature":     0.1,
			"responseMimeType": "application/json",
		},
	}
	bodyBytes, _ := json.Marshal(payload)

	for _, modelName := range models {
		endpoint := fmt.Sprintf("https://generativelanguage.googleapis.com/v1beta/models/%s:generateContent", modelName)
		req, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(bodyBytes))
		if err != nil {
			return nil, 0, 0, 0, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-goog-api-key", idx.geminiKey)

		resp, err := idx.httpClient.Do(req)
		if err != nil {
			continue
		}

		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			continue
		}

		var parsed struct {
			Candidates []struct {
				Content struct {
					Parts []struct {
						Text string `json:"text"`
					} `json:"parts"`
				} `json:"content"`
			} `json:"candidates"`
			UsageMetadata struct {
				PromptTokenCount     int `json:"promptTokenCount"`
				CandidatesTokenCount int `json:"candidatesTokenCount"`
				TotalTokenCount      int `json:"totalTokenCount"`
			} `json:"usageMetadata"`
		}

		if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
			resp.Body.Close()
			continue
		}
		resp.Body.Close()

		if len(parsed.Candidates) > 0 && len(parsed.Candidates[0].Content.Parts) > 0 {
			rawJSON := parsed.Candidates[0].Content.Parts[0].Text
			var kws []string
			if err := json.Unmarshal([]byte(rawJSON), &kws); err == nil && len(kws) > 0 {
				pTok := parsed.UsageMetadata.PromptTokenCount
				cTok := parsed.UsageMetadata.CandidatesTokenCount
				tTok := parsed.UsageMetadata.TotalTokenCount
				if tTok == 0 {
					pTok = len(prompt) / 4
					cTok = len(rawJSON) / 4
					tTok = pTok + cTok
				}
				return kws, pTok, cTok, tTok, nil
			}
		}
	}

	return nil, 0, 0, 0, errors.New("gemini query expansion failed")
}

func extractSnippet(path, ext string, size int64) string {
	if textExtensions[ext] {
		f, err := os.Open(path)
		if err != nil {
			return ""
		}
		defer f.Close()

		buf := make([]byte, 1024)
		n, _ := f.Read(buf)
		if n == 0 {
			return ""
		}
		raw := string(buf[:n])
		raw = strings.ReplaceAll(raw, "\r\n", " ")
		raw = strings.ReplaceAll(raw, "\n", " ")
		raw = strings.ReplaceAll(raw, "\t", " ")
		for strings.Contains(raw, "  ") {
			raw = strings.ReplaceAll(raw, "  ", " ")
		}
		runes := []rune(raw)
		if len(runes) > 400 {
			runes = runes[:400]
		}
		return strings.TrimSpace(string(runes))
	}

	sizeDesc := FormatBytes(size)
	switch ext {
	case ".pdf":
		return fmt.Sprintf("PDF Document (%s)", sizeDesc)
	case ".xlsx", ".xls":
		return fmt.Sprintf("Excel Spreadsheet (%s)", sizeDesc)
	case ".docx", ".doc":
		return fmt.Sprintf("Word Document (%s)", sizeDesc)
	case ".pptx", ".ppt":
		return fmt.Sprintf("PowerPoint Presentation (%s)", sizeDesc)
	case ".zip", ".tar", ".gz", ".7z", ".rar":
		return fmt.Sprintf("Compressed Archive (%s)", sizeDesc)
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg":
		return fmt.Sprintf("Image File (%s)", sizeDesc)
	case ".mp3", ".wav", ".m4a", ".flac":
		return fmt.Sprintf("Audio File (%s)", sizeDesc)
	case ".mp4", ".mkv", ".avi", ".mov":
		return fmt.Sprintf("Video File (%s)", sizeDesc)
	case ".db", ".sqlite", ".sqlite3":
		return fmt.Sprintf("SQLite Database (%s)", sizeDesc)
	default:
		return fmt.Sprintf("Binary File (%s)", sizeDesc)
	}
}

// FormatBytes converts byte counts into human-readable strings.
func FormatBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(b)/float64(div), "KMGTPE"[exp])
}

func isNoiseDir(dirName string) bool {
	lower := strings.ToLower(dirName)
	return noiseDirs[lower]
}
