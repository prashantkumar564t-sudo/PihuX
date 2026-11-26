# Changelog - PihuX

All notable changes to the PihuX Hybrid Autonomous Agent are documented here.

## [v1.1.3] - 2026-11-23

### Added
- **Token-Efficient Autonomous Supervisor (`scripts/pihux_supervisor.py`)**:
  - Implemented 3-Tier Token Funnel architecture:
    - **Tier 1 (0 Tokens)**: Deterministically checks `D:\00_WORKSPACE\GOALS.md` and scans local system services/logs.
    - **Tier 2 (0 Cloud Tokens)**: Local Ollama `smollm2:360m` compression filter converting multi-line errors into 3-line structured JSON objects.
    - **Tier 3 (High-ROI Escalation)**: Invokes `agy.exe` with a compact ~170-token prompt enforcing verification contracts (`ruff`, `pytest`, `CHANGELOG.md`).
  - Safeguarded by a max-2-retry limit and 1-hour cooldown state ledger (`supervisor_state.json`), logging all escalation receipts to `outbound.db`.
- **Goals & System Watchlist Manifest (`D:\00_WORKSPACE\GOALS.md`)**:
  - Formatted `[ACTIVE_GOALS]` manifest tracking `contact-watchdog`, `delta-data-preserver`, and `daily-ops-report`.
  - Configured `[SYSTEM_WATCHLIST]` tracking health endpoints, databases, and error patterns.
- **Windows Operational Launcher (`start_pihux_ops.bat`)**:
  - Auto-initializes ADB reverse port forwarding (`tcp:8766 -> tcp:8765`).
  - Starts or verifies `pihux serve --port 8765` background HTTP daemon.
  - Launches `pihux_supervisor.py --loop --interval 60` with clean console feedback.

## [v1.1.2] - 2026-11-23

### Added
- **Embedded Single-File Web UI (`cmd/pihux/web/index.html`)**:
  - Embedded into the compiled Go binary using `//go:embed web/index.html`.
  - Resolves `404 page not found` on `GET http://localhost:8765/`, serving a responsive dark-themed control center.
  - Features real-time health indicator, prompt executor, quick-action chips (`check battery`, `system health`, `call Mom --dry-run`, `tokens`), a dedicated WhatsApp dispatcher with safety dry-run mode, and a monospace telemetry log viewer.
- **Instant Contact Watchdog & Auto-Sync (`scripts/contact_watchdog.py`)**:
  - 3-second lightweight daemon running on Android Termux (and PC).
  - Uses SHA-256 hash checking over phone contacts for near-zero CPU/battery consumption.
  - Discovers Desktop PihuX dynamically across Wi-Fi LAN and ADB reverse port forwarding (`tcp:8766 -> tcp:8765`).
  - Upserts deltas to local SQLite WAL database on Termux (`~/server/data/contacts_master.db`).
  - Pushes contact batches to Desktop PihuX via JSON-RPC 2.0 (`POST /rpc`, method: `sync_contacts`).
- **`sync_contacts` RPC Handler on Desktop (`cmd/pihux/main.go`)**:
  - Handles batch upsert into `D:/00_WORKSPACE/04_SECRETS_VAULT/contacts_master.db`.
  - Preserves manual VIP overrides (`is_primary=1`) and custom contact aliases.
  - Records transactional sync audit receipts in `outbound.db`.

### Changed
- **Server Startup Banner**:
  - Updated to explicitly print the Web UI URL (`http://localhost:8765`) and CLI chat hint (`[INFO] To chat in CLI, open a new terminal and run: pihux chat`).
- **Contact Priority Hierarchy**:
  - Updated `Mom` contact in `contacts_master.db` to designate alternate phone number `+919305315618` as primary VIP (`is_primary=1`) while archiving `+919026436212` as `Mom (Old)`.

---

## [v1.1.1] - 2026-11-23

### Fixed
- **Windows UTF-8 Emoji & Devanagari Console Support**:
  - Configured `sys.stdout.reconfigure(encoding="utf-8", errors="replace")` across `fast_wa.py`, `fast_dial.py`, `fast_ctrl.py`, `wa_ui_driver.py`, and `worker.py`.
  - Added `PYTHONUTF8=1` and `PYTHONIOENCODING=utf-8` to Go subprocess execution environment.
- **Deterministic Zero-Token SOP Routing**:
  - Added deterministic zero-token regex gates for `mobile_dial`, `whatsapp_send`, and `whatsapp_file` in `internal/sop/sop.go`, eliminating sub-1B LLM hallucination and reducing command latency from >4.6s to <15ms.

---

## [v1.1.0] - 2026-11-20

### Added
- Go Core Hybrid Orchestrator with pure Go CGO-free `modernc.org/sqlite`.
- On-Demand Python RPC 2.0 Worker with automatic process termination (<10MB idle RAM).
- Dual-SQLite persistence (`inbound.db`, `outbound.db`, `brain.db` with FTS5 BM25 search).
- Peer mesh synchronization bridge for multi-device laptop/phone agent coordination.
