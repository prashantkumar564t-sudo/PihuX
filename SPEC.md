# PihuX — Integration & Technical Specification

## 1. SOP Router ↔ Mobile_AI_Bridge Contract
- **Go SOP Gate (`internal/sop/sop.go`):**
  - Evaluates incoming queries in `Gate.MatchAndExecute`.
  - Delegates mobile intents via `execMobileBridge(ctx, script, args...)` to `Mobile_AI_Bridge` (`D:\00_WORKSPACE\02_AREAS\system_and_mobile\Mobile_AI_Bridge`).
  - Supported mobile SOPs: `mobile_status` (`fast_ctrl.py info`), `mobile_unlock` (`wa_ui_driver.py --unlock`), `mobile_lock` (`wa_ui_driver.py --lock`), `sync_contacts` (`sync_contacts.py`), `mobile_dial` (`fast_dial.py`), `whatsapp_send` (`fast_wa.py`), `whatsapp_file` (`fast_ctrl.py send-file` / `fast_wa.py --files --dry-run`).

### Zero-Token `/wa` and `/sendfile` SOP Grammar & CLI Contract
- **WhatsApp Text Dispatch (`whatsapp_send`):**
  - **SOP Grammar:** `wa <target> <message> [--dry-run]` or `/wa <target> <message> [--dry-run]` (also supports `whatsapp <target>: <message>`).
  - **CLI Subcommand:** `pihux wa <target> <message> [--dry-run]` or `pihux run "wa <target> <message> [--dry-run]"`.
  - **Worker Invocation:** `fast_wa.py <target> --text <message> [--dry-run]`.
  - **`--dry-run` Behavior:** Resolves `<target>` via `contacts_master.db` and previews message without waking/unlocking the phone or sending live messages.
  - **Exit Codes:** `0` on success/dry-run match; `1` on contact lookup or dispatch failure; `2` if blocked by pre-flight call/proximity guard.
- **WhatsApp File Dispatch (`whatsapp_file`):**
  - **SOP Grammar:** `sendfile <target> <filepath> [--dry-run]` or `/sendfile <target> <filepath> [--dry-run]`.
  - **CLI Subcommand:** `pihux sendfile <target> <filepath> [--dry-run]` or `pihux run "sendfile <target> <filepath> [--dry-run]"`.
  - **Worker Invocation:**
    - Live: `fast_ctrl.py send-file <target> <filepath>` (or `fast_wa.py <target> --files <filepath>`).
    - Dry-Run (`--dry-run`): Validates local `<filepath>` existence (`os.Stat`), then invokes `fast_wa.py <target> --files <filepath> --dry-run` to resolve contact via `contacts_master.db` without unlocking the phone or sending live files.
  - **Exit Codes:** `0` on success/dry-run match; `1` if file missing, contact lookup fails, or dispatch fails.
- **Friendly App Launcher (`mobile_open`):**
  - **SOP Grammar:** `open <app> [--dry-run]` or `/open <app> [--dry-run]`.
  - **CLI Subcommand:** `pihux open <app> [--dry-run]` or `pihux run "open <app> [--dry-run]"`.
  - **Worker Invocation:** `fast_ctrl.py open <app> [--dry-run]` (resolves friendly aliases via `wa_ui_driver.resolve_app_target` without launching on device when `--dry-run` is set).
  - **HTTP API (`POST /api/sop`):** Accepts `{"command": "open", "target": "<app>", "dry_run": true|false}`.
  - **Exit Codes:** `0` on success/dry-run resolution; `1` on unknown app, launch abort, or foreground verification failure.
- **Python RPC Worker (`worker/worker.py`):**
  - `run_bridge_script(script_name, args, timeout_sec)` invokes `Mobile_AI_Bridge\.venv\Scripts\python.exe` (or `sys.executable` fallback) for `fast_wa.py` (40s) and `fast_dial.py` (20s).

