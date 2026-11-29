# PihuX v2.0 — Autonomous Agent OS Specification

> **Status:** Canonical Blueprint Locked (Step 1)  
> **Runtime Binary:** `D:\00_WORKSPACE\02_AREAS\pihux\dist\pihux.exe`  
> **State Store:** `~/.pihux/data/brain.db` (SQLite WAL)  

---

## 1. Core Architecture & Resource Target (`< 30 MB` Idle RAM)
- **Single Headless Go Binary Daemon:**
  - `D:\00_WORKSPACE\02_AREAS\pihux\dist\pihux.exe serve --port 8765 --workers 4` runs headless in the background without launching the Antigravity Electron GUI.
  - Target idle memory footprint: **`< 30 MB` RSS** (with `< 50 MB` RSS under 2-job parallel smoke load).
- **4-Worker Concurrent Goroutine Pool (`--workers 4`):**
  - Fixed-size goroutine pool inside `internal/worker` consuming queued jobs from `~/.pihux/data/brain.db` (`jobs` table) via atomic SQLite claim transitions (`pending` → `running`).
  - Clean `SIGINT`/`SIGTERM` graceful shutdown drains in-flight workers and closes SQLite connections cleanly.
- **CLI Surface (`cmd/pihux/main.go`):**
  - `pihux serve --port 8765 [--workers 4]` — Starts the HTTP telemetry dashboard + 4-worker background job daemon.
  - `pihux enqueue --type <task_type> --payload <json_or_text> [--effort <low|medium|high>]` — Enqueues an idempotent job into `brain.db` (`jobs`).
  - `pihux status` — Prints worker pool state, job queue counts (`pending`, `running`, `done`, `failed`, `quarantined`), active circuit breakers, and daily token usage.
  - Legacy v1 zero-token CLI subcommands (`wa`, `sendfile`, `open`, `call`, `run`) remain preserved.

---

## 2. The 90/10 Token Law & Hydrogen Adaptive Effort Router
- **Tier 1 — 90% Deterministic Execution (0 AI Tokens):**
  - Handled natively by Go (`internal/sop/sop.go`) and deterministic Python workers (`quant_core`, DuckDB, `03_RESOURCES\Data_Vault\02_SILVER\DATA_CATALOG.json`).
  - Covers file routing, ADB/Termux health watchdogs, OHLCV data loading, vectorized backtesting, and math/walk-forward verification.
- **Tier 2/3 — 10% Headless Hydrogen CLI (`agy.exe`):**
  - Invoked only when non-deterministic reasoning, strategy rule parsing, research synthesis, or root-cause debugging is required:
    ```text
    agy.exe -p "<prompt>" --mode auto --dangerously-skip-permissions --output-format json --model gemini-4-hydrogen-medium --effort <low|medium|high> --add-dir D:\00_WORKSPACE
    ```
- **Adaptive Effort Mapping:**
  | Prefix / Trigger | Effort Level | Use Case |
  | :--- | :--- | :--- |
  | `AGENT[light]:` | `low` | Quick summaries, status checks, formatting |
  | `AGENT:` (default) | `medium` | Routine strategy rule parsing, research synthesis, standard tasks |
  | `AGENT[heavy]:` | `high` | Deep debugging, root-cause analysis, multi-file refactoring, or prompts `> 1,200` chars |

---

## 3. SQLite State Store & Concurrency Schema (`brain.db`)
- Builds cleanly on `internal/db/db.go` (`DBManager` managing `inbound.db`, `outbound.db`, and `brain.db` via `modernc.org/sqlite` without CGO).
- **Mandatory Startup PRAGMAs:**
  ```sql
  PRAGMA journal_mode = WAL;
  PRAGMA busy_timeout = 5000;
  PRAGMA synchronous = NORMAL;
  ```
- **Idempotency Key Format:**
  - `YYYY-MM-DD:<task_type>:<sha256(payload)[:12]>`
  - Enforced via `UNIQUE` constraint on `jobs.idempotency_key` (`INSERT OR IGNORE` / conflict check) to prevent duplicate execution across reboots or crashes.
