# PihuX v1.1 -- Comprehensive User & Operator Manual
**Hybrid Local Sub-1B Agent (Windows 11 Laptop + Android Termux + Mobile_AI_Bridge)**

---

## 1. System Architecture & Overview

PihuX is an ultra-fast, hybrid autonomous orchestration agent designed for sub-15ms cold boot execution on low-resource hardware. It combines:
- **Go 1.24 Core (CGO-Free):** Micro-second CLI, deterministic SOP pattern matcher, SQLite WAL/FTS5 engine, and peer HTTP/SSE mesh.
- **On-Demand Python RPC Worker (`worker/worker.py`):** Spawns instantaneously for complex tasks, executes, and exits to keep idle RAM under 10MB.
- **Local Ollama Brain (`smollm2:360m`):** Runs 100% offline on CPU at `http://127.0.0.1:11434` with zero external token cost.
- **Mobile AI Bridge (`D:\00_WORKSPACE\...\Mobile_AI_Bridge`):** Controls connected Android 15 phone (OPPO A3 Pro 5G) via wireless ADB, UIAutomator2, and rapid contact indexing.
- **Reserve Gemini API:** Kept strictly in reserve, invoked only on explicit escalation (`--brain gemini` or `use gemini:`).

---

## 2. Quick Start & Execution Modes

You have three primary ways to interact with PihuX on your Windows 11 Laptop:

### Mode A: Interactive REPL Chat (`pihux-chat`)
Ideal for multi-turn conversations, follow-up questions, and contextual entity memory (pronoun resolution).
```powershell
pihux-chat
```
*Or directly via binary:*
```powershell
pihux chat
```
**REPL Commands:**
- Type any query naturally (e.g. `check phone status`, `organize my downloads`).
- Type `tokens` to view today's token consumption and ledger summary.
- Type `exit` or `quit` to leave the session.

---

### Mode B: Headless Single-Query CLI (`pihux ask` / `pihux run`)
Ideal for quick commands, background automation, and terminal one-liners.
```powershell
# Using the first-class alias:
pihux ask "check phone status"
pihux ask "send a dry-run whatsapp message to Manoj Bhaiya saying hello"

# Or using run:
pihux run "organize downloads"
```

---

### Mode C: Direct PowerShell Bridge Shortcuts (`mob-*`)
Your PowerShell profile provides direct high-speed shortcuts bypassing the agent router entirely:
| PowerShell Command | Description | Speed |
| :--- | :--- | :--- |
| `mob-status` | Inspect device connection, battery level, temperature & screen state | ~400ms |
| `mob-connect` | Fast wireless connect with subnet ARP & mDNS auto-recovery | ~200ms |
| `mob-unlock` | Wake up display and dismiss keyguard | ~300ms |
| `mob-lock` | Lock display into standby (`KEYCODE_SLEEP`) | ~150ms |
| `mob-open <app>` | Launch shortcut (`wa`, `settings`, `yt`, `calc`) or package | ~350ms |
| `mob-swipe <up\|down\|left\|right>` | Instant 120ms directional swipe gesture | ~120ms |
| `mob-home` | Navigate directly to Android home launcher screen | ~100ms |
| `mob-wa "<name>" "<text>"` | Direct WhatsApp message dispatch | ~350ms |
| `mob-file "<name>" "<path>"` | Send file/document to WhatsApp recipient | ~450ms |
| `mob-dial "<name>"` | 10ms indexed SQLite contact search and dial | ~10ms |
| `mob-sync` | Full Android contacts extraction into `contacts_master.db` | ~1.5s |

---

## 3. Tier 1: Zero-Token SOP Phrases (<15ms, 0 Tokens)

These queries are intercepted by the deterministic SOP Gate in `internal/sop/sop.go`. They execute **immediately without waking up Ollama or consuming tokens**:

