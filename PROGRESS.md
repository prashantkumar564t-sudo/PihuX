# PihuX — Progress Log

## 2026-11-26 16:30 IST — Phase 1 Upgrades (U2: API Bearer Auth + 5s Dedup Guard, U3: ARP Auto-IP Discovery)
### Completed
- **Zero-Code-First Spec Update:** Documented `Authorization: Bearer <PIHUX_API_TOKEN>`, 5-second duplicate payload cooldown (`429`), and ARP subnet auto-discovery in [SPEC.md](file:///C:/Users/ASUS/projects/pihux/SPEC.md).
- **U2 (`cmd/pihux/main.go` + `$PROFILE`):**
  - Added `getOrCreateAPIToken()` (reads `PIHUX_API_TOKEN` env var or `D:\00_WORKSPACE\04_SECRETS_VAULT\.pihux_token`, auto-generating a 32-byte hex token if missing).
  - Enforced `subtle.ConstantTimeCompare` Bearer auth on `POST /api/sop` (`401` when missing/invalid) while keeping `GET /` and `GET /api/health` locally readable.
  - Added 5-second `(command, target, message, query)` duplicate-send guard (`429 Too Many Requests`).
  - Added `Get-PihuxToken` helper to `$PROFILE`.
- **U3 (`scripts/contact_watchdog.py`):**
  - Added `discover_adb_via_arp(5555)` parsing `arp -a` dynamic entries on the active local `/24` subnet, probing port `5555`, connecting, and updating `Mobile_AI_Bridge\config\.last_ip`.
- **Verification:**
  - `python -m pytest tests/test_contact_watchdog.py -v`: **2 passed in 0.12s** (including `test_arp_auto_ip_discovery_updates_last_ip`).
  - `go test -v ./cmd/pihux/...` & `go test ./...`: all packages passed (`TestHTTPDashboardAndAPIs` `1.24s` verifying `401`, `200`, `429`).
  - `go build -o dist\pihux.exe ./cmd/pihux`: succeeded (`exit code 0`).

## 2026-11-26 16:21 IST — `/open` Zero-Token SOP & `px-open` Global Command
### Completed
- Updated [SPEC.md](file:///C:/Users/ASUS/projects/pihux/SPEC.md) with `/open <app> [--dry-run]` SOP grammar, CLI subcommand, and `POST /api/sop` support.
- Added `mobile_open` SOP in [sop.go](file:///C:/Users/ASUS/projects/pihux/internal/sop/sop.go), `pihux open` CLI subcommand & `"open"` route in [main.go](file:///C:/Users/ASUS/projects/pihux/cmd/pihux/main.go), and `TestOpenAppSOP` in [sop_test.go](file:///C:/Users/ASUS/projects/pihux/internal/sop/sop_test.go).
- Added `--dry-run` to `fast_ctrl.py open` and `px-open` to PowerShell `$PROFILE`.
- **Verification:** `go test ./...` passed (`internal/sop` `3.393s`, `cmd/pihux` `11.358s`), `dist\pihux.exe` rebuilt, and `px-open setting -DryRun` resolved `pkg | com.android.settings` (`Route: sop | Tokens: 0 | 399ms`).

## 2026-11-26 15:48 IST — Unified PowerShell `$PROFILE` (`px-*` Commands)
### Completed
- Verified existing `mob-dial`, `mob-connect`, `mob-wa`, `mob-file`, and `mob-status` functions in `C:\Users\ASUS\Documents\WindowsPowerShell\Microsoft.PowerShell_profile.ps1`.
- Added `# === PihuX + Mobile_AI_Bridge Unified Control ===` block with `$env:MOBILE_AI_BRIDGE_DIR`, `$env:ADB_PATH`, `$Global:PIHUX_ROOT`, `$Global:PIHUX_EXE`, and global functions `px`, `px-start`, `px-stop`, `px-ui`, `px-health`, `px-sync`, `px-call`, `px-wa`, `px-file`.
- Verified in fresh shell from `C:\Users\ASUS`:
  - `Get-Command px, px-start, px-stop, px-ui, px-health, px-sync, px-call, px-wa, px-file` resolved all 9 functions.
  - `px-call "sudhakar bhaiya jetking" -DryRun`: `Sudhakar Bhaiya Jetking -> +91****09` (`9.07ms` lookup, `175ms` total, `0` tokens).
  - `px-wa "mom" "Good Morning" -DryRun`: `Mom -> 9193****18` (`6.80ms` lookup, `358ms` total, `0` tokens).
- Documented global `px-*` commands in [RUNBOOK.md](file:///C:/Users/ASUS/projects/pihux/RUNBOOK.md).

## 2026-11-26 15:46 IST — P3: Self-Healing Wireless ADB + Termux SSH Watchdog & `/api/health`
### Completed
- **Zero-Code-First Spec Update:** Updated [SPEC.md](file:///C:/Users/ASUS/projects/pihux/SPEC.md) and `Mobile_AI_Bridge\SPEC.md` with `watchdog_status.json` schema, SHA-256 sync rule, and `/api/health` integration.
- **Implementation:**
  - Upgraded `scripts/contact_watchdog.py` (v1.2): verifies Wireless ADB via `.last_ip` and auto-reconnects on drop (`reconnect_count`), probes TCP port `8022` (`termux_ssh_reachable`), computes SHA-256 of `contacts_master.db` before pushing to Termux, and atomically writes `logs/watchdog_status.json` (`--once` supported).
  - Updated `GET /api/health` in `cmd/pihux/main.go` (`getWatchdogHealth()`) to include parsed `watchdog` telemetry when `watchdog_status.json` exists.
  - Added unit tests in `tests/test_contact_watchdog.py` (`pytest`) and updated `cmd/pihux/main_test.go` (`TestHTTPDashboardAndAPIs`).
- **Verification:**
  - `python -m pytest tests/test_contact_watchdog.py -v`: `1 passed in 0.09s`.
  - `python scripts/contact_watchdog.py --once`: upserted `135` contacts, generated `logs/watchdog_status.json` (`adb_connected: true`, `adb_target: 10.234.123.210:5555`, `termux_ssh_reachable: true`, `contacts_sha256: 5331445ba10918aeb0fff9fbec253fdcf47284a34b9119b4165c0340d6980a7f`).
  - `go test ./...` & `go build -o dist\pihux.exe ./cmd/pihux`: all packages passed (`cmd/pihux` `2.714s`, `exit code 0`).

## 2026-11-26 15:43 IST — P2: Port 8765 Web UI & Live Telemetry Dashboard
### Completed
- **Zero-Code-First Spec Update:** Updated [SPEC.md](file:///C:/Users/ASUS/projects/pihux/SPEC.md) with `GET /`, `GET /api/health`, and `POST /api/sop` contracts.
- **Implementation (`cmd/pihux/main.go`, `cmd/pihux/web/index.html`, `cmd/pihux/main_test.go`):**
  - Refactored HTTP mux into `newHTTPHandler(o *Orchestrator, peerMgr *bridge.PeerManager)` for clean unit testing with `httptest`.
  - Wired `GET /` (embedded `web/index.html`, zero external CDNs), `GET /api/health` (uptime, ADB connection & battery telemetry, `contacts_master.db` status, last 20 SOP audit logs), and `POST /api/sop` (`call`, `wa`, `sendfile` with `dry_run` boolean support).
  - Updated `cmd/pihux/web/index.html` health polling to consume `/api/health`.
  - Added `TestHTTPDashboardAndAPIs` in `cmd/pihux/main_test.go`.
- **Rebuild & Live Verification (`2026-11-26 15:43 IST`):**
  - `go test -v ./cmd/pihux/...` & `go test ./...`: all packages passed (`TestHTTPDashboardAndAPIs` `1.30s`).
  - `go build -o dist\pihux.exe ./cmd/pihux`: succeeded (`exit code 0`).
  - Live `pihux.exe serve --port 8765` verification (cleanly stopped PID `20264` after test):
    - `GET http://127.0.0.1:8765/` → `200 OK` (`15916` bytes)
    - `GET http://127.0.0.1:8765/api/health` → `200 OK` (`status: healthy`, `adb.connected: true`, `10.234.123.210:5555`)
    - `POST http://127.0.0.1:8765/api/sop` (`{"command":"call","target":"sudhakar bhaiya jetking","dry_run":true}`) → `200 OK` (`sop_name: mobile_dial`, `zero_tokens: true`, `duration_ms: 315`)

## 2026-11-26 15:39 IST — P1: Zero-Token WhatsApp Text & File Dispatch SOP (`/wa` & `/sendfile`)
### Completed
- **Zero-Code-First Spec Update:** Updated `SPEC.md` in both `PihuX` and `Mobile_AI_Bridge` with exact `/wa` and `/sendfile` SOP grammar, CLI subcommands, `--dry-run` behavior, and exit codes.
- **Implementation (`internal/sop/sop.go`, `cmd/pihux/main.go`, `internal/sop/sop_test.go`):**
  - Added deterministic zero-token SOP routes for `wa <target> <message>` / `/wa <target> <message>` and `sendfile <target> <filepath>` / `/sendfile <target> <filepath>` with `--dry-run` support.
  - `whatsapp_file` validates local `<filepath>` via `os.Stat` before dispatch and routes `--dry-run` to `fast_wa.py <target> --files <filepath> --dry-run` (live routes to `fast_ctrl.py send-file <target> <filepath>`).
  - Added `pihux wa` and `pihux sendfile` CLI subcommands in `cmd/pihux/main.go`.
  - Added `TestWhatsAppAndSendFileSOP` in `internal/sop/sop_test.go` covering `/wa`, `wa`, `/sendfile`, `sendfile`, `--dry-run`, and missing-file edge cases.
- **Rebuild & Verification:**
  - `go test -v ./internal/sop/...`: `TestZeroTokenSOPGate` & `TestWhatsAppAndSendFileSOP` passed (`2.545s`).
  - `go test ./...`: all packages passed; `go build -o dist\pihux.exe ./cmd/pihux` succeeded (`exit code 0`).
  - `.\dist\pihux.exe run "wa mom Good Morning --dry-run"`:
    - `Target Resolved: 'Mom' -> 9193****18 (Score: 1500.0)` | `Text to Send: "Good Morning"` | `DB Lookup: 5.83 ms` | `[Route: sop | Tokens: In=0 Out=0 Total=0 | 707ms]`
  - `.\dist\pihux.exe run "sendfile mom D:\00_WORKSPACE\02_AREAS\system_and_mobile\Mobile_AI_Bridge\README.md --dry-run"`:
    - `Target Resolved: 'Mom' -> 9193****18 (Score: 1500.0)` | `Files to Dispatch (1 files): ['D:\\00_WORKSPACE\\02_AREAS\\system_and_mobile\\Mobile_AI_Bridge\\README.md']` | `DB Lookup: 9.07 ms` | `[Route: sop | Tokens: In=0 Out=0 Total=0 | 409ms]`

## 2026-11-26 15:33 IST — `PihuX` Path Migration, Rebuild & SOP `/call` Verification
### Completed
- **Updated Stale Paths & Centralized Config (`MOBILE_AI_BRIDGE_DIR` / `ADB_PATH`):**
  - `internal/sop/sop.go` (`execMobileBridge`): checks `MOBILE_AI_BRIDGE_DIR` → `MOB_BRIDGE_DIR` → `D:\00_WORKSPACE\02_AREAS\system_and_mobile\Mobile_AI_Bridge`.
  - `worker/worker.py` (`MOBILE_BRIDGE_DIR`): checks `MOBILE_AI_BRIDGE_DIR` → `MOBILE_BRIDGE_DIR` → `D:\00_WORKSPACE\02_AREAS\system_and_mobile\Mobile_AI_Bridge`.
  - `start_pihux_ops.bat`: updated Scrcpy `adb.exe` fallback to `D:\00_WORKSPACE\02_AREAS\system_and_mobile\tools\scrcpy\adb.exe`.
  - `scripts/contact_watchdog.py`: checks `ADB_PATH` → `shutil.which("adb")` → `02_AREAS\...\adb.exe`, and resolves `config\.last_ip` via `MOBILE_AI_BRIDGE_DIR`.
  - `scripts/pihux_supervisor.py`: resolves `Mobile_AI_Bridge\logs` via `MOBILE_AI_BRIDGE_DIR`.
  - Verified `contacts_master.db` resolution across `cmd/pihux/main.go`, `scripts/contact_watchdog.py`, and `scripts/pihux_supervisor.py` points to `D:\00_WORKSPACE\04_SECRETS_VAULT\contacts_master.db`.
- **Rebuild & Test Verification (`2026-11-26 15:33 IST`):**
  - `go test ./...`: all Go test packages passed (`internal/sop` `1.754s`).
  - `go build -o dist\pihux.exe ./cmd/pihux`: succeeded (`exit code 0`).
  - `rg -n "01_PROJECTS" C:\Users\ASUS\projects\pihux`: zero matches in code/scripts (only historical references in `GEMINI.md` / `PROGRESS.md`).
  - `.\dist\pihux.exe run "call sudhakar bhaiya jetking --dry-run"`:
    - `Resolved 'sudhakar bhaiya jetking' -> Sudhakar Bhaiya Jetking [Score: 1400.0 | Speed: 10.17ms (DB: 1.48ms)]`
    - `Target verified: Sudhakar Bhaiya Jetking -> +91****09` (`Route: sop | Tokens: In=0 Out=0 Total=0 | 238ms`)
  - `.\dist\pihux.exe call "sudhakar bhaiya jetking" --dry-run`:
    - `Resolved 'sudhakar bhaiya jetking' -> Sudhakar Bhaiya Jetking [Score: 1400.0 | Speed: 13.93ms (DB: 3.73ms)]`
    - `Target verified: Sudhakar Bhaiya Jetking -> +91****09` (`Route: sop | Tokens: In=0 Out=0 Total=0 | 208ms`)

## 2026-11-26 — Blueprint Initialization & `Mobile_AI_Bridge` Audit
- Located PihuX root at `C:\Users\ASUS\projects\pihux` and audited Go/Python entrypoints.
- Fixed ADB and workspace paths in `D:\00_WORKSPACE\02_AREAS\system_and_mobile\Mobile_AI_Bridge` (`fast_dial.py`, `fast_wa.py`, `fast_ctrl.py`, `wa_ui_driver.py`, `bridge/adb_client.py`).
- Created Zero-Code-First blueprints (`GEMINI.md`, `SPEC.md`, `RUNBOOK.md`, `PROGRESS.md`) in both `PihuX` and `Mobile_AI_Bridge`.
