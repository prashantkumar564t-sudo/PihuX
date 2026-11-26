# PihuX v1.0 Hybrid Autonomous Agent

## Architecture Overview

**PihuX** is a high-performance, resource-efficient hybrid autonomous agent engineered with **Go Orchestration**, **On-Demand Python RPC 2.0**, and **Dual-SQLite Persistence**.

It is specifically designed to run seamlessly across desktop workstations and mobile resource-constrained environments (Android Termux) with:
- **Idle RAM footprint < 10 MB** (Go core orchestrator).
- **On-Demand Subprocess Execution** (Python worker spawns only when heavy automation or browser CDP is requested, then cleanly terminates).
- **Zero-Token SOP Gate**: Standard Operating Procedures (`system_health`, `check_battery`, `list_skills`, `sync_github_recipes`) execute in `< 5ms` with `0 LLM tokens`.
- **CGO-Free Pure Go SQLite**: Uses `modernc.org/sqlite` with WAL mode and native FTS5 full-text search.

```
                      +-----------------------------+
                      |         User Input          |
                      | (CLI / REPL / HTTP JSON-RPC)|
                      +--------------+--------------+
                                     |
                                     v
                      +-----------------------------+
                      |  Zero-Token SOP Gate        |  < 5ms, 0 tokens
                      |  (Health, Battery, Skills)  |
                      +-------+-------------+-------+
                              |             |
                         (Handled)     (Unhandled)
                              |             |
                              v             v
                       Instant Reply  +------------------------------+
                                      |  Brain.db FTS5 (BM25 Top-3)  |
                                      +-------------+----------------+
                                                    |
                                               (No Match)
                                                    v
                                      +------------------------------+
                                      |  Micro-Prompt Router (<180T) |
                                      |  - Gemini 1.5 Flash          |
                                      |  - Colab OpenAI Tunnel       |
                                      |  - Local Ollama (qwen2.5)    |
                                      |  + 2-Retry Steering Guard    |
                                      +-------------+----------------+
                                                    |
                                                    v
                   +------------------------------------------------+
                   |          On-Demand Execution Layer             |
                   |                                                |
                   |  [Go Internal Direct]   [Python RPC Worker]    |
                   |  - Inbound/Outbound DB  - folder_organizer     |
                   |  - Recipe Automation    - auto_backup          |
                   |                         - github_manifest_sync |
                   |                         - browser_cdp (:9222)  |
                   |                         (spawns & terminates)  |
                   +------------------------------------------------+
```

---

## 1. Directory Structure

```
pihux/
├── cmd/
│   └── pihux/
│       └── main.go               # Unified CLI (chat REPL, run, serve HTTP)
├── internal/
│   ├── db/
│   │   ├── db.go                 # Inbound, Outbound & Brain SQLite (WAL + FTS5)
│   │   └── db_test.go            # Dual-SQLite and BM25 search test suite
│   ├── sop/
│   │   ├── sop.go                # Deterministic Zero-Token SOP Gate (<5ms, 0 tokens)
│   │   └── sop_test.go           # SOP signature matching test suite
│   ├── router/
│   │   ├── router.go             # Micro-prompt router (<180 tokens) + 2-retry steering
│   │   └── router_test.go        # Multi-provider fallback and steering tests
│   └── rpc/
│       ├── rpc.go                # Subprocess manager for on-demand Python worker
│       └── rpc_test.go           # RPC lifecycle and timeout test suite
├── worker/
│   └── worker.py                 # Pure Python Standard Library RPC 2.0 worker
├── recipes/
│   └── starter_recipes.json      # 5 Starter recipes (NotebookLM, GDrive, Health, etc.)
├── tests/
│   └── test_worker.py            # Pytest test suite for worker handlers
├── dist/                         # Compiled binaries for Windows amd64 & Android arm64
├── build.ps1                     # Windows cross-compiler script
├── build.sh                      # Linux / Termux cross-compiler script
├── go.mod                        # Go module with modernc.org/sqlite
└── PROJECT_CONTEXT.md            # Architecture & operational specification
```