## 2. SQLite Schemas & Persistence
- **`inbound.db`**: Atomic task queue (`UPDATE ... RETURNING id, payload, status`, lease expiration, idempotency key).
- **`outbound.db`**: Execution results (`task_id`, `result`, `status`).
- **`brain.db`**: `recipes_fts` (FTS5 BM25 top-3 lookup), `session_state` (compact context frame), and token ledger (`internal/db/token_ledger.go`).
- **`contacts_master.db` & `dispatch_audit.db`** (`D:\00_WORKSPACE\04_SECRETS_VAULT\`): Shared WAL-mode SQLite databases used by `Mobile_AI_Bridge` and synced to Termux (`~/.pihux/data/contacts_master.db`).

## 3. ADB / Termux Fallback Rules
- **ADB Reverse Tunnel:** `start_pihux_ops.bat` establishes `adb reverse tcp:8766 tcp:8765` using `adb` in `PATH` or `D:\00_WORKSPACE\02_AREAS\system_and_mobile\tools\scrcpy\adb.exe`.
- **LAN Fallback:** If ADB reverse is unavailable, Termux connects directly over LAN to port `8765`.
- **Worker ADB Resolution:** `Mobile_AI_Bridge` resolves `ADB_PATH` → `ADB_EXE_PATH` (`mobile_bridge.env`) → `02_AREAS\...\adb.exe` → `shutil.which("adb")`, failing with `FileNotFoundError` if missing.

## 4. HTTP Server & Live Telemetry Dashboard (Port 8765)
- **`GET /`**: Serves embedded single-file HTML/JS dashboard (`//go:embed web/index.html`) with zero external CDN dependencies (`200 OK`, `text/html; charset=utf-8`).
- **`GET /api/health`**: Returns JSON telemetry:
  - `status`, `version`, `uptime`, `timestamp`
  - `adb`: ADB connection status & battery telemetry (via `sopGate` / `check_battery` / `adb devices`)
  - `contacts_db`: `contacts_master.db` path, existence, and contact count
  - `watchdog`: parsed `watchdog_status.json` telemetry block (when `watchdog_status.json` exists)
  - `sop_logs`: last 20 SOP audit logs (`tool_receipts` / in-memory SOP ring buffer)
- **`POST /api/sop`**: Safe JSON bridge to execute zero-token SOP commands (`call`, `wa`, `sendfile`, `open`):
  - **Authentication:** Requires `Authorization: Bearer <PIHUX_API_TOKEN>` (validated via `subtle.ConstantTimeCompare`, returning `401 Unauthorized` if missing/invalid). Token is loaded from `PIHUX_API_TOKEN` env var or `D:\00_WORKSPACE\04_SECRETS_VAULT\.pihux_token` (auto-generated as 32-byte hex if missing). `GET /` and `GET /api/health` remain locally readable without auth.
  - **Duplicate-Send Guard:** Identical `(command, target, message)` payloads within a 5-second cooldown window are rejected with `429 Too Many Requests`.
  - Request JSON: `{"command": "call" | "wa" | "sendfile" | "open", "target": "...", "message": "...", "filepath": "...", "dry_run": true|false}` (or `{"query": "...", "dry_run": true|false}`).
  - Enforces `dry_run: true` by appending `--dry-run` before invoking `sopGate.MatchAndExecute`.
  - Response JSON: `{"handled": true, "zero_tokens": true, "sop_name": "...", "duration_ms": ..., "summary": "...", "data": {...}}`.

## 5. Self-Healing Watchdog & `watchdog_status.json` Schema
- **Location:** `C:\Users\ASUS\projects\pihux\logs\watchdog_status.json` (overridable via `PIHUX_WATCHDOG_STATUS_FILE`), written atomically (temp file + `os.replace`).
- **Schema:**
  ```json
  {
    "adb_connected": true,
    "adb_target": "10.234.123.210:5555",
    "termux_ssh_reachable": true,
    "contacts_sha256": "<hex>",
    "last_sync_at": "2026-11-26T15:45:00Z",
    "reconnect_count": 0
  }
  ```
- **Self-Healing, ARP Discovery & SHA-256 Sync Rule:**
  1. Verify Wireless ADB connection for `.last_ip` target; auto-run `adb connect <target>` on drop and increment `reconnect_count`.
  2. **ARP Subnet Auto-Discovery:** If `.last_ip:5555` fails to connect, parse `arp -a` dynamic entries on the active local subnet, probe TCP port `5555`, connect to the responding IP, and update `Mobile_AI_Bridge\config\.last_ip`.
  3. Probe TCP port `8022` (Termux `sshd`) on the phone IP (`socket.create_connection((ip, 8022), timeout=1.5)`) to set `termux_ssh_reachable`.
  4. Compute SHA-256 of `D:\00_WORKSPACE\04_SECRETS_VAULT\contacts_master.db`; push to Termux only when the hash changes from the previous persisted hash.
