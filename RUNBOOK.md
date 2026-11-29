# PihuX — Operational Runbook

## 1. Global PowerShell Commands (`$PROFILE` & `pihux v2.0` 1-Word CLI)
Available from any directory in PowerShell (`C:\Users\ASUS\Documents\WindowsPowerShell\Microsoft.PowerShell_profile.ps1` and `C:\Users\ASUS\Documents\PowerShell\Microsoft.PowerShell_profile.ps1`, both pointing to `D:\00_WORKSPACE\02_AREAS\pihux\dist\pihux.exe`):
- `pihux start` — Start headless 4-worker daemon silently on `:8765` (`CREATE_NO_WINDOW`)
- `pihux status` — Show SQLite WAL queue counts, active circuit breakers, and today's tokens
- `pihux check` — Enqueue 0-token Data Vault `watchdog_worker` health audit
- `pihux discover` — Enqueue 0-token DuckDB market anomaly scan
- `pihux backtest` — Enqueue 0-token strategy dropzone walk-forward sweep
- `pihux ask "<prompt>"` — Enqueue headless Hydrogen (`gemini-4-hydrogen-medium`) agent task
- `pihux brief` — Generate 0-token daily morning brief (`03_GOLD\daily_runs\YYYY-MM-DD_morning_brief.md`)
- `px <args>` — Run `pihux.exe` directly
- `px-start` / `px-stop` — Launch `start_pihux_ops.bat` / stop `pihux.exe`
- `px-ui` — Open `http://127.0.0.1:8765/` in browser
- `px-health` — Fetch `GET http://127.0.0.1:8765/api/health` JSON
- `px-sync` — Run single-pass `contact_watchdog.py --once`
- `px-call "<target>" [-DryRun]` — Zero-token voice call SOP
- `px-wa "<target>" "<message>" [-DryRun]` — Zero-token WhatsApp text SOP
- `px-file "<target>" "<filepath>" [-DryRun]` — Zero-token WhatsApp file SOP
- `px-open "<app>" [-DryRun]` — Zero-token friendly app launcher SOP (`setting`, `wifi`, `whatsapp`, etc.)

## 2. Environment Variables (Optional Overrides)
- `MOBILE_AI_BRIDGE_DIR`: Defaults to `D:\00_WORKSPACE\02_AREAS\system_and_mobile\Mobile_AI_Bridge`
- `ADB_PATH`: Defaults to `D:\00_WORKSPACE\02_AREAS\system_and_mobile\tools\scrcpy\adb.exe`

## 2. Start PihuX Server & Autonomous Supervisor
```cmd
cd /d D:\00_WORKSPACE\02_AREAS\pihux
start_pihux_ops.bat
```
Or manually in PowerShell:
```powershell
# 1. Connect Wireless ADB & establish reverse tunnel
mob-connect
D:\00_WORKSPACE\02_AREAS\system_and_mobile\tools\scrcpy\adb.exe reverse tcp:8766 tcp:8765

# 2. Start PihuX Go Server on port 8765
D:\00_WORKSPACE\02_AREAS\pihux\dist\pihux.exe serve --port 8765

# 3. (Optional) Start Supervisor Loop
python D:\00_WORKSPACE\02_AREAS\pihux\scripts\pihux_supervisor.py --loop --interval 60
```

## 3. Run Dry-Run, Build & Unit Tests
```powershell
cd D:\00_WORKSPACE\02_AREAS\pihux

# PihuX SOP /call, /wa & /sendfile dry-run verification (0 tokens)
.\dist\pihux.exe call "sudhakar bhaiya jetking" --dry-run
.\dist\pihux.exe run "call sudhakar bhaiya jetking --dry-run"
.\dist\pihux.exe run "wa mom Good Morning --dry-run"
.\dist\pihux.exe run "sendfile mom D:\00_WORKSPACE\02_AREAS\system_and_mobile\Mobile_AI_Bridge\README.md --dry-run"
.\dist\pihux.exe wa mom "Good Morning" --dry-run
.\dist\pihux.exe sendfile mom D:\00_WORKSPACE\02_AREAS\system_and_mobile\Mobile_AI_Bridge\README.md --dry-run

# Mobile_AI_Bridge dialer dry-run
mob-dial "sudhakar bhaiya jetking" -DryRun

# PihuX Go test suite & binary rebuild
go test ./...
go build -o dist\pihux.exe ./cmd/pihux

# PihuX Python worker & watchdog tests
pytest tests/test_worker.py
pytest tests/test_contact_watchdog.py -v

# Single-pass self-healing ADB + Termux SSH + Contact Watchdog check
python D:\00_WORKSPACE\02_AREAS\pihux\scripts\contact_watchdog.py --once
Get-Content D:\00_WORKSPACE\02_AREAS\pihux\logs\watchdog_status.json
```

