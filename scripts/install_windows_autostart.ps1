# PihuX Windows 11 Silent Auto-Startup Installer
# Registers a resilient logon Scheduled Task with hidden window & restart-on-failure
param (
    [int]$Port = 8765,
    [string]$TaskName = "PihuX_Background_Daemon"
)

$ErrorActionPreference = "Stop"

Write-Host "==========================================================" -ForegroundColor Cyan
Write-Host " PihuX Windows 11 Background Daemon Autostart Engine" -ForegroundColor Cyan
Write-Host "==========================================================" -ForegroundColor Cyan

$baseDir = Split-Path -Parent $PSScriptRoot
$exePath = Join-Path $baseDir "dist\pihux.exe"

if (-not (Test-Path $exePath)) {
    Write-Host "[!] $exePath not found. Compiling first..." -ForegroundColor Yellow
    & "$baseDir\build.ps1" -Target windows
}

if (-not (Test-Path $exePath)) {
    Write-Host "[ERROR] Could not find or build $exePath" -ForegroundColor Red
    exit 1
}

Write-Host "[*] Target Binary: $exePath" -ForegroundColor Green
Write-Host "[*] Service Port:  $Port" -ForegroundColor Green

# 1. Prepare action with hidden window ensuring Ollama is active
$psArgs = "-WindowStyle Hidden -NoProfile -ExecutionPolicy Bypass -Command `"& { try { (Invoke-RestMethod -Uri 'http://127.0.0.1:11434/api/tags' -TimeoutSec 1) } catch { if (Test-Path '$env:LOCALAPPDATA\Programs\Ollama\ollama.exe') { Start-Process -FilePath '$env:LOCALAPPDATA\Programs\Ollama\ollama.exe' -ArgumentList 'serve' -WindowStyle Hidden; Start-Sleep -Seconds 2 } }; & '$exePath' serve --port $Port }`""
$action = New-ScheduledTaskAction -Execute "powershell.exe" -Argument $psArgs -WorkingDirectory $baseDir

# 2. Trigger at user logon
$trigger = New-ScheduledTaskTrigger -AtLogOn -User "$env:USERDOMAIN\$env:USERNAME"

# 3. Settings: unlimited execution time, run on battery, restart on failure up to 3 times
$settings = New-ScheduledTaskSettingsSet `
    -AllowStartIfOnBatteries `
    -DontStopIfGoingOnBatteries `
    -ExecutionTimeLimit (New-TimeSpan -Days 0) `
    -RestartCount 3 `
    -RestartInterval (New-TimeSpan -Minutes 1) `
    -MultipleInstances IgnoreNew `
    -StartWhenAvailable

# 4. Register Scheduled Task
Write-Host "[*] Registering Scheduled Task '$TaskName'..." -ForegroundColor Cyan
Register-ScheduledTask -TaskName $TaskName -Action $action -Trigger $trigger -Settings $settings -Force | Out-Null
Write-Host "[+] Scheduled Task '$TaskName' successfully registered!" -ForegroundColor Green

# 5. Start task immediately
Write-Host "[*] Starting '$TaskName' daemon now..." -ForegroundColor Cyan
Start-ScheduledTask -TaskName $TaskName
Start-Sleep -Seconds 2

# 6. Verify task status
$task = Get-ScheduledTask -TaskName $TaskName
Write-Host "[+] Task State: $($task.State)" -ForegroundColor Green

# 7. Check if port is listening
try {
    $tcp = Test-NetConnection -ComputerName "127.0.0.1" -Port $Port -WarningAction SilentlyContinue
    if ($tcp.TcpTestSucceeded) {
        Write-Host "[+] PihuX Daemon is active and listening on port $Port!" -ForegroundColor Green
    } else {
        Write-Host "[*] Port $Port not yet responding, daemon initializing in background." -ForegroundColor Yellow
    }
} catch {
    Write-Host "[*] Background check complete." -ForegroundColor Yellow
}

Write-Host "==========================================================" -ForegroundColor Cyan
Write-Host " Windows Auto-Startup Setup Complete!" -ForegroundColor Cyan
Write-Host "==========================================================" -ForegroundColor Cyan
