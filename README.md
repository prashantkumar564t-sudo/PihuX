<div align="center">

# ⚡ PihuX (v1.1)

**Ultra-Low Latency (<15ms Cold Boot), Low-Memory (<10MB Idle RAM) Hybrid Autonomous Agent & System Watchdog**

[![Go Version](https://img.shields.io/badge/Go-1.22%2B-00ADD8?style=flat&logo=go)](https://go.dev/)
[![Python](https://img.shields.io/badge/Python-3.10%2B-3776AB?style=flat&logo=python)](https://www.python.org/)
[![SQLite](https://img.shields.io/badge/SQLite-WAL%20%2B%20FTS5-003B57?style=flat&logo=sqlite)](https://sqlite.org/)
[![Ollama](https://img.shields.io/badge/Ollama-smollm2%3A360m-black?style=flat)](https://ollama.com/)
[![License](https://img.shields.io/badge/License-MIT-green.svg)](LICENSE)
[![Platform](https://img.shields.io/badge/Platform-Windows%20%7C%20Linux%20%7C%20Android%20Termux-blue)](https://github.com/)

</div>

---

## 📌 Overview

**PihuX** is a production-hardened hybrid autonomous agent engineered with a **CGO-Free Pure Go Orchestration Core**, an **On-Demand Python RPC 2.0 Subprocess Worker**, a **Dual-SQLite WAL/FTS5/BM25 Persistence Layer**, and a **Dual-Brain Hybrid Routing Engine** (Local Sub-1B Ollama + Strict Reserve Gemini API).

Designed to run seamlessly across high-end desktop workstations (Windows 11) and resource-constrained edge devices (Android Termux) with:
- **Sub-15ms Cold Boot:** Lazy database initialization and memory-mapped IO.
- **< 10 MB Idle RAM Footprint:** Subprocess isolation spawns Python only on demand and cleans up immediately.
- **Zero-Token SOP Gate (< 5ms):** Deterministic admin, battery, and health tasks execute without invoking LLMs.
- **Local Sub-1B Primary Brain:** Uses local `smollm2:360m` with `keep_alive: "30s"` for routine reasoning, preserving API quotas.
- **Authenticated Peer Mesh Bridge (:8765):** Sub-50ms bidirectional LAN discovery, RPC query proxying, and offline escalation synchronization.

---

## 🏗️ Architecture & Request Flow

```
                              +---------------------------------------+
                              |              User Input               |
                              |  (CLI / REPL / JSON-RPC / Peer Mesh)  |
                              +-------------------+-------------------+
                                                  |
                                                  v
                              +---------------------------------------+
                              |        Zero-Token SOP Gate            |  < 5ms, 0 tokens
                              |  (Health, Battery, Skills, Recipes)   |
                              +---------+-------------------+---------+
                                        |                   |
                                   (Matched)           (Unmatched)
                                        |                   |
                                        v                   v
                                  Instant Reply   +------------------------------------+
                                                  |   Sub-ms FTS5 File Hunter / BM25   |  < 5ms, 0 tokens
                                                  +---------+--------------------+-----+
                                                            |                    |
                                                       (File Match)         (Not File)
                                                            |                    |
                                                            v                    v
                                                      File Results    +------------------------------------+
                                                                      |  Dual-Brain Hybrid Router          |
                                                                      |  - Mode: ollama_first (Default)    |
                                                                      |  - Model: smollm2:360m (Local)     |
                                                                      |  - Reserve: Gemini API (Explicit)  |
                                                                      +------------------+-----------------+
                                                                                         |
                                           +---------------------------------------------+---------------------------------------------+
                                           |                                             |                                             |
                                           v                                             v                                             v
                       +---------------------------------------+     +---------------------------------------+     +---------------------------------------+
                       |          Go Internal Core             |     |       On-Demand Python Worker         |     |        Peer Mesh Bridge (:8765)       |
                       | - Inbound/Outbound DB                 |     | - Folder Organization                 |     | - Workstation <-> Mobile Termux       |
                       | - Code Surgery (Slice, Patch, Map)    |     | - Timestamped Compression Backups     |     | - HMAC Bearer Auth                    |
                       | - Exact Token Ledger Tracking         |     | - Chrome DevTools Protocol (:9222)    |     | - 30s Outbound Sync Loop              |
                       +---------------------------------------+     +---------------------------------------+     +---------------------------------------+
```

---

## ✨ Key Features

### 1. Deterministic Zero-Token SOP Gate (< 5ms)
- Resolves system health audits, battery status checks, skill discovery, and recipe synchronization in **< 5ms** using **0 LLM tokens**.
- Compiles regex slot-fillers and maps pronouns ("it", "this") back to a 42-token session entity frame in `brain.db`.

### 2. Sub-Millisecond FTS5 File Hunter (BM25)
- **Incremental Indexer:** Scans local directories, skipping noise folders (`.git`, `node_modules`, `dist`, `AppData`), indexing first-400-char snippets.
- **2-Tier Search:** Tier 1 queries SQLite FTS5 with BM25 ranking (10x filename, 5x path) in < 5ms. Tier 2 triggers query synonym expansion via micro-prompt only if Tier 1 yields zero hits.

### 3. Precision Code Surgery & Safe Patching
- **RepoMap (`pihux repomap`):** Generates an ultra-compact ~120-token repository signature map (`func`, `type`, `class`, `def`).
- **Line-Slice Reader (`pihux slice`):** Streams exact line windows without loading entire files into memory.
- **Unique Diff Patcher (`pihux patch`):** Validates unique match (`strings.Count == 1`), executes automated post-patch syntax checks (`gofmt -e`, `python -m py_compile`, `json.Valid`), and rolls back atomically on error.

### 4. Security Path Jail & 3-Tier Risk Gate
- **Path Jail:** Strictly constrains all filesystem operations inside `~/.pihux/workspace` (blocking path traversal attacks).
- **3-Tier Gate:** Tier 1 is auto-approved; Tier 2 is receipted; Tier 3 (destructive/shell actions) mandates interactive CLI confirmation (`Approve? (y/N)`).
- **Tamper-Evident Receipts:** Generates cryptographic HMAC-SHA256 tool receipts in `outbound.db`.

### 5. Local Sub-1B Brain & Reserve Gemini Guard
- **Local-First Default:** Routes non-deterministic reasoning to local `smollm2:360m` over Ollama (`keep_alive: "30s"`, `temperature: 0.1`).
- **Reserve API Guard:** Preserves `GEMINI_API_KEY` strictly in reserve, invoking remote LLMs only upon explicit request (`use gemini:`) or complex multi-step patch escalation.
- **Exact Token Ledger:** Logs exact prompt, candidate, and total token usage metadata in `brain.db:token_ledger`.

### 6. Bidirectional LAN Peer Bridge (:8765)
- Automatic candidate discovery over the local subnet (e.g. Workstation <-> Android Mobile).
- Authenticated via secure Bearer token with constant-time comparison.
- Periodic 30-second background sync loop flushes queued offline outbound tasks.

---

## 🚀 Quick Start & Setup

### Prerequisites
- **Go 1.22+**: `go version`
- **Python 3.10+**: `python --version` (Standard library only; no extra pip packages required!)
- **Ollama**: [ollama.com](https://ollama.com) with `smollm2:360m` pulled (`ollama pull smollm2:360m`).

### 1. Installation & Build

```bash
# Clone the repository
git clone https://github.com/prashantkumar564t-sudo/PihuX.git
cd PihuX

# Copy environment template
cp .env.example ~/.pihux/.env
```

#### On Windows:
```powershell
# Build Windows amd64 binary (dist/pihux.exe)
.\build.ps1 -Target windows

# (Optional) Register silent background auto-startup task
powershell -ExecutionPolicy Bypass -File scripts\install_windows_autostart.ps1
```

#### On Android Termux:
```bash
# Build Termux arm64 bundle from source or transfer dist/pihux-mobile-offline.zip
bash build.sh

# Unpack on device and run setup
bash setup_termux.sh
```

---

## 💻 CLI Command Reference

| Command | Syntax | Description |
| :--- | :--- | :--- |
| **Doctor** | `pihux doctor` | Concurrent 5-point system diagnostic in < 500ms |
| **Run** | `pihux run "<task>"` | Execute single autonomous task (SOP / Ollama / Gemini) |
| **Chat** | `pihux chat` | Interactive terminal REPL with context history |
| **Index** | `pihux index <dir1> [dir2..]` | Incrementally index directory files into SQLite FTS5 |
| **Find** | `pihux find "<query>"` | 2-Tier sub-ms file hunter (BM25 + Gemini expansion) |
| **Repomap** | `pihux repomap [path]` | Generate ultra-compact ~120-token repository symbol map |
| **Slice** | `pihux slice <file> <start> <end>` | Stream line-bounded slice without whole-file memory load |
| **Patch** | `pihux patch <file> <find> <replace>` | Unique search-replace with syntax check & auto-rollback |
| **Stream Search** | `pihux stream-search <file> <regex>` | Memory-bounded (<15MB RAM) stream search in large logs |
| **Tokens** | `pihux tokens` (or `stats`) | Display token ledger, savings ratio & 7-day breakdown |
| **Peer Status** | `pihux peer status` | Display mesh telemetry, node reachability & round-trip latency |
| **Peer Ask** | `pihux peer ask "<query>"` | Proxy query over authenticated bridge to active peer node |
| **Peer Sync** | `pihux peer sync` | Flush and synchronize pending offline outbound items |
| **Serve** | `pihux serve --port 8765` | Start CORS-enabled JSON-RPC 2.0 HTTP server & SSE stream |

---

## 🗺️ Future Roadmap

- [ ] **Real-Time `fsnotify` File Watchdog:** Native background filesystem listener for instant incremental FTS5 indexing without manual scans.
- [ ] **Automated Knowledge Ingestion Worker:** On-demand indexing and chunking for `.pdf`, `.docx`, and `.xlsx` documents.
- [ ] **Quantitative & Derivatives Replay Engine:** Deterministic backtesting and trade log cross-verification routines.
- [ ] **Minimal Web Telemetry UI:** Clean, lightweight browser Kanban and live telemetry stream over SSE (`:8765/stream`).

---

## 📄 License

This project is licensed under the [MIT License](LICENSE).
