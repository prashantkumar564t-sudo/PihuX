# PihuX — Operational Runbook

## 1. Global PowerShell Commands (`$PROFILE`)
Available from any directory in PowerShell (`C:\Users\ASUS\Documents\WindowsPowerShell\Microsoft.PowerShell_profile.ps1`):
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
cd /d C:\Users\ASUS\projects\pihux
start_pihux_ops.bat
```
Or manually in PowerShell:
```powershell
# 1. Connect Wireless ADB & establish reverse tunnel
mob-connect
D:\00_WORKSPACE\02_AREAS\system_and_mobile\tools\scrcpy\adb.exe reverse tcp:8766 tcp:8765

# 2. Start PihuX Go Server on port 8765
C:\Users\ASUS\projects\pihux\dist\pihux.exe serve --port 8765

# 3. (Optional) Start Supervisor Loop
python C:\Users\ASUS\projects\pihux\scripts\pihux_supervisor.py --loop --interval 60
```

## 3. Run Dry-Run, Build & Unit Tests
```powershell
cd C:\Users\ASUS\projects\pihux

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
python C:\Users\ASUS\projects\pihux\scripts\contact_watchdog.py --once
Get-Content C:\Users\ASUS\projects\pihux\logs\watchdog_status.json
```

## 4. Inspect Logs, Web UI & HTTP APIs (Port 8765)
- **Web UI Dashboard:** `http://127.0.0.1:8765/`
- **Live Telemetry API:** `GET http://127.0.0.1:8765/api/health`
- **Zero-Token SOP API:** `POST http://127.0.0.1:8765/api/sop`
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
