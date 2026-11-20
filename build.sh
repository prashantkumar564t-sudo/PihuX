#!/usr/bin/env bash
# PihuX Cross-Platform Build Script (Linux / macOS / Termux)
set -e

echo "=========================================================="
echo " PihuX v1.1 Production Hardened Cross-Compiler Build Engine"
echo "=========================================================="

if ! command -v go &> /dev/null; then
    echo "[ERROR] 'go' compiler not found in PATH."
    echo "Install Go with: pkg install golang (on Termux) or sudo apt install golang (on Debian/Ubuntu)"
    exit 1
fi

mkdir -p dist

TARGET="${1:-all}"

build_windows() {
    echo ""
    echo "[*] Building Windows amd64 Binary (dist/pihux.exe)..."
    GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -ldflags="-s -w" -o dist/pihux.exe ./cmd/pihux
    echo "[+] Windows build complete: dist/pihux.exe"
}

build_termux() {
    echo ""
    echo "[*] Building Android Termux arm64 Binary (dist/pihux-termux-arm64)..."
    GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -ldflags="-s -w" -o dist/pihux-termux-arm64 ./cmd/pihux
    echo "[+] Termux arm64 build complete: dist/pihux-termux-arm64"
}

case "$TARGET" in
    windows)
        build_windows
        ;;
    termux)
        build_termux
        ;;
    *)
        build_windows
        build_termux
        ;;
esac

echo ""
echo "[✓] All requested target builds completed successfully."