| Trigger Phrase (Case-Insensitive) | Action Executed | Tokens | Target / Script |
| :--- | :--- | :---: | :--- |
| `check phone status`<br>`phone status`<br>`mobile status`<br>`device status` | Inspects ADB connection, model, battery, screen state | **0** | `fast_ctrl.py info` |
| `unlock phone`<br>`unlock mobile`<br>`wake phone` | Wakes screen and clears lock screen | **0** | `wa_ui_driver.py --unlock` |
| `lock phone`<br>`lock mobile`<br>`sleep phone` | Puts mobile screen to sleep | **0** | `wa_ui_driver.py --lock` |
| `sync contacts`<br>`sync phone contacts` | Pulls phone address book into SQLite cache | **0** | `sync_contacts.py` |
| `system health`<br>`diagnostics`<br>`health check` | Shows PihuX Go runtime, goroutines, OS & uptime | **0** | Internal runtime check |
| `check battery`<br>`battery status` | Checks laptop power level and charging state | **0** | Windows battery query |
| `list skills`<br>`available skills` | Displays registered automation capabilities | **0** | Internal catalog |
| `sync github recipes` | Updates recipe templates in `brain.db` | **0** | Manifest downloader |

**Example Execution:**
```powershell
pihux ask "check phone status"
```
*Output:*
```json
{
  "sop_name": "mobile_status",
  "handled": true,
  "zero_tokens": true,
  "summary": "[OK] Connected in 478.0ms | Model: CPH2665 | SDK: 35 | ScreenOn: False"
}
[Route: sop | Tokens: In=0 Out=0 Total=0 | <15ms Cold Boot | 1130ms]
```

---

## 4. Tier 2: Ollama Natural Language & Heuristic Actions

When a query is not an exact SOP phrase, PihuX routes it through local `smollm2:360m` (or rule heuristics) to extract parameters into structured JSON.

### WhatsApp Message Dispatch
```powershell
# Safe Dry-Run (Resolves contact & generates preview without sending):
pihux ask "send a dry-run whatsapp message to Manoj Bhaiya saying hello"

# Live Message Dispatch:
pihux ask "send whatsapp message to Manoj Bhaiya saying I have reached office"
pihux ask "whatsapp Papa saying please call me when free"
```

### WhatsApp Document / File Delivery
```powershell
# Delivers PDF/Doc to WhatsApp contact:
pihux ask "send file D:\00_WORKSPACE\02_AREAS\pihux\HOW_TO_USE_PIHUX.md to Manoj Bhaiya on whatsapp"
```

### Phone Call / Dialer
```powershell
# Safe Dry-Run (Verifies phone number resolution in <10ms):
pihux ask "call Manoj Bhaiya --dry-run"

# Live Call Trigger:
pihux ask "dial Manoj Bhaiya"
pihux ask "call +917307450265"
```

### Android Screen Gestures & App Launches
```powershell
pihux ask "open app youtube"
pihux ask "launch app settings"
pihux ask "swipe up on phone"
pihux ask "swipe down on mobile screen"
```

### PC Automation Tasks (Python RPC Worker)
```powershell
# Clean and organize Downloads folder into categorized directories:
pihux ask "organize my downloads folder"

# Create a timestamped compressed backup of current workspace:
pihux ask "backup current workspace into tar.gz"

# Inspect Chrome DevTools Protocol status on localhost:9222:
pihux ask "check chrome cdp status on 127.0.0.1:9222"

# Dispatch NotebookLM automated research pipeline:
pihux ask "notebooklm automate dispatch video overview"
```

---

## 5. Safety, Dry-Run Rules & Security Risk Gates

PihuX includes a 3-tier cryptographic security gate (`internal/security/guard.go`):

### 1. The Dry-Run Safety Guard
Whenever the phrase `"dry-run"` or `"dry run"` or flag `--dry-run` is present in your query:
- The router automatically overrides parameters with `dry_run: true`.
- Contact names are fuzzy-matched against `contacts_master.db` to show the exact phone number and latency.
- **Zero actual WhatsApp messages or telephone calls are placed.**

### 2. Risk Classification
- **Tier 1 (Safe):** Read-only checks (`mobile_status`, `system_health`, `sync_contacts`, `inspect`). Always auto-approved.
- **Tier 2 (Controlled):** Structured actions (`whatsapp_send`, `mobile_dial`, `folder_organizer`, `auto_backup`). Path operations are jailed inside `~/.pihux/workspace/`.
- **Tier 3 (Dangerous):** Destructive file deletions, shell executions (`delete`, `rm`, `eval`). In interactive mode, prompts with `Approve? (y/N)`. In headless mode, requires explicit `approved=true`.

Every executed action is hashed with HMAC-SHA256 and audited in `~/.pihux/data/dispatch_audit.db`.

---

## 6. PC-to-Phone Peer Mesh (`:8765`)

