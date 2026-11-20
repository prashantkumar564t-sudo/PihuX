# PihuX Cross-Platform Build Script (Windows PowerShell)
param (
    [string]$Target = "all"
)

$ErrorActionPreference = "Stop"

Write-Host "==========================================================" -ForegroundColor Cyan
Write-Host " PihuX v1.1 Production Hardened Cross-Compiler Build Engine" -ForegroundColor Cyan
Write-Host "==========================================================" -ForegroundColor Cyan

# Verify Go installation
if (Test-Path "C:\Program Files\Go\bin") {
    $env:PATH = "C:\Program Files\Go\bin;" + $env:PATH
}
$goInstalled = Get-Command go -ErrorAction SilentlyContinue
if (-not $goInstalled) {
    Write-Host "[ERROR] 'go' compiler not found in PATH." -ForegroundColor Red
    Write-Host "Please install Go 1.22+ from https://go.dev/dl/ or run: winget install GoLang.Go" -ForegroundColor Yellow
    exit 1
}

# Ensure dist directory
if (-not (Test-Path "dist")) {
    New-Item -ItemType Directory -Path "dist" | Out-Null
}

function Build-Windows {
    Write-Host "`n[*] Building Windows amd64 Binary (dist/pihux.exe)..." -ForegroundColor Green
    $env:GOOS = "windows"
    $env:GOARCH = "amd64"
    $env:CGO_ENABLED = "0"
    go build -ldflags="-s -w" -o dist/pihux.exe ./cmd/pihux
    if ($LASTEXITCODE -ne 0) { throw "Windows build failed with exit code $LASTEXITCODE" }
    Write-Host "[+] Windows build complete: dist/pihux.exe" -ForegroundColor Green
}

function Build-Termux {
    Write-Host "`n[*] Building Android Termux arm64 Binary (dist/pihux-termux-arm64)..." -ForegroundColor Green
    $env:GOOS = "linux"
    $env:GOARCH = "arm64"
    $env:CGO_ENABLED = "0"
    go build -buildmode=pie -ldflags="-s -w" -o dist/pihux-termux-arm64 ./cmd/pihux
    if ($LASTEXITCODE -ne 0) { throw "Termux arm64 build failed with exit code $LASTEXITCODE" }
    Write-Host "[+] Termux arm64 build complete: dist/pihux-termux-arm64" -ForegroundColor Green

    Write-Host "`n[*] Creating clean offline mobile bundle (dist/pihux-mobile-offline.zip)..." -ForegroundColor Green
    python scripts/build_mobile_bundle.py
    if ($LASTEXITCODE -ne 0) { throw "Bundle packaging failed with exit code $LASTEXITCODE" }
}

switch ($Target.ToLower()) {
    "windows" { Build-Windows }
    "termux"  { Build-Termux }
    default   {
        Build-Windows
        Build-Termux
    }
}

Write-Host "`n[OK] All requested target builds completed successfully." -ForegroundColor Cyan
