package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// QueueItem represents an item in the inbound queue.
type QueueItem struct {
	ID             int64     `json:"id"`
	Payload        string    `json:"payload"`
	Status         string    `json:"status"`
	LeaseHolder    string    `json:"lease_holder"`
	LeaseExpiresAt int64     `json:"lease_expires_at"` // Epoch ms
	RetryCount     int       `json:"retry_count"`
	IdempotencyKey string    `json:"idempotency_key"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// OutboundItem represents an item in the outbound queue.
type OutboundItem struct {
	ID        int64     `json:"id"`
	TaskID    string    `json:"task_id"`
	Result    string    `json:"result"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

// ToolReceipt represents a cryptographic audit receipt of an executed tool action.
type ToolReceipt struct {
	ID         int64     `json:"id,omitempty"`
	ReceiptID  string    `json:"receipt_id"`
	TaskID     string    `json:"task_id"`
	Action     string    `json:"action"`
	Target     string    `json:"target"`
	Tier       int       `json:"tier"`
	Approved   bool      `json:"approved"`
	ParamsHash string    `json:"params_hash"`
	Signature  string    `json:"signature"`
	CreatedAt  time.Time `json:"created_at,omitempty"`
}

// Recipe represents an automation recipe stored in brain.db.
type Recipe struct {
	ID              int64  `json:"id,omitempty"`
	Name            string `json:"name"`
	TriggerKeywords string `json:"trigger_keywords"`
	ExecutionSteps  string `json:"execution_steps"`
	Metadata        string `json:"metadata,omitempty"`
	Quarantined     int    `json:"quarantined"`
	FailureCount    int    `json:"failure_count"`
}

// RecipeMatch represents a BM25 search match from recipes_fts.
type RecipeMatch struct {
	Recipe
	Rank float64 `json:"rank"`
}

// SessionState represents the 42-token compact single-row entity frame in brain.db.
type SessionState struct {
	LastFile   string    `json:"last_file"`
	LastURL    string    `json:"last_url"`
	LastRecipe string    `json:"last_recipe"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// DBManager coordinates inbound.db, outbound.db, and brain.db with sub-ms WAL tuning and Lazy-Initialization.
type DBManager struct {
	InboundDB     *sql.DB
	OutboundDB    *sql.DB
	BrainDB       *sql.DB
	dataDir       string
	reclaimCancel context.CancelFunc
	reclaimWg     sync.WaitGroup
	jobsMu        sync.Mutex
	initOnce      sync.Once
	initErr       error
}

// NewLazyDBManager creates an uninitialized DBManager that defers opening SQLite files until first real DB/FTS5/LLM access (< 15ms cold start).
func NewLazyDBManager(dataDir string) *DBManager {
	return &DBManager{
		dataDir: dataDir,
	}
}

// NewDBManager initializes all 3 SQLite databases with sub-ms WAL tuning and creates required schemas.
func NewDBManager(dataDir string) (*DBManager, error) {
	mgr := NewLazyDBManager(dataDir)
	if err := mgr.EnsureInitialized(); err != nil {
		return nil, err
	}
	return mgr, nil
}

// EnsureInitialized safely and lazily initializes SQLite connections, PRAGMAs, and schemas on first call.
func (m *DBManager) EnsureInitialized() error {
	m.initOnce.Do(func() {
		if err := os.MkdirAll(m.dataDir, 0755); err != nil {
			m.initErr = fmt.Errorf("failed to create data dir: %w", err)
			return
		}

		inboundPath := filepath.Join(m.dataDir, "inbound.db")
		outboundPath := filepath.Join(m.dataDir, "outbound.db")
		brainPath := filepath.Join(m.dataDir, "brain.db")

		inboundDB, err := openSQLite(inboundPath)
		if err != nil {
			m.initErr = fmt.Errorf("failed to open inbound.db: %w", err)
			return
		}

		outboundDB, err := openSQLite(outboundPath)
		if err != nil {
			_ = inboundDB.Close()
			m.initErr = fmt.Errorf("failed to open outbound.db: %w", err)
			return
		}

		brainDB, err := openSQLite(brainPath)
		if err != nil {
			_ = inboundDB.Close()
			_ = outboundDB.Close()
			m.initErr = fmt.Errorf("failed to open brain.db: %w", err)
			return
		}

		m.InboundDB = inboundDB
		m.OutboundDB = outboundDB
		m.BrainDB = brainDB

		if err := m.initSchemas(); err != nil {
			_ = m.Close()
			m.initErr = fmt.Errorf("failed to initialize schemas: %w", err)
			return
		}

		// Run initial zombie task cleanup on startup
		_, _ = m.reclaimZombieTasksInternal(3)
	})

	return m.initErr
}

func openSQLite(path string) (*sql.DB, error) {
	// Enable WAL mode and sub-ms tuning via DSN and initial PRAGMAs
	dsn := fmt.Sprintf("%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)", filepath.ToSlash(path))
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}

	db.SetMaxOpenConns(10)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(time.Hour)

	// Sub-ms tuning: MEMORY temp store + 256MB mmap
	initPragmas := `
	PRAGMA journal_mode = WAL;
	PRAGMA synchronous = NORMAL;
	PRAGMA busy_timeout = 5000;
	PRAGMA temp_store = MEMORY;
	PRAGMA mmap_size = 268435456;
	`
	if _, err := db.Exec(initPragmas); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("pragma initialization failed: %w", err)
	}

	return db, nil
}

func (m *DBManager) initSchemas() error {
	// 1. inbound.db schema
	inboundSchema := `
	CREATE TABLE IF NOT EXISTS inbound_queue (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		payload TEXT NOT NULL,
		status TEXT NOT NULL DEFAULT 'pending',
		lease_holder TEXT NOT NULL DEFAULT '',
		lease_expires_at INTEGER NOT NULL DEFAULT 0,
		retry_count INTEGER NOT NULL DEFAULT 0,
		idempotency_key TEXT NOT NULL DEFAULT '',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);
	CREATE INDEX IF NOT EXISTS idx_inbound_status ON inbound_queue(status, id);
	CREATE INDEX IF NOT EXISTS idx_inbound_lease ON inbound_queue(status, lease_expires_at);
	CREATE INDEX IF NOT EXISTS idx_inbound_idempotency ON inbound_queue(idempotency_key);
	`
	if _, err := m.InboundDB.Exec(inboundSchema); err != nil {
		return fmt.Errorf("inbound schema error: %w", err)
	}
	// Migrate missing columns if upgrading an existing DB
	_ = addColumnIfNotExists(m.InboundDB, "inbound_queue", "lease_holder", "TEXT NOT NULL DEFAULT ''")
	_ = addColumnIfNotExists(m.InboundDB, "inbound_queue", "lease_expires_at", "INTEGER NOT NULL DEFAULT 0")
	_ = addColumnIfNotExists(m.InboundDB, "inbound_queue", "retry_count", "INTEGER NOT NULL DEFAULT 0")
	_ = addColumnIfNotExists(m.InboundDB, "inbound_queue", "idempotency_key", "TEXT NOT NULL DEFAULT ''")

	// 2. outbound.db schema (including cryptographic ToolReceipts)
	outboundSchema := `
	CREATE TABLE IF NOT EXISTS outbound_queue (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		task_id TEXT NOT NULL,
		result TEXT NOT NULL,
		status TEXT NOT NULL DEFAULT 'pending',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);
	CREATE INDEX IF NOT EXISTS idx_outbound_status ON outbound_queue(status, id);

	CREATE TABLE IF NOT EXISTS tool_receipts (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		receipt_id TEXT UNIQUE NOT NULL,
		task_id TEXT NOT NULL,
		action TEXT NOT NULL,
		target TEXT NOT NULL,
		tier INTEGER NOT NULL,
		approved INTEGER NOT NULL,
		params_hash TEXT NOT NULL,
		signature TEXT NOT NULL,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);
	CREATE INDEX IF NOT EXISTS idx_receipts_task ON tool_receipts(task_id);
	`
	if _, err := m.OutboundDB.Exec(outboundSchema); err != nil {
		return fmt.Errorf("outbound schema error: %w", err)
	}

	// 3. brain.db schema with recipes, quarantine, FTS5, and single-row session_state
	brainSchema := `
	CREATE TABLE IF NOT EXISTS recipes (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT UNIQUE NOT NULL,
		trigger_keywords TEXT NOT NULL,
		execution_steps TEXT NOT NULL,
		metadata TEXT,
		quarantined INTEGER NOT NULL DEFAULT 0,
		failure_count INTEGER NOT NULL DEFAULT 0,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);

	CREATE VIRTUAL TABLE IF NOT EXISTS recipes_fts USING fts5(
		name,
		trigger_keywords,
		execution_steps,
		content='recipes',
		content_rowid='id'
	);

	CREATE TRIGGER IF NOT EXISTS recipes_ai AFTER INSERT ON recipes BEGIN
		INSERT INTO recipes_fts(rowid, name, trigger_keywords, execution_steps)
		SELECT new.id, new.name, new.trigger_keywords, new.execution_steps
		WHERE new.quarantined = 0;
	END;

	CREATE TRIGGER IF NOT EXISTS recipes_ad AFTER DELETE ON recipes BEGIN
		INSERT INTO recipes_fts(recipes_fts, rowid, name, trigger_keywords, execution_steps)
		SELECT 'delete', old.id, old.name, old.trigger_keywords, old.execution_steps
		WHERE old.quarantined = 0;
	END;

	CREATE TRIGGER IF NOT EXISTS recipes_au AFTER UPDATE ON recipes BEGIN
		INSERT INTO recipes_fts(recipes_fts, rowid, name, trigger_keywords, execution_steps)
		SELECT 'delete', old.id, old.name, old.trigger_keywords, old.execution_steps
		WHERE old.quarantined = 0;
		INSERT INTO recipes_fts(rowid, name, trigger_keywords, execution_steps)
		SELECT new.id, new.name, new.trigger_keywords, new.execution_steps
		WHERE new.quarantined = 0;
	END;

	CREATE TABLE IF NOT EXISTS session_state (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		last_file TEXT NOT NULL DEFAULT '',
		last_url TEXT NOT NULL DEFAULT '',
		last_recipe TEXT NOT NULL DEFAULT '',
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);
	INSERT OR IGNORE INTO session_state (id, last_file, last_url, last_recipe) VALUES (1, '', '', '');
	`
	if _, err := m.BrainDB.Exec(brainSchema); err != nil {
		return fmt.Errorf("brain schema error: %w", err)
	}
	_ = addColumnIfNotExists(m.BrainDB, "recipes", "quarantined", "INTEGER NOT NULL DEFAULT 0")
	_ = addColumnIfNotExists(m.BrainDB, "recipes", "failure_count", "INTEGER NOT NULL DEFAULT 0")

	if err := m.initTokenLedgerSchemaInternal(); err != nil {
		return fmt.Errorf("token ledger schema error: %w", err)
	}

	if err := m.initFileIndexSchemaInternal(); err != nil {
		return fmt.Errorf("file index schema error: %w", err)
	}

	if err := m.initJobsSchemaInternal(); err != nil {
		return fmt.Errorf("jobs schema error: %w", err)
	}

	return nil
}

// InitFileIndexSchema initializes file_index and file_index_fts in brain.db.
func (m *DBManager) InitFileIndexSchema() error {
	if err := m.EnsureInitialized(); err != nil {
		return err
	}
	return m.initFileIndexSchemaInternal()
}

func (m *DBManager) initFileIndexSchemaInternal() error {
	schema := `
	CREATE TABLE IF NOT EXISTS file_index (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		path TEXT UNIQUE NOT NULL,
		filename TEXT NOT NULL,
		ext TEXT NOT NULL,
		size_bytes INTEGER NOT NULL,
		mod_time INTEGER NOT NULL,
		snippet TEXT NOT NULL DEFAULT '',
		indexed_at INTEGER NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_file_index_path ON file_index(path);
	CREATE INDEX IF NOT EXISTS idx_file_index_ext ON file_index(ext);
	CREATE INDEX IF NOT EXISTS idx_file_index_mod ON file_index(mod_time);

	CREATE VIRTUAL TABLE IF NOT EXISTS file_index_fts USING fts5(
		filename,
		path,
		snippet,
		ext,
		content='file_index',
		content_rowid='id',
		tokenize='unicode61 remove_diacritics 1'
	);

	CREATE TRIGGER IF NOT EXISTS file_index_ai AFTER INSERT ON file_index BEGIN
		INSERT INTO file_index_fts(rowid, filename, path, snippet, ext)
		VALUES (new.id, new.filename, new.path, new.snippet, new.ext);
	END;

	CREATE TRIGGER IF NOT EXISTS file_index_ad AFTER DELETE ON file_index BEGIN
		INSERT INTO file_index_fts(file_index_fts, rowid, filename, path, snippet, ext)
		VALUES ('delete', old.id, old.filename, old.path, old.snippet, old.ext);
	END;

	CREATE TRIGGER IF NOT EXISTS file_index_au AFTER UPDATE ON file_index BEGIN
		INSERT INTO file_index_fts(file_index_fts, rowid, filename, path, snippet, ext)
		VALUES ('delete', old.id, old.filename, old.path, old.snippet, old.ext);
		INSERT INTO file_index_fts(rowid, filename, path, snippet, ext)
		VALUES (new.id, new.filename, new.path, new.snippet, new.ext);
	END;
	`
	_, err := m.BrainDB.Exec(schema)
	return err
}

func addColumnIfNotExists(db *sql.DB, table, column, colType string) error {
	query := fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s;", table, column, colType)
	_, err := db.Exec(query)
	// Ignore duplicate column errors
	return err
}

// Close closes all open database connections and stops background workers.
func (m *DBManager) Close() error {
	if m.reclaimCancel != nil {
		m.reclaimCancel()
		m.reclaimWg.Wait()
	}

	var firstErr error
	if m.InboundDB != nil {
		if err := m.InboundDB.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if m.OutboundDB != nil {
		if err := m.OutboundDB.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if m.BrainDB != nil {
		if err := m.BrainDB.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// ComputeSHA256 returns hex-encoded SHA-256 digest.
func ComputeSHA256(data string) string {
	h := sha256.Sum256([]byte(data))
	return hex.EncodeToString(h[:])
}

// EnqueueInbound inserts a new payload into inbound queue using SHA-256 idempotency key.
func (m *DBManager) EnqueueInbound(payload string) (int64, error) {
	key := ComputeSHA256(payload)
	return m.EnqueueInboundWithKey(payload, key)
}

// EnqueueInboundWithKey inserts with explicit idempotency key to prevent duplicate processing.
func (m *DBManager) EnqueueInboundWithKey(payload, idempotencyKey string) (int64, error) {
	if err := m.EnsureInitialized(); err != nil {
		return 0, err
	}
	if idempotencyKey == "" {
		idempotencyKey = ComputeSHA256(payload)
	}

	// Check if active or recently processed task with this idempotency key already exists
	var existingID int64
	var existingStatus string
	checkErr := m.InboundDB.QueryRow(
		"SELECT id, status FROM inbound_queue WHERE idempotency_key = ? AND status IN ('pending', 'processing') ORDER BY id DESC LIMIT 1",
		idempotencyKey,
	).Scan(&existingID, &existingStatus)

	if checkErr == nil && existingID > 0 {
		return existingID, nil // Return existing task without duplicating
	}

	res, err := m.InboundDB.Exec(
		"INSERT INTO inbound_queue (payload, status, idempotency_key) VALUES (?, 'pending', ?)",
		payload, idempotencyKey,
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// FetchNextInboundAtomic atomically claims the next pending task with default 30s lease.
func (m *DBManager) FetchNextInboundAtomic() (*QueueItem, error) {
	return m.FetchNextInboundWithLease("default_worker", 30*time.Second)
}

// FetchNextInboundWithLease atomically claims the next pending task with a specific lease duration and worker ID.
func (m *DBManager) FetchNextInboundWithLease(workerID string, leaseDuration time.Duration) (*QueueItem, error) {
	if err := m.EnsureInitialized(); err != nil {
		return nil, err
	}
	if workerID == "" {
		workerID = "default_worker"
	}
	if leaseDuration <= 0 {
		leaseDuration = 30 * time.Second
	}

	leaseExpiresAt := time.Now().Add(leaseDuration).UnixMilli()

	query := `
	UPDATE inbound_queue
	SET status = 'processing',
		lease_holder = ?,
		lease_expires_at = ?,
		retry_count = retry_count + 1,
		updated_at = CURRENT_TIMESTAMP
	WHERE id = (
		SELECT id FROM inbound_queue
		WHERE status = 'pending'
		ORDER BY id ASC
		LIMIT 1
	)
	RETURNING id, payload, status, lease_holder, lease_expires_at, retry_count, idempotency_key;
	`
	row := m.InboundDB.QueryRow(query, workerID, leaseExpiresAt)
	var item QueueItem
	if err := row.Scan(&item.ID, &item.Payload, &item.Status, &item.LeaseHolder, &item.LeaseExpiresAt, &item.RetryCount, &item.IdempotencyKey); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil // No pending items
		}
		return nil, err
	}
	return &item, nil
}

// RenewTaskLease extends the lease duration of an actively processing task.
func (m *DBManager) RenewTaskLease(id int64, workerID string, extension time.Duration) error {
	if err := m.EnsureInitialized(); err != nil {
		return err
	}
	newExpiresAt := time.Now().Add(extension).UnixMilli()
	res, err := m.InboundDB.Exec(
		"UPDATE inbound_queue SET lease_expires_at = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ? AND lease_holder = ? AND status = 'processing'",
		newExpiresAt, id, workerID,
	)
	if err != nil {
		return err
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 0 {
		return fmt.Errorf("task %d not found or lease expired/unowned by %s", id, workerID)
	}
	return nil
}

// ReclaimZombieTasks resets expired PROCESSING tasks to PENDING or marks exhausted ones FAILED_DEAD.
func (m *DBManager) ReclaimZombieTasks(maxRetries int) (int64, error) {
	if err := m.EnsureInitialized(); err != nil {
		return 0, err
	}
	return m.reclaimZombieTasksInternal(maxRetries)
}

func (m *DBManager) reclaimZombieTasksInternal(maxRetries int) (int64, error) {
	if maxRetries <= 0 {
		maxRetries = 3
	}
	nowMs := time.Now().UnixMilli()

	// 1. Mark exhausted retries as FAILED_DEAD
	exhaustQuery := `
	UPDATE inbound_queue
	SET status = 'FAILED_DEAD', updated_at = CURRENT_TIMESTAMP
	WHERE status = 'processing' AND lease_expires_at > 0 AND lease_expires_at < ? AND retry_count >= ?;
	`
	resDead, err := m.InboundDB.Exec(exhaustQuery, nowMs, maxRetries)
	if err != nil {
		return 0, fmt.Errorf("failed to mark dead tasks: %w", err)
	}
	deadCount, _ := resDead.RowsAffected()

	// 2. Reset expired recoverable tasks to pending
	recoverQuery := `
	UPDATE inbound_queue
	SET status = 'pending', lease_holder = '', lease_expires_at = 0, updated_at = CURRENT_TIMESTAMP
	WHERE status = 'processing' AND lease_expires_at > 0 AND lease_expires_at < ? AND retry_count < ?;
	`
	resRecover, err := m.InboundDB.Exec(recoverQuery, nowMs, maxRetries)
	if err != nil {
		return deadCount, fmt.Errorf("failed to recover zombie tasks: %w", err)
	}
	recoveredCount, _ := resRecover.RowsAffected()

	return deadCount + recoveredCount, nil
}

// StartZombieReclaimer starts a background goroutine that cleans up zombie tasks every 30s.
func (m *DBManager) StartZombieReclaimer(ctx context.Context, interval time.Duration, maxRetries int) {
	if interval <= 0 {
		interval = 30 * time.Second
	}
	reclaimCtx, cancel := context.WithCancel(ctx)
	m.reclaimCancel = cancel

	m.reclaimWg.Add(1)
	go func() {
		defer m.reclaimWg.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		for {
			select {
			case <-reclaimCtx.Done():
				return
			case <-ticker.C:
				_, _ = m.ReclaimZombieTasks(maxRetries)
			}
		}
	}()
}

// CompleteInbound updates status of an inbound task (e.g. 'completed' or 'failed').
func (m *DBManager) CompleteInbound(id int64, status string) error {
	_, err := m.InboundDB.Exec(
		"UPDATE inbound_queue SET status = ?, lease_holder = '', lease_expires_at = 0, updated_at = CURRENT_TIMESTAMP WHERE id = ?",
		status, id,
	)
	return err
}

// EnqueueOutbound pushes a result into the outbound queue.
func (m *DBManager) EnqueueOutbound(taskID, result string) (int64, error) {
	res, err := m.OutboundDB.Exec("INSERT INTO outbound_queue (task_id, result, status) VALUES (?, ?, 'pending')", taskID, result)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// LogToolReceipt logs an immutable cryptographic audit record in outbound.db.
func (m *DBManager) LogToolReceipt(receipt *ToolReceipt) error {
	if receipt == nil {
		return fmt.Errorf("nil receipt")
	}
	if receipt.ReceiptID == "" {
		receipt.ReceiptID = fmt.Sprintf("rcpt_%d_%s", time.Now().UnixNano(), ComputeSHA256(receipt.Action+receipt.Target)[:8])
	}
	appr := 0
	if receipt.Approved {
		appr = 1
	}

	query := `
	INSERT INTO tool_receipts (receipt_id, task_id, action, target, tier, approved, params_hash, signature)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?);
	`
	_, err := m.OutboundDB.Exec(
		query,
		receipt.ReceiptID,
		receipt.TaskID,
		receipt.Action,
		receipt.Target,
		receipt.Tier,
		appr,
		receipt.ParamsHash,
		receipt.Signature,
	)
	return err
}

// GetToolReceipt retrieves a tool receipt by receipt_id.
func (m *DBManager) GetToolReceipt(receiptID string) (*ToolReceipt, error) {
	query := `
	SELECT id, receipt_id, task_id, action, target, tier, approved, params_hash, signature, created_at
	FROM tool_receipts WHERE receipt_id = ?;
	`
	var r ToolReceipt
	var appr int
	err := m.OutboundDB.QueryRow(query, receiptID).Scan(
		&r.ID, &r.ReceiptID, &r.TaskID, &r.Action, &r.Target, &r.Tier, &appr, &r.ParamsHash, &r.Signature, &r.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	r.Approved = appr == 1
	return &r, nil
}

// UpsertRecipe adds or updates an automation recipe and keeps FTS5 updated.
func (m *DBManager) UpsertRecipe(r Recipe) error {
	query := `
	INSERT INTO recipes (name, trigger_keywords, execution_steps, metadata, quarantined, failure_count)
	VALUES (?, ?, ?, ?, 0, 0)
	ON CONFLICT(name) DO UPDATE SET
		trigger_keywords = excluded.trigger_keywords,
		execution_steps = excluded.execution_steps,
		metadata = excluded.metadata,
		quarantined = excluded.quarantined,
		failure_count = excluded.failure_count;
	`
	_, err := m.BrainDB.Exec(query, r.Name, r.TriggerKeywords, r.ExecutionSteps, r.Metadata)
	return err
}

// RecordRecipeFailure increments failure_count and applies 3-strike auto-quarantine.
func (m *DBManager) RecordRecipeFailure(recipeName string) (bool, error) {
	var id int64
	var failureCount int

	err := m.BrainDB.QueryRow(
		"SELECT id, failure_count FROM recipes WHERE name = ?",
		recipeName,
	).Scan(&id, &failureCount)
	if err != nil {
		return false, fmt.Errorf("recipe '%s' not found: %w", recipeName, err)
	}

	failureCount++
	quarantined := 0
	if failureCount >= 3 {
		quarantined = 1
	}

	_, err = m.BrainDB.Exec(
		"UPDATE recipes SET failure_count = ?, quarantined = ? WHERE id = ?",
		failureCount, quarantined, id,
	)
	if err != nil {
		return false, err
	}

	return quarantined == 1, nil
}

// ResetRecipeFailure resets failure count and un-quarantines recipe.
func (m *DBManager) ResetRecipeFailure(recipeName string) error {
	_, err := m.BrainDB.Exec(
		"UPDATE recipes SET failure_count = 0, quarantined = 0 WHERE name = ?",
		recipeName,
	)
	return err
}

// SeedStarterRecipes populates recipes from slice.
func (m *DBManager) SeedStarterRecipes(recipes []Recipe) error {
	for _, r := range recipes {
		if err := m.UpsertRecipe(r); err != nil {
			return err
		}
	}
	return nil
}

// LoadStarterRecipesFromFile loads JSON file into brain.db.
func (m *DBManager) LoadStarterRecipesFromFile(path string) (int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	var recipes []Recipe
	if err := json.Unmarshal(data, &recipes); err != nil {
		return 0, err
	}
	if err := m.SeedStarterRecipes(recipes); err != nil {
		return 0, err
	}
	return len(recipes), nil
}

// SearchRecipesFTS performs BM25 ranking top-N search on recipes_fts excluding quarantined recipes.
func (m *DBManager) SearchRecipesFTS(queryText string, limit int) ([]RecipeMatch, error) {
	if limit <= 0 {
		limit = 3
	}
	ftsQuery := cleanFTSQuery(queryText)
	if ftsQuery == "" {
		return nil, nil
	}

	searchSQL := `
	SELECT r.id, r.name, r.trigger_keywords, r.execution_steps, COALESCE(r.metadata, ''), r.quarantined, r.failure_count, bm25(recipes_fts) as rank
	FROM recipes_fts f
	JOIN recipes r ON f.rowid = r.id
	WHERE recipes_fts MATCH ? AND r.quarantined = 0
	ORDER BY rank ASC
	LIMIT ?;
	`
	rows, err := m.BrainDB.Query(searchSQL, ftsQuery, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var matches []RecipeMatch
	for rows.Next() {
		var rm RecipeMatch
		if err := rows.Scan(&rm.ID, &rm.Name, &rm.TriggerKeywords, &rm.ExecutionSteps, &rm.Metadata, &rm.Quarantined, &rm.FailureCount, &rm.Rank); err != nil {
			return nil, err
		}
		matches = append(matches, rm)
	}
	return matches, nil
}

// GetSessionState retrieves the single-row entity frame from brain.db.
func (m *DBManager) GetSessionState() (*SessionState, error) {
	query := `SELECT last_file, last_url, last_recipe, updated_at FROM session_state WHERE id = 1;`
	var s SessionState
	err := m.BrainDB.QueryRow(query).Scan(&s.LastFile, &s.LastURL, &s.LastRecipe, &s.UpdatedAt)
	if err != nil {
		if err == sql.ErrNoRows {
			return &SessionState{}, nil
		}
		return nil, err
	}
	return &s, nil
}

// UpdateSessionState updates the single-row entity frame in brain.db.
func (m *DBManager) UpdateSessionState(lastFile, lastURL, lastRecipe string) error {
	curr, _ := m.GetSessionState()
	if curr != nil {
		if lastFile == "" {
			lastFile = curr.LastFile
		}
		if lastURL == "" {
			lastURL = curr.LastURL
		}
		if lastRecipe == "" {
			lastRecipe = curr.LastRecipe
		}
	}

	query := `
	INSERT INTO session_state (id, last_file, last_url, last_recipe, updated_at)
	VALUES (1, ?, ?, ?, CURRENT_TIMESTAMP)
	ON CONFLICT(id) DO UPDATE SET
		last_file = excluded.last_file,
		last_url = excluded.last_url,
		last_recipe = excluded.last_recipe,
		updated_at = CURRENT_TIMESTAMP;
	`
	_, err := m.BrainDB.Exec(query, lastFile, lastURL, lastRecipe)
	return err
}

// FormatEntityFrame formats the 42-token compact single-row entity frame for micro-prompt injection.
func (m *DBManager) FormatEntityFrame() (string, error) {
	st, err := m.GetSessionState()
	if err != nil {
		return "Frame: file=none url=none recipe=none", nil
	}
	file := st.LastFile
	if file == "" {
		file = "none"
	}
	url := st.LastURL
	if url == "" {
		url = "none"
	}
	recipe := st.LastRecipe
	if recipe == "" {
		recipe = "none"
	}

	// Strictly compact: ~15-25 tokens
	return fmt.Sprintf("Frame: file=%s url=%s recipe=%s", file, url, recipe), nil
}

func cleanFTSQuery(text string) string {
	var words []string
	curr := ""
	for _, ch := range text {
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' {
			curr += string(ch)
		} else {
			if len(curr) > 1 {
				words = append(words, curr+"*")
			}
			curr = ""
		}
	}
	if len(curr) > 1 {
		words = append(words, curr+"*")
	}
	if len(words) == 0 {
		return ""
	}
	// Join with OR
	return strings.Join(words, " OR ")
}