PihuX features a built-in peer-to-peer bridge connecting your Windows Laptop and Android Termux over your local Wi-Fi network:

```
[Windows 11 Laptop]  <--- Bearer Token HTTP/SSE (:8765) --->  [Android Phone Termux]
10.234.123.x (Port 8765)                                     10.234.123.210 (Port 8765)
```

### Peer Commands
```powershell
# Check connectivity, battery, and round-trip latency to the phone node:
pihux peer status

# Ask a question or execute a task directly on the mobile node:
pihux peer ask "check phone status"

# Sync offline queued outbound requests between laptop and phone:
pihux peer sync

# Start the PihuX peer HTTP/SSE server on your laptop:
pihux serve --port 8765
```

---

## 7. Sub-Millisecond FTS5 File Hunter & Coding Agent

PihuX includes an integrated SQLite FTS5 file search engine and code surgery toolkit:

```powershell
# Index project or system directories into brain.db:
pihux index D:\00_WORKSPACE\02_AREAS\pihux C:\Users\ASUS\Documents

# Search files instantly (<5ms BM25 ranking):
pihux find "router"
pihux find "docker"

# Stream line-bounded file slice without loading entire file into RAM:
pihux slice internal/router/router.go 1 50

# Generate ultra-compact (~120-token) symbol repository map:
pihux repomap .

# Stream-search 100MB+ logs/CSVs with <15MB RAM:
pihux stream-search access.log "404"

# Safe search-and-replace patch with syntax verification & rollback:
pihux patch main.go "old_string" "new_string"
```

---

## 8. Prompting Best Practices for `smollm2:360m`

`smollm2:360m` is a lightweight, ultra-fast 360-million parameter local model running on CPU. To get the highest accuracy:

| Best Practice | Recommended Query | Avoid |
| :--- | :--- | :--- |
| **Be explicit with action verbs** | `whatsapp Manoj Bhaiya saying hello` | `can you maybe tell manoj about the thing` |
| **Use clear recipient markers** | `to <Name> saying <Message>` | `ping that guy saying hey` |
| **Use exact file paths** | `send file D:\doc.pdf to Manoj` | `send the document from earlier` |
| **Include dry-run flag for tests** | `call Manoj Bhaiya --dry-run` | `try to call someone if possible` |

### Escalating to Reserve Gemini
When you need deep multi-step coding, large architecture planning, or complex reasoning:
```powershell
pihux ask "use gemini: write a complete microservice architecture for peer mesh"
pihux ask "--brain gemini refactor internal/router/router.go to support gRPC"
```

---

## 9. Troubleshooting & System Diagnostics

### 1. Run Complete Diagnostics
```powershell
pihux doctor
```
Checks SQLite WAL mode, FTS5 extensions, Python RPC worker, local Ollama connectivity, and peer node responsiveness.

### 2. Inspect Exact Token Usage & Savings
```powershell
pihux tokens
# Or:
pihux stats
```
Displays:
- Today's token count and cost savings ratio vs. cloud LLMs.
- 7-day token ledger table from `brain.db`.

### 3. Wi-Fi IP Change Recovery
If your phone's IP address changes on the router:
```powershell
mob-connect
```
`mob-connect` automatically runs an ARP subnet scan for your phone's known MAC addresses (`06-c5-5c-d9-83-1c` / `08-dd-03-8e-f8-1d`) and mDNS services, updating the IP cache automatically.

### 4. Inspecting Termux Sessions on Phone
To check if the phone node is running, connect via Termux SSH:
```bash
ssh u0_a757@10.234.123.210 -p 8022
tmux ls
```
- `pihux_peer`: Runs `./pihux serve --port 8765`
- `atx_agent`: Runs `uiautomator2` background daemon

---

## 10. Cheat Sheet: Most Used Commands

```powershell
# 1. Interactive terminal chat
pihux-chat

# 2. Check mobile health (0 tokens)
pihux ask "check phone status"

# 3. Dry-run WhatsApp message
pihux ask "send a dry-run whatsapp message to Manoj Bhaiya saying hello"

# 4. Dry-run phone call
pihux ask "call Manoj Bhaiya --dry-run"

# 5. Unlock / Lock phone display
pihux ask "unlock phone"
pihux ask "lock phone"

# 6. Check peer mesh connection
pihux peer status

# 7. Check token consumption & savings
pihux tokens

# 8. View this manual in terminal
pihux-guide
```
