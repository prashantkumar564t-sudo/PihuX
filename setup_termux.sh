#!/usr/bin/env bash
set -e

echo "=================================================="
echo " PihuX Mobile Offline Bootstrap (Termux arm64)"
echo "=================================================="

# 1. Set executable permissions & clean ELF for Android Bionic if needed
echo "[*] Setting executable permissions..."
chmod +x ./pihux
if command -v termux-elf-cleaner >/dev/null 2>&1; then
    echo "[*] Running termux-elf-cleaner on pihux..."
    termux-elf-cleaner ./pihux 2>/dev/null || true
fi

if [ -f "worker/worker.py" ]; then
    chmod +x worker/worker.py
fi

# 2. Create ~/.pihux directories WITHOUT any GEMINI_API_KEY
echo "[*] Initializing ~/.pihux directory structure..."
mkdir -p "$HOME/.pihux"
mkdir -p "$HOME/.pihux/data"
mkdir -p "$HOME/.pihux/workspace"
mkdir -p "$HOME/.pihux/recipes"
mkdir -p "$HOME/.pihux/logs"

# Copy starter recipes to ~/.pihux/recipes if present
if [ -f "recipes/starter_recipes.json" ]; then
    cp recipes/starter_recipes.json "$HOME/.pihux/recipes/" 2>/dev/null || true
fi

# 3. Configure offline environment (OLLAMA_URL=http://127.0.0.1:11434)
ENV_FILE="$HOME/.pihux/.env"
echo "[*] Setting offline configuration in $ENV_FILE..."
cat << 'EOF' > "$ENV_FILE"
# PihuX Mobile Offline Configuration
# Offline / Local-first mode (Zero remote API keys)
OLLAMA_URL=http://127.0.0.1:11434
OLLAMA_MODEL=smollm2:360m
EOF

export OLLAMA_URL="http://127.0.0.1:11434"
export OLLAMA_MODEL="smollm2:360m"
unset GEMINI_API_KEY 2>/dev/null || true

# 4. Run pihux doctor
echo "[*] Executing ./pihux doctor..."
./pihux doctor

echo "=================================================="
echo " Setup complete! PihuX is ready for offline use."
echo "=================================================="