---

## 2. Core Components

### A. Dual-SQLite + Brain Persistence (`internal/db/`)
- **`inbound.db`**: Stores incoming queries and tasks. Employs atomic `UPDATE ... RETURNING id, payload, status` so tasks are claimed in a single atomic database statement without race conditions.
- **`outbound.db`**: Stores outbound task execution results and notifications.
- **`brain.db`**: Stores recipes catalog with an SQLite **FTS5** virtual table (`recipes_fts`). Fast BM25 scoring returns top-3 relevant recipes.
- **Pragmas**: All connections run in `WAL` mode (`PRAGMA journal_mode=WAL`), `PRAGMA synchronous=NORMAL`, and `PRAGMA busy_timeout=5000` to prevent database locks.

### B. Deterministic Zero-Token SOP Gate (`internal/sop/`)
- Intercepts deterministic tasks before calling any LLM:
  1. `system_health`: Host metrics, CPU, Go runtime allocations, goroutines, uptime.
  2. `check_battery`: Android Termux `termux-battery-status` / Windows CIM / AC status.
  3. `list_skills`: Lists built-in SOP gates and registered brain recipes.
  4. `sync_github_recipes`: Re-indexes recipes into `brain.db` with 0 token consumption.
- Evaluates in **< 5ms** and consumes **0 LLM tokens**.

### C. Micro-Prompt Router with 2-Retry Steering Guard (`internal/router/`)
- Micro-prompt is kept strictly under **180 tokens** (~60 tokens).
- Dynamic provider failover:
  1. `GEMINI_API_KEY`: High-speed Gemini 1.5 REST API.
  2. `COLAB_TUNNEL_URL`: OpenAI-compatible completions tunnel.
  3. `OLLAMA_URL`: Local Ollama instance (`qwen2.5:0.5b`).
  4. Deterministic heuristic fallback when offline.
- **2-Retry JSON Steering Guard**: Enforces strict JSON schema (`action`, `target`, `params`). If unparsable or malformed, feeds a corrective prompt up to 2 retries before fallback.

### D. On-Demand Python Worker (`internal/rpc/` & `worker/worker.py`)
- Python Standard Library only (`json`, `sys`, `urllib.request`, `shutil`, `gzip`, `pathlib`). No pip dependencies needed.
- Handlers:
  - `folder_organizer`: Sorts directories into Documents, Images, Audio, Video, Archives, Code, and Others safely without overwriting.
  - `auto_backup`: Creates `.tar.gz` or `.zip` timestamped archives of files/directories.
  - `github_manifest_sync`: Downloads JSON manifests via HTTP.
  - `browser_cdp`: Queries Chrome DevTools Protocol on port 9222.
- **Memory optimization**: The Go orchestrator launches `python worker/worker.py` only during execution of a worker task and terminates it upon response delivery, maintaining an idle memory footprint **< 10 MB**.

### E. Unified CLI (`cmd/pihux/main.go`)
- `pihux chat`: Interactive terminal REPL.
- `pihux run "<query>"`: Single headless command execution.
- `pihux serve --port 8765`: CORS-enabled JSON-RPC 2.0 HTTP server supporting:
  - `POST /rpc`: JSON-RPC 2.0 (`execute`, `health`)
  - `GET /health`: Agent health status

---

## 3. Starter Recipes (`recipes/starter_recipes.json`)
1. **`notebooklm_pipeline`**: Extract text from notes/documents and format brief for NotebookLM ingestion.
2. **`gdrive_sync`**: Package workspace and synchronize with Google Drive.
3. **`system_health_audit`**: Run zero-token diagnostics, inspect RAM, battery, and queue depth.
4. **`downloads_cleaner`**: Clean and categorize messy Downloads folder into organized directories.
5. **`github_recipe_sync`**: Update recipe definitions from remote Git repositories.

