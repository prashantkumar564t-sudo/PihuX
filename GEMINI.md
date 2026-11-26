# PihuX — Permanent Architecture & Engineering Rules

## 1. Core Architecture
- **Go Orchestrator (Port 8765):** `cmd/pihux/main.go` serves CLI, REPL, and HTTP/Web UI on port `8765` (with Termux ADB reverse `tcp:8766 -> tcp:8765`), keeping idle RAM `< 10 MB`.
- **Zero-Token SOP Gate (`internal/sop/sop.go`):** Intercepts deterministic commands (`system_health`, `check_battery`, `list_skills`, `sync_github_recipes`, `mobile_status`, `mobile_unlock`, `mobile_lock`, `call`, `whatsapp`) in `< 5ms` with **0 LLM tokens** before touching FTS5 or the micro-prompt router.
- **Deterministic Python Workers:**
  - `worker/worker.py`: Pure stdlib JSON-RPC 2.0 on-demand worker (spawns & exits cleanly).
  - `Mobile_AI_Bridge` (`D:\00_WORKSPACE\02_AREAS\system_and_mobile\Mobile_AI_Bridge`): External mobile execution workers (`fast_dial.py`, `fast_wa.py`, `fast_ctrl.py`, `wa_ui_driver.py`, `sync_contacts.py`).
- **SQLite WAL Persistence (`internal/db/db.go`):** CGO-free `modernc.org/sqlite` managing `inbound.db`, `outbound.db`, and `brain.db` (FTS5 BM25) with `PRAGMA journal_mode=WAL` and `PRAGMA synchronous=NORMAL`.

## 2. Path & Environment Discipline
- **No Hardcoded Legacy Paths:** Never hardcode `01_PROJECTS` paths. Use environment variables (`PIHUX_MOBILE_BRIDGE_DIR`, `ADB_PATH`) or `02_AREAS\system_and_mobile` defaults.
- **Mandatory End-of-Session Logging:** Record all completed migrations, test outputs, and next milestones with a date stamp in `PROGRESS.md`.