## 4. Inspect Logs, Web UI & HTTP APIs (Port 8765)
- **Web UI Dashboard:** `http://127.0.0.1:8765/`
- **Live Telemetry API:** `GET http://127.0.0.1:8765/api/health`, `GET http://127.0.0.1:8765/api/jobs`
- **Zero-Token SOP & Job APIs:** `POST /api/sop` and `POST /api/jobs` both require `Authorization: Bearer <PIHUX_API_TOKEN>` (from env or `D:\00_WORKSPACE\04_SECRETS_VAULT\.pihux_token`)
  ```powershell
  # Test /api/health
  Invoke-RestMethod http://127.0.0.1:8765/api/health

  # Test /api/sop (requires Bearer token from PIHUX_API_TOKEN or .pihux_token; 5s duplicate cooldown)
  $tok = Get-PihuxToken
  Invoke-RestMethod -Method Post -Uri http://127.0.0.1:8765/api/sop -Headers @{ Authorization = "Bearer $tok" } -ContentType "application/json" -Body '{"command":"call","target":"sudhakar bhaiya jetking","dry_run":true}'
  ```
- **Mobile_AI_Bridge Logs:** `D:\00_WORKSPACE\02_AREAS\system_and_mobile\Mobile_AI_Bridge\logs`
- **Contacts Master DB:** `D:\00_WORKSPACE\04_SECRETS_VAULT\contacts_master.db`
- **Termux Check:** `python D:\00_WORKSPACE\02_AREAS\system_and_mobile\Mobile_AI_Bridge\termux_bridge.py --audit`

## 5. 5-Role PowerShell Sub-Agent Wrappers (`$PROFILE`)
Available in both PowerShell 5.1 & PowerShell 7 (`D:\00_WORKSPACE\02_AREAS\pihux\dist\pihux.exe`):
- `pihux-scout` — Enqueues `discover` (`scan`)
- `pihux-quant` — Enqueues `backtest` (`run`)
- `pihux-audit` — Enqueues `shell` running `quant_core.workers.watchdog_worker`
- `pihux-heal [-Repo <path>] [-Error <text>] [-TestCmd <cmd>]` — Enqueues `selfheal` JSON payload (defaults: `D:\00_WORKSPACE\02_AREAS\pihux`, `go test ./...`)
- `pihux-wait` — Starts daemon (`pihux start`), polls `pihux status` every 3s until `PENDING == 0` and `RUNNING == 0`, then prints final `pihux status` and runs `pihux brief`
- `pihux-meter [-Since "<ts>"] [-ResetNow]` — Shows unified all-time token ledger + fresh-account slice anchored by default to `2026-11-29 10:12:00+05:30` (`pihux status --since ...`)

## 6. Current Operational Policy & New Chat Handoff
- **`backtest` On Hold:** `pihux backtest` / `pihux-quant` is **paused/on-hold** while focusing on normal-work reliability (`agent`, `shell`, `status`, `brief`, `pihux-meter`, `pihux-audit`, `pihux-heal`, `pihux-wait`). Do not auto-enqueue `backtest` jobs until explicitly resumed.
- **Safe Desktop/Downloads Hygiene (`clean-desk` / `\WorkspaceAutoJanitor`):** `D:\00_WORKSPACE\02_AREAS\System_Maintenance_&_Sync\auto_janitor.py` routes loose files (`> 60m` grace) to `03_RESOURCES\Library` / `00_INBOX` / `03_GOLD`, stages eligible top-level folders into `00_INBOX\folder_review_staging` (never deletes), explicitly skips `.iso`, writes atomic JSON undo manifests in `System_Maintenance_&_Sync\manifests\`, and runs `daily_token_usage.py --save-ledger` with `PYTHONIOENCODING=utf-8` (`timeout=30`). `smollm2:360m` is not required for deterministic file-hygiene routing.
- **How to Resume in a New Chat:** Read `PROGRESS.md` (top section) and `RUNBOOK.md` first (plus `SPEC.md` and `D:\00_WORKSPACE\GEMINI.md` if touching architecture). Check health with `pihux status` and `pihux-meter` (anchored at `2026-11-29 10:12:00+05:30`).

## 7. Upcoming Pipeline Additions (Planned — Not Yet Active)
- **Discovery & Liquidity Extensions (Planned):** Optional `1h`/`4h` + net-of-friction (`Delta fees + 18% GST`) discovery filters, plus extended Delta Exchange & Indian index walk-forward integrations (Hard Capital Air-Gap remains enforced).