- **`jobs` Table (`brain.db`):**
  ```sql
  CREATE TABLE IF NOT EXISTS jobs (
      id INTEGER PRIMARY KEY AUTOINCREMENT,
      idempotency_key TEXT UNIQUE NOT NULL,
      task_type TEXT NOT NULL,
      model TEXT NOT NULL DEFAULT 'gemini-4-hydrogen-medium',
      effort TEXT NOT NULL DEFAULT 'medium',
      payload TEXT NOT NULL,
      status TEXT NOT NULL DEFAULT 'pending', -- pending | running | done | failed | quarantined
      worker_id TEXT NOT NULL DEFAULT '',
      retries INTEGER NOT NULL DEFAULT 0,
      output_json TEXT NOT NULL DEFAULT '',
      report_path TEXT NOT NULL DEFAULT '',
      tokens_used INTEGER NOT NULL DEFAULT 0,
      created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
      finished_at DATETIME
  );
  CREATE INDEX IF NOT EXISTS idx_jobs_status_created ON jobs(status, created_at);
  ```
- **`circuit_breaker` Table (`brain.db`):**
  ```sql
  CREATE TABLE IF NOT EXISTS circuit_breaker (
      error_sig TEXT PRIMARY KEY,
      fail_count INTEGER NOT NULL DEFAULT 0,
      cooldown_until DATETIME
  );
  ```