---

## 4. Build & Cross-Compilation

Using pure Go `modernc.org/sqlite`, CGO is completely disabled (`CGO_ENABLED=0`), allowing simple cross-compilation:

```powershell
# Windows PowerShell
.\build.ps1 -Target all
```

```bash
# Linux / Android Termux
bash build.sh all
```

Target binaries are placed in `dist/`:
- `dist/pihux.exe` (Windows x64)
- `dist/pihux-termux-arm64` (Android Termux aarch64)

---

## 5. Embedded Single-File Web UI (`cmd/pihux/web/index.html`)

- Served directly at `GET http://localhost:8765/` via Go 1.22+ `go:embed`.
- Responsive dark glassmorphism interface featuring:
  - Real-time connection and latency ping (`/health` monitoring every 5s).
  - Autonomous task & query execution prompt with history.
  - Zero-Token SOP quick-action shortcuts (`check battery`, `system health`, `call Mom --dry-run`, `pihux-guide`, `find file main.go`, `tokens`).
  - Mobile AI Bridge quick WhatsApp message dispatcher with safety dry-run toggle.
  - Live response & execution telemetry log viewer (route, latency ms, prompt/output tokens).

---

## 6. Instant Contact Watchdog & Auto-Sync Engine (`scripts/contact_watchdog.py`)

- **Sub-Millisecond Hash Detection**: Evaluates phone contacts every 3 seconds via SHA-256 hash comparison across unique contacts, achieving near-zero idle CPU and battery impact.
- **Local SQLite Caching**: Automatically upserts new or modified contacts into Termux's `/data/data/com.termux/files/home/server/data/contacts_master.db`.
- **Dynamic Peer Discovery & ADB Reverse Forwarding**:
  - Automatically probes `http://127.0.0.1:8766/health`, `http://10.234.123.190:8765/health`, and `http://127.0.0.1:8765/health`.
  - Immune to dynamic Wi-Fi DHCP renumbering via ADB reverse port forwarding (`adb reverse tcp:8766 tcp:8765`).
- **Desktop RPC Endpoint (`POST /rpc` -> `sync_contacts`)**:
  - Atomically upserts contact batches into `D:/00_WORKSPACE/04_SECRETS_VAULT/contacts_master.db`.
  - Preserves custom VIP primary flags (`is_primary=1`) and custom aliases.
  - Logs execution receipts in `outbound.db`.

---

## 7. Token-Efficient Autonomous Supervisor (`scripts/pihux_supervisor.py`)

- **Manifest Integration**: Reads structured goals and operational health targets from `D:\00_WORKSPACE\GOALS.md` (`[ACTIVE_GOALS]` and `[SYSTEM_WATCHLIST]`).
- **3-Tier Token Funnel Architecture**:
  1. **Tier 1 (Deterministic Check - 0 Tokens)**: Inspects goal target paths and scans logs for error signatures (`Traceback`, `Exception:`, `FATAL`) in sub-10ms.
  2. **Tier 2 (Context Compression - 0 Cloud Tokens)**: Leverages local Ollama (`smollm2:360m`) to distill multi-line stack traces or unstructured goal notes into a 3-line structured JSON (root cause, failing component, proposed fix).
  3. **Tier 3 (High-ROI Escalation to `agy.exe`)**: Only when a new goal needs scaffolding or a verified code error occurs, constructs a compact (~150-180 token) prompt and invokes `agy.exe` non-interactively with strict self-verification contracts (`ruff`, `pytest`, `CHANGELOG.md`).
- **Safeguards**: Max-2-retry cooldown ledger (`supervisor_state.json`) and transactional receipt logging to `outbound.db`.
- **Launcher**: `start_pihux_ops.bat` boots the ADB reverse tunnel, verifies `pihux serve`, and starts the supervisor loop.


