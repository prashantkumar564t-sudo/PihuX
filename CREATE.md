# PihuX v1.1 Production Hardened: Architecture, Operations & Upgrade Guide

> **PihuX** is an ultra-low latency, resource-efficient hybrid autonomous agent engineered with a **CGO-Free Pure Go Orchestration Core**, **On-Demand Python RPC 2.0 Subprocess Worker**, **Dual-SQLite WAL/FTS5/BM25 Persistence**, and a **Dual-Brain Hybrid Routing Engine** (Local Sub-1B Ollama + Strict Reserve Gemini API).
>
> Designed for seamless operation across desktop workstations (Windows 11) and resource-constrained edge devices (Android Termux) with a sub-15ms cold start, idle memory footprint < 10 MB, deterministic zero-token SOP execution, and authenticated sub-50ms peer mesh communication.

---

## Table of Contents
1. [Core Design Philosophy](#1-core-design-philosophy)
2. [High-Level Architecture & Request Flow](#2-high-level-architecture--request-flow)
3. [Deep-Dive Component Architecture](#3-deep-dive-component-architecture)
   - [A. Unified CLI & Android Normalizer (`cmd/pihux/main.go`)](#a-unified-cli--android-normalizer-cmdpihuxmaingo)
   - [B. Dual-SQLite & Memory-Mapped Persistence (`internal/db/`)](#b-dual-sqlite--memory-mapped-persistence-internaldb)
   - [C. Deterministic Zero-Token SOP Gate (`internal/sop/`)](#c-deterministic-zero-token-sop-gate-internalsop)
   - [D. Dual-Brain Hybrid Router & Token Ledger (`internal/router/`)](#d-dual-brain-hybrid-router--token-ledger-internalrouter)
   - [E. On-Demand Python RPC 2.0 Worker (`internal/rpc/` & `worker/`)](#e-on-demand-python-rpc-20-worker-internalrpc--worker)
   - [F. Security Path Jail & 3-Tier Risk Gate (`internal/security/`)](#f-security-path-jail--3-tier-risk-gate-internalsecurity)
   - [G. Sub-Millisecond FTS5 File Hunter (`internal/indexer/`)](#g-sub-millisecond-fts5-file-hunter-internalindexer)
   - [H. Code Surgery, Line-Slice & Safe Patcher (`internal/coder/`)](#h-code-surgery-line-slice--safe-patcher-internalcoder)
   - [I. Peer Bridge & Mesh Auto-Discovery (`internal/bridge/`)](#i-peer-bridge--mesh-auto-discovery-internalbridge)
   - [J. Diagnostic Health Suite (`internal/doctor/`)](#j-diagnostic-health-suite-internaldoctor)
4. [Installation & Operational Guide](#4-installation--operational-guide)
   - [Environment Configuration (`.env`)](#environment-configuration-env)
   - [Windows 11 Setup & Silent Auto-Startup](#windows-11-setup--silent-auto-startup)
   - [Android Termux Setup & 100% Offline Mode](#android-termux-setup--100-offline-mode)
   - [CLI Commands Reference & Examples](#cli-commands-reference--examples)
5. [Future Upgrade & Maintenance Guide](#5-future-upgrade--maintenance-guide)
   - [Adding New SOPs and Recipes](#adding-new-sops-and-recipes)
   - [Tuning Local Sub-1B Models & Prompts](#tuning-local-sub-1b-models--prompts)
   - [Expanding the Peer Bridge & Mesh Synchronization](#expanding-the-peer-bridge--mesh-synchronization)
   - [Account-Switch Safety & Secret Rotation](#account-switch-safety--secret-rotation)

---

## 1. Core Design Philosophy

Traditional agentic frameworks suffer from heavy memory bloat (500MB–2GB RAM), fragile Python dependency trees, slow startup times (3–10 seconds), and excessive API consumption for routine deterministic tasks. PihuX solves this through four core tenets:

1. **Sub-15ms Cold Boot & Lazy DB Initialization:**
   The Go core boots in sub-15ms. SQLite handles, PRAGMAs, and FTS5 tables are initialized lazily on the first query requiring persistence. Routine commands run without waiting for background thread warmups.
2. **Zero-Token Determinism (SOP + BM25):**
   Deterministic tasks (system audits, battery queries, skills discovery, local file lookups) bypass large language models completely. Over 85%–90% of routine queries resolve with **0 LLM tokens** in under 5ms.
3. **Subprocess Isolation (< 10 MB Idle Footprint):**
   Heavy automation tasks (directory sorting, backup compression, Chrome DevTools Protocol automation) execute inside an on-demand standard-library Python worker that spawns only when requested and cleanly terminates, keeping idle orchestrator memory under 10 MB.
4. **Local Sub-1B Primary Brain with Strict Gemini Reserve Guard:**
   Non-deterministic routing and reasoning execute locally via an ultra-compact Sub-1B model (`smollm2:360m`) running on Ollama with keep-alive caching. Remote LLMs (`GEMINI_API_KEY`) remain in strict reserve, invoked only on explicit user command (`use gemini:`) or when multi-file code surgery escalates.
5. **Bidirectional Peer Mesh Bridge:**
   Laptop and mobile phone operate as peer nodes over the local Wi-Fi subnet. Each node can discover the other, query telemetry, proxy requests, and synchronize offline queued escalation records with sub-50ms round-trip latency.

---

## 2. High-Level Architecture & Request Flow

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
                       | - Inbound/Outbound DB                 |     | - Folder Organization                 |     | - Windows Laptop <-> Mobile Termux    |
                       | - Code Surgery (Slice, Patch, Map)    |     | - Timestamped Compression Backups     |     | - HMAC Bearer Auth                    |
                       | - Exact Token Ledger Tracking         |     | - Chrome DevTools Protocol (:9222)    |     | - 30s Outbound Sync Loop              |
                       +---------------------------------------+     +---------------------------------------+     +---------------------------------------+
```

---

## 3. Deep-Dive Component Architecture

### A. Unified CLI & Android Normalizer (`cmd/pihux/main.go`)
- **Single Static Binary:** Compiles into a single binary (`dist/pihux.exe` on Windows, `dist/pihux-termux-arm64` on Android Termux).
- **Android Bionic Linker Normalization:** Android Termux's `/system/bin/linker64` occasionally passes the absolute binary path as `argv[1]`. `main.go` detects duplicate base paths and shifts `os.Args` automatically:
  ```go
  if len(os.Args) >= 2 {
      base0 := filepath.Base(os.Args[0])
      base1 := filepath.Base(os.Args[1])
      if base0 == base1 && (os.Args[0] != os.Args[1] || len(os.Args) > 2) {
          os.Args = append([]string{os.Args[0]}, os.Args[2:]...)
      }
  }
  ```
- **Execution Modes:** `chat` (interactive terminal REPL), `run` (headless command), `find` (FTS5 file search), `index` (incremental scanner), `slice` (line window reader), `repomap` (repo signature extractor), `patch` (search-replace with auto-rollback), `doctor` (health diagnostics), `tokens` (ledger table), `peer` (mesh commands), and `serve` (HTTP server).
- **CORS JSON-RPC 2.0 Server:** Hosts endpoints `/rpc`, `/stream`, `/health`, `/api/peer/status`, `/api/peer/ask`, and `/api/peer/sync`.

### B. Dual-SQLite & Memory-Mapped Persistence (`internal/db/`)
Uses `modernc.org/sqlite` without requiring CGO or native GCC toolchains.
- **Sub-ms PRAGMA Tuning:**
  ```sql
  PRAGMA journal_mode = WAL;
  PRAGMA synchronous = NORMAL;
  PRAGMA busy_timeout = 5000;
  PRAGMA temp_store = MEMORY;
  PRAGMA mmap_size = 268435456; -- 256MB memory map
  ```
- **Database Partitioning:**
  1. `inbound.db`: Incoming tasks with SHA-256 idempotency key (`idempotency_key`), `lease_holder`, `lease_expires_at` (epoch ms), and `retry_count`.
     - `ReclaimZombieTasks(maxRetries=3)`: Automatically resets expired `processing` tasks to `pending` or marks dead ones `failed_dead`.
     - `RenewTaskLease(taskID, holder, ttl)`: Heartbeat lease renewal for long-running workflows.
  2. `outbound.db`: Output queue and cryptographic `tool_receipts` table.
  3. `brain.db`: Stores:
     - `recipes`: Automation recipes with 3-strike quarantine (`quarantined`, `failure_count`). Quarantined recipes are cleanly removed from `recipes_fts`.
     - `recipes_fts`: SQLite FTS5 table with BM25 ranking.
     - `session_state`: Atomic single-row entity frame (target, action, path, parameters) for pronoun and context resolution.
     - `token_ledger`: Exact token telemetry records (`id`, `date_ist`, `timestamp`, `mode`, `model`, `query_preview`, `prompt_tokens`, `output_tokens`, `total_tokens`, `latency_ms`).
     - `file_index` & `file_index_fts`: File hunter metadata with prefix indexing.

### C. Deterministic Zero-Token SOP Gate (`internal/sop/`)
- Intercepts predefined administrative routines in **< 5ms** without calling LLMs:
  - `system_health`: Real-time CPU, RAM allocations, goroutines, DB integrity.
  - `check_battery`: Android Termux `termux-battery-status` or Windows CIM battery level.
  - `list_skills`: Lists all active SOP gates and registered brain recipes.
  - `sync_github_recipes`: Pulls and re-indexes remote recipe definitions.
- **Regex Slot-Filling & Pronoun Resolution:**
  Extracts entities (`target`, `action`, `file`, `destination`) using compiled regular expressions. If pronouns ("it", "this", "that") are encountered, resolves them against the last known target stored in `brain.db:session_state`.

### D. Dual-Brain Hybrid Router & Token Ledger (`internal/router/`)
- **`PIHUX_BRAIN_MODE=ollama_first` (Default):**
  Directs non-deterministic queries to local `smollm2:360m` over `http://127.0.0.1:11434`.
  - Configured with `keep_alive: "30s"` (keeps weights in RAM for rapid successive turns).
  - Constrained with `num_predict: 80` and `temperature: 0.1` for deterministic JSON / action responses.
- **Reserve Gemini Guard:**
  `GEMINI_API_KEY` is preserved strictly in reserve. The Gemini 1.5 Flash endpoint is activated **only** when:
  1. The query includes explicit keywords: `--brain gemini`, `use gemini:`, `gemini:`, `escalate to gemini`.
  2. A multi-step coding surgery task fails local synthesis and triggers escalation.
- **Fail-Fast Circuit Breaker:**
  Tracks consecutive network/LLM errors. Upon 3 consecutive failures, the circuit breaker opens for 30 seconds, instantly failing fast to local heuristic execution without hanging user interaction.
- **Exact Token Accounting:**
  Parses official `usageMetadata` (`promptTokenCount`, `candidatesTokenCount`, `totalTokenCount`) from REST API responses and records them in `token_ledger`. Zero-token SOP and FTS5 hits log explicitly as `0` tokens.

### E. On-Demand Python RPC 2.0 Worker (`internal/rpc/` & `worker/worker.py`)
- **Zero-Dependency Standard Library:** Built exclusively with standard library modules (`json`, `sys`, `urllib.request`, `shutil`, `gzip`, `pathlib`).
- **Handlers:**
  - `folder_organizer`: Categorizes files safely into Documents, Images, Audio, Video, Archives, Code, and Others without overwrite risks.
  - `auto_backup`: Produces timestamped `.tar.gz` or `.zip` archives.
  - `github_manifest_sync`: Synchronizes automation recipe definitions.
  - `browser_cdp`: Interacts with Chrome DevTools Protocol on port 9222.
- **On-Demand Lifecycle:** Spawned via `exec.Command` with input/output over `stdin`/`stdout`. Upon completion, the process terminates immediately, reclaiming all RAM.

### F. Security Path Jail & 3-Tier Risk Gate (`internal/security/`)
- **Workspace Path Jail (`ValidateSafePath`):**
  Uses `filepath.Clean` and `filepath.Rel` to ensure every file read, write, or delete remains strictly confined inside `~/.pihux/workspace/` (or the explicit project root). Path traversal attempts (`../../Windows/System32` or `/etc/passwd`) are rejected with an immediate error.
- **3-Tier Risk Classification:**
  - **Tier 1 (Safe):** Read-only lookups, diagnostics, battery status, file indexing. (Auto-approved).
  - **Tier 2 (Moderate):** Safe file writes inside workspace, creating archives. (Logged to outbound receipt ledger).
  - **Tier 3 (Dangerous):** Deletions, shell execution, external script runs. (Requires explicit interactive CLI confirmation: `Approve? (y/N)`).
- **Cryptographic Tool Receipts:**
  Every Tier 2 and Tier 3 execution generates a tamper-evident receipt in `outbound.db:tool_receipts` with an HMAC-SHA256 signature calculated over `task_id + action + target + params_hash`.

### G. Sub-Millisecond FTS5 File Hunter (`internal/indexer/`)
- **Incremental Indexer (`pihux index <dirs>`):**
  Scans local directories, skipping noisy folders (`.git`, `node_modules`, `__pycache__`, `.venv`, `dist`, `AppData`). Inspects `mod_time` and only indexes modified or new files. Extracts first 400 characters of readable text/code files as searchable snippets.
- **2-Tier Search (`pihux find "<query>"`):**
  - **Tier 1 (0 Tokens, < 5ms):** Queries `file_index_fts` using BM25 ranking (`filename` 10x weight, `path` 5x weight, `snippet` 1x weight) + recency boost.
  - **Tier 2 (< 90 Tokens Gemini Expansion):** Triggers only if Tier 1 yields 0 results. Generates 2–4 search synonyms via micro-prompt and re-queries FTS5.

### H. Code Surgery, Line-Slice & Safe Patcher (`internal/coder/`)
- **RepoMap (`pihux repomap [dir]`):**
  Scans indexed `.go`, `.py`, `.js`, `.ts` files and extracts top-level signatures (`func `, `type `, `class `, `def `) with line numbers into a compact ~120-token repository map.
- **Line-Slice Reader (`pihux slice <file> <start> <end>`):**
  Streams only the requested line window (e.g. lines 40–85) via `bufio.Scanner` without loading huge files into RAM.
- **Unique Search-Replace Patch with Auto-Rollback (`pihux patch <file> <search> <repl>`):**
  1. Verifies `strings.Count(content, searchBlock) == 1`. If 0 or >1 matches are found, aborts cleanly.
  2. Applies replacement and writes to disk.
  3. Automatically validates syntax:
     - `.go` -> `gofmt -e`
     - `.py` -> `python -m py_compile`
     - `.json` -> `json.Valid`
  4. If validation fails, atomically restores the original content and reports the exact syntax error line.
- **Stream Search (`pihux stream-search <file> <regex>`):**
  Scans multi-gigabyte log or CSV files in fixed chunks, strictly bounding process RAM to `< 15 MB`.

### I. Peer Bridge & Mesh Auto-Discovery (`internal/bridge/`)
- **Mesh Topology:**
  Allows independent PihuX instances (e.g., Windows Laptop `192.168.1.10` and Android Phone `192.168.1.50`) to communicate over the local Wi-Fi subnet.
- **Authentication:**
  Enforces HTTP Bearer Token authentication via `PIHUX_BEARER_TOKEN` with constant-time HMAC comparison.
- **Endpoints:**
  - `GET /api/peer/status`: Returns node ID, OS, architecture, brain mode, Ollama model, and outbound queue depth.
  - `POST /api/peer/ask`: Receives a remote query, executes it locally, and returns the response.
  - `POST /api/peer/sync`: Ingests offline escalation items into the local queue.
- **Background Sync Loop:**
  Every 30 seconds, automatically probes candidate peer addresses, discovers active nodes, and synchronizes any pending outbound escalation tasks.

### J. Diagnostic Health Suite (`internal/doctor/`)
- Runs 5 concurrent diagnostic checks in **< 500ms**:
  1. **Go Environment:** Version, architecture, CPU count.
  2. **LLM Endpoints:** Local Ollama status (`http://127.0.0.1:11434`), Gemini API key presence, Colab tunnel reachability.
  3. **SQLite Integrity:** Runs `PRAGMA integrity_check` on `inbound.db`, `outbound.db`, and `brain.db`.
  4. **Chrome CDP:** Verifies Chrome DevTools Protocol availability on port 9222.
  5. **Python RPC Worker:** Spawns worker subprocess, executes a ping-pong handshake, verifies response, and measures process lifecycle latency.

---

## 4. Installation & Operational Guide

### Environment Configuration (`.env`)

PihuX reads configuration from `.env` in the current working directory, followed by `~/.pihux/.env`.

Create `~/.pihux/.env` with the following template:

```bash
# ------------------------------------------------------------------------------
# PihuX Configuration Template
# Store this file at ~/.pihux/.env (NEVER commit real credentials to Git!)
# ------------------------------------------------------------------------------

# Brain Mode: "ollama_first" (recommended) or "gemini"
PIHUX_BRAIN_MODE=ollama_first

# Local Sub-1B Ollama Configuration
OLLAMA_URL=http://127.0.0.1:11434
OLLAMA_MODEL=smollm2:360m

# Reserve Gemini API Key (Preserved in reserve for explicit escalations)
GEMINI_API_KEY=YOUR_GEMINI_API_KEY

# Peer Bridge Mesh Network
PIHUX_BEARER_TOKEN=YOUR_RANDOM_SECURE_BEARER_TOKEN
PEER_NODE_URL=http://192.168.1.50:8765

# Optional Colab Tunnel Endpoint
# COLAB_TUNNEL_URL=https://your-colab-tunnel.ngrok-free.app/v1
```

---

### Windows 11 Setup & Silent Auto-Startup

#### 1. Prerequisites
- **Go 1.22+**: Installed and available in PATH (or `C:\Program Files\Go\bin`).
- **Python 3.10+**: Available in PATH.
- **Ollama for Windows**: Installed via `winget install --id Ollama.Ollama -e`.

#### 2. Model Preparation
Pull the official Sub-1B model:
```powershell
ollama pull smollm2:360m
```

#### 3. Compile Binary
```powershell
.\build.ps1 -Target windows
```
Binary is created at `dist\pihux.exe`.

#### 4. Register Silent Auto-Startup Daemon
Run the installation script to register a Windows Scheduled Task (`PihuX_Background_Daemon`):
```powershell
powershell -ExecutionPolicy Bypass -File scripts\install_windows_autostart.ps1
```
This registers a logon task that:
- Runs `dist\pihux.exe serve --port 8765` in a hidden background window.
- Automatically ensures `ollama.exe serve` is active.
- Restarts on failure up to 3 times.
- Listens on port 8765 for JSON-RPC and peer bridge requests.

---

### Android Termux Setup & 100% Offline Mode

PihuX runs fully offline on Android without requiring any remote cloud API keys.

#### 1. Prerequisites inside Termux
```bash
pkg update && pkg install -y git golang python termux-api termux-elf-cleaner tmux curl
```

#### 2. Install & Start Ollama on Termux
```bash
pkg install -y ollama
ollama serve &
sleep 3
ollama pull smollm2:360m
```

#### 3. Deploy Offline Mobile Bundle
From Windows, build and package the bundle:
```powershell
.\build.ps1 -Target termux
```
This produces `dist\pihux-mobile-offline.zip`. Transfer and unpack it in Termux:
```bash
# Inside Termux
mkdir -p ~/pihux && cd ~/pihux
unzip -o pihux-mobile-offline.zip
termux-elf-cleaner --api-level 28 pihux
chmod +x pihux worker/worker.py setup_termux.sh
bash setup_termux.sh
```

#### 4. Run Background Peer Daemon in Tmux
```bash
tmux new-session -d -s pihux_peer "cd ~/pihux && ./pihux serve --port 8765"
```

---

### CLI Commands Reference & Examples

| Command | Description | Example |
| :--- | :--- | :--- |
| `pihux doctor` | Executes full 5-point system health check in < 500ms | `pihux doctor` |
| `pihux run "<query>"` | Executes single autonomous task (routed through SOP / Ollama / Gemini) | `pihux run "check my workspace status"` |
| `pihux chat` | Starts interactive REPL session with history & session context | `pihux chat` |
| `pihux index <dirs>` | Incrementally indexes local folders with SQLite FTS5 | `pihux index C:\Users\<USER>\projects` |
| `pihux find "<query>"` | 2-Tier Sub-ms file hunter (BM25 + Gemini expansion) | `pihux find "router.go"` |
| `pihux repomap [dir]` | Generates ~120-token repository signature map | `pihux repomap internal/router` |
| `pihux slice <file> <start> <end>` | Reads line-bounded window without loading entire file | `pihux slice internal/db/db.go 100 150` |
| `pihux patch <file> <search> <repl>` | Applies unique search-replace diff with auto-rollback | `pihux patch main.go "oldCode" "newCode"` |
| `pihux stream-search <file> <regex>` | Memory-bounded (<15MB RAM) stream search in large files | `pihux stream-search app.log "ERROR.*timeout"` |
| `pihux tokens` (or `stats`) | Displays token consumption ledger, savings ratio & breakdown | `pihux tokens` |
| `pihux peer status` | Displays peer connection, discovery state & round-trip latency | `pihux peer status` |
| `pihux peer ask "<query>"` | Proxies query over authenticated bridge to active peer node | `pihux peer ask "what is 2 + 2?"` |
| `pihux peer sync` | Synchronizes pending offline outbound escalation items | `pihux peer sync` |
| `pihux serve --port 8765` | Starts CORS-enabled JSON-RPC 2.0 server & SSE stream | `pihux serve --port 8765` |

---

## 5. Future Upgrade & Maintenance Guide

### Adding New SOPs and Recipes

#### 1. Adding a Deterministic Zero-Token SOP (`internal/sop/sop.go`)
1. Open `internal/sop/sop.go`.
2. Add a new `SOPSpec` in `NewSOPGate`:
   ```go
   gate.RegisterSOP(SOPSpec{
       ID:          "docker_clean",
       Description: "Prunes dangling Docker containers and images",
       Keywords:    []string{"docker prune", "clean docker", "docker cleanup"},
       Handler: func(ctx context.Context, slots map[string]string) (string, error) {
           // Execute safe deterministic cleanup
           return "Docker cleanup completed with 0 tokens.", nil
       },
   })
   ```
3. Run tests to verify zero-token matching:
   ```powershell
   go test ./internal/sop/...
   ```

#### 2. Adding a Catalog Recipe (`recipes/starter_recipes.json`)
1. Open `recipes/starter_recipes.json` and append a new JSON recipe definition:
   ```json
   {
     "name": "git_sync_push",
     "trigger_keywords": "git sync push repository commit",
     "execution_steps": "1. Run git status\n2. Stage tracked files\n3. Push to upstream origin",
     "metadata": "{\"category\": \"developer\", \"tier\": 2}"
   }
   ```
2. Re-index recipes into `brain.db`:
   ```powershell
   pihux run "sync recipes"
   ```

---

### Tuning Local Sub-1B Models & Prompts

#### 1. Switching to a Different Local Model
To switch from `smollm2:360m` to `qwen2.5:0.5b` or another lightweight model:
1. Pull the model in Ollama:
   ```bash
   ollama pull qwen2.5:0.5b
   ```
2. Update `~/.pihux/.env`:
   ```bash
   OLLAMA_MODEL=qwen2.5:0.5b
   ```
3. Run `pihux doctor` to verify that Ollama acknowledges the new model.

#### 2. Adjusting Inference Hyperparameters (`internal/router/router.go`)
In `internal/router/router.go`, locate `callOllama`:
- `keep_alive`: `"30s"` (Increase to `"5m"` if conducting prolonged interactive chat sessions to avoid cold reloads).
- `num_predict`: `80` (Increase if generating longer multi-step code blocks).
- `temperature`: `0.1` (Keep low for deterministic JSON action routing; increase to `0.7` for creative writing).

---

### Expanding the Peer Bridge & Mesh Synchronization

#### 1. Supporting Multiple Nodes / Subnets
In `internal/bridge/peer.go`, `AutoDiscoverCandidateURLs` probes a list of candidate addresses:
```go
candidates := []string{
    "http://127.0.0.1:8765",
    "http://192.168.1.50:8765", // Mobile Node Example
    "http://192.168.1.10:8765", // Workstation Node Example
}
```
To add more devices (e.g. Home Server, Raspberry Pi):
1. Append the static LAN IP to the candidate list or pass comma-separated URLs in `PEER_NODE_URL`.
2. Configure matching `PIHUX_BEARER_TOKEN` across all nodes.

#### 2. Cloudflare Tunnel WAN Routing
To access your PihuX peer bridge securely outside the local Wi-Fi:
1. Start a Cloudflare Tunnel pointing to port 8765:
   ```bash
   cloudflared tunnel --url http://localhost:8765
   ```
2. Set the resulting tunnel URL on the remote peer:
   ```bash
   PEER_NODE_URL=https://pihux-mesh.your-domain.com
   ```
The built-in Bearer Token authentication ensures unauthorized public web requests are immediately rejected with `401 Unauthorized`.

---

### Account-Switch Safety & Secret Rotation

#### 1. Rotating or Changing `GEMINI_API_KEY`
When switching Google / Gemini accounts:
1. Never put the API key into any tracked file, Git commit, or CLI argument.
2. Edit `~/.pihux/.env` (outside git repository):
   ```bash
   GEMINI_API_KEY=AIzaSyNewAccountSecretKeyHere...
   ```
3. Set the user environment variable in PowerShell:
   ```powershell
   [System.Environment]::SetEnvironmentVariable("GEMINI_API_KEY", "AIzaSyNewAccountSecretKeyHere...", "User")
   $env:GEMINI_API_KEY = "AIzaSyNewAccountSecretKeyHere..."
   ```
4. Verify using `pihux doctor`:
   ```powershell
   pihux doctor
   ```
   Confirm `Gemini API (Key configured)` appears cleanly.

#### 2. Git Hygiene Checklist Before Commits
Before staging any file in Git:
- [x] Run `git status` and verify that `.env`, `*.db`, `dist/`, and logs are untracked.
- [x] Inspect diffs for accidental secrets: `git diff --cached | Select-String "AIza"`
- [x] Ensure `CREATE.md` and documentation contain **only** placeholders (`YOUR_GEMINI_API_KEY`, `YOUR_BEARER_TOKEN`).
- [x] Keep `.gitignore` strictly enforced.
