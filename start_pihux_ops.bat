@echo off
title PihuX Operations Center & Autonomous Supervisor
cd /d "%~dp0"

echo ==================================================================
echo   Starting PihuX v1.1 Production Operations ^& Autonomous Supervisor
echo ==================================================================
echo.

:: 1. ADB Reverse Port Forwarding for Termux Phone Bridge
echo [*] Initializing ADB Reverse Port Forwarding (tcp:8766 -^> tcp:8765)...
where adb >nul 2>nul
if %errorlevel% equ 0 (
    adb reverse tcp:8766 tcp:8765 2>nul
    echo [OK] ADB reverse forwarding established.
) else (
    if exist "D:\00_WORKSPACE\02_AREAS\system_and_mobile\tools\scrcpy\adb.exe" (
        "D:\00_WORKSPACE\02_AREAS\system_and_mobile\tools\scrcpy\adb.exe" reverse tcp:8766 tcp:8765 2>nul
        echo [OK] ADB reverse forwarding established via Scrcpy ADB.
    ) else (
        echo [!] Warning: adb.exe not found. Termux direct LAN will be used.
    )
)

:: 2. Check and start PihuX Go Server Daemon on port 8765
echo [*] Checking PihuX HTTP Server on port 8765...
netstat -ano | findstr ":8765" | findstr "LISTENING" >nul
if %errorlevel% equ 0 (
    echo [OK] PihuX HTTP Server is already running on http://localhost:8765
) else (
    echo [*] Starting PihuX Go Server Daemon...
    if exist "dist\pihux.exe" (
        start "PihuX Server Daemon" /min "dist\pihux.exe" serve --port 8765
    ) else (
        start "PihuX Server Daemon" /min pihux serve --port 8765
    )
    timeout /t 2 /nobreak >nul
    echo [OK] PihuX Server Daemon launched.
)

:: 3. Launch PihuX Autonomous Supervisor Loop
echo [*] Launching PihuX Autonomous Supervisor (Tier 1-3 Funnel)...
echo     Monitoring Manifest: D:\00_WORKSPACE\GOALS.md
echo     Web UI Dashboard:    http://localhost:8765
echo.
echo Press Ctrl+C in this window to stop the supervisor loop.
echo ==================================================================
echo.

python scripts\pihux_supervisor.py --loop --interval 60

pause