- **Preserved v1 Schemas:** `inbound_queue` (`inbound.db`), `outbound_queue` & `tool_receipts` (`outbound.db`), `recipes`, `recipes_fts`, `session_state`, and token ledger (`brain.db`), plus `contacts_master.db` & `dispatch_audit.db` (`D:\00_WORKSPACE\04_SECRETS_VAULT\`).

---

## 4. The 6 Production Failure Mitigations (Mandatory Guardrails)
1. **No Fake Alpha:**
   - All strategy tests must pass `quant_core` `verifier.py` (6 math/look-ahead checks, next-bar execution, and 70/30 out-of-sample `PF >= 1.15`).
2. **Circuit Breaker:**
   - Maximum `2` retries per job (`retries <= 2`).
   - `1-hour` cooldown in `circuit_breaker` on identical `error_sig` before any matching job can re-run.
   - Daily token ceiling enforced via `brain.db` token ledger before invoking `agy.exe`.
3. **Context Compression:**
   - Never pass raw Parquet or CSV dumps to `agy.exe`.
   - Pass at most `<= 20` lines of DuckDB query output (`DESCRIBE`, `COUNT`, `MIN/MAX`, `LIMIT 10`) or log summary.
4. **Atomic File Writes:**
   - All `.md` and `.json` outputs (reports, status files, configs) must write to a temporary file first and commit via `os.replace` / atomic rename.
   - Single-writer state transitions in SQLite (`UPDATE ... WHERE status = 'pending' RETURNING ...`).
5. **Detached Windows Execution:**
   - Non-interactive background process spawning (`CREATE_NEW_PROCESS_GROUP` / detached flags on Windows) + clean `SIGINT`/`SIGTERM` signal handling, eliminating Windows console abort exit code `-1073741510` (`0xC000013A`).
6. **Hard Capital Air-Gap:**
   - Autonomous workers may only generate paper-trade configs and `03_RESOURCES\Data_Vault\03_GOLD\strategy_reports\` reports.
   - Live capital orders are strictly blocked from autonomous execution and require explicit human sign-off.

---

## 5. 3-Step Implementation Sequence (Next Turns)
- **Step 2:** Go SQLite WAL + Idempotency Queue + 4-Worker Pool + Circuit Breaker (`internal/db`, `internal/worker`, `cmd/pihux`).
- **Step 3:** Headless `agy.exe` Hydrogen Adapter + `orchestrator.py` & `GOALS.md` sync + 2-Job Parallel Smoke Test (`< 50 MB` RAM verification).
- **Step 4:** Overnight Anomaly Discovery & Git-Checkpointed Self-Healing Loop (`pytest` gate + auto-rollback).

---

## 6. Preserved v1.x Subsystem Contracts

### 6.1 SOP Router ↔ Mobile_AI_Bridge Contract
- **Go SOP Gate (`internal/sop/sop.go`):**
  - Evaluates incoming queries in `Gate.MatchAndExecute` (`< 5ms`, `0` LLM tokens).
  - Delegates mobile intents via `execMobileBridge(ctx, script, args...)` to `Mobile_AI_Bridge` (`D:\00_WORKSPACE\02_AREAS\system_and_mobile\Mobile_AI_Bridge`).
  - Supported mobile SOPs: `mobile_status` (`fast_ctrl.py info`), `mobile_unlock` (`wa_ui_driver.py --unlock`), `mobile_lock` (`wa_ui_driver.py --lock`), `sync_contacts` (`sync_contacts.py`), `mobile_dial` (`fast_dial.py`), `whatsapp_send` (`fast_wa.py`), `whatsapp_file` (`fast_ctrl.py send-file` / `fast_wa.py --files --dry-run`), `mobile_open` (`fast_ctrl.py open`).
- **CLI & Grammar:**
  - `wa <target> <message> [--dry-run]`, `sendfile <target> <filepath> [--dry-run]`, `open <app> [--dry-run]`, `call <target> [--dry-run]`.
  - `--dry-run` validates local paths/contacts via `contacts_master.db` without waking/unlocking the phone.
- **Python RPC Worker (`worker/worker.py`):**
  - `run_bridge_script(script_name, args, timeout_sec)` invokes `Mobile_AI_Bridge\.venv\Scripts\python.exe` (or `sys.executable` fallback).

### 6.2 ADB / Termux Fallback Rules
- **ADB Reverse Tunnel:** `start_pihux_ops.bat` establishes `adb reverse tcp:8766 tcp:8765` using `adb` in `PATH` or `D:\00_WORKSPACE\02_AREAS\system_and_mobile\tools\scrcpy\adb.exe`.
- **LAN Fallback:** If ADB reverse is unavailable, Termux connects directly over LAN to port `8765`.
- **Worker ADB Resolution:** `Mobile_AI_Bridge` resolves `ADB_PATH` → `ADB_EXE_PATH` (`mobile_bridge.env`) → `02_AREAS\...\adb.exe` → `shutil.which("adb")`.

### 6.3 HTTP Server & Live Telemetry Dashboard (Port 8765)
- **`GET /`**: Serves embedded single-file HTML/JS dashboard (`//go:embed web/index.html`) with zero external CDN dependencies (`200 OK`, `text/html; charset=utf-8`).
- **`GET /api/health`**: Returns JSON telemetry (`status`, `version`, `uptime`, `timestamp`, `adb`, `contacts_db`, `watchdog`, `sop_logs`).
- **`POST /api/sop`**: Safe JSON bridge for zero-token SOP commands (`call`, `wa`, `sendfile`, `open`).
  - **Authentication:** `Authorization: Bearer <PIHUX_API_TOKEN>` (`subtle.ConstantTimeCompare`, `401` if missing/invalid). Loaded from `PIHUX_API_TOKEN` or `D:\00_WORKSPACE\04_SECRETS_VAULT\.pihux_token`.
  - **Duplicate-Send Guard:** Identical `(command, target, message)` payloads within 5 seconds return `429 Too Many Requests`.

### 6.4 Self-Healing Watchdog & `watchdog_status.json` Schema
- **Location:** `D:\00_WORKSPACE\02_AREAS\pihux\logs\watchdog_status.json` (overridable via `PIHUX_WATCHDOG_STATUS_FILE`), written atomically (temp file + `os.replace`).
- **Self-Healing, ARP Discovery & SHA-256 Sync Rule:**
  1. Verify Wireless ADB connection for `.last_ip` target; auto-run `adb connect <target>` on drop and increment `reconnect_count`.
  2. **ARP Subnet Auto-Discovery:** On `.last_ip:5555` failure, parse `arp -a` dynamic entries on the active `/24` subnet, probe TCP `5555`, connect, and update `Mobile_AI_Bridge\config\.last_ip`.
  3. Probe TCP port `8022` (Termux `sshd`) on the phone IP to set `termux_ssh_reachable`.
  4. Compute SHA-256 of `D:\00_WORKSPACE\04_SECRETS_VAULT\contacts_master.db`; push to Termux only when the hash changes.

---

## 7. Planned Roadmap (Non-Binding)
> Locked guardrails (`90/10 Token Law`, `No Fake Alpha`, `Circuit Breaker`, `Context Compression`, `Atomic File Writes`, `Detached Execution`, `Hard Capital Air-Gap`) remain strictly unchanged.
- **PowerShell 5-Role Sub-Agent Wrappers:** `pihux-scout`, `pihux-quant`, `pihux-audit`, `pihux-heal`, `pihux-wait` with completion-before-return gating.
- **Discovery Scanner Refinements (Opt-In):** `1h`/`4h` timeframe scans and net-of-friction (`Delta fees + 18% GST`) filtering when explicitly enabled.
- **Extended Liquidity & Workspace Automations:** Additional Delta Exchange & Indian index walk-forward integrations and workspace/media automations under Hard Capital Air-Gap.
