#!/usr/bin/env python3
"""
PihuX Autonomous Supervisor with 3-Tier Token Funnel.
Monitors D:\\00_WORKSPACE\\GOALS.md and operational health:
- Tier 1: Deterministic check of goals & logs (0 tokens).
- Tier 2: Local Ollama (smollm2:360m) compression of errors (0 cloud tokens).
- Tier 3: High-ROI Escalation to agy.exe with cooldown guard & outbound logging.
"""

import argparse
import json
import os
import re
import sqlite3
import subprocess
import sys
import time
import urllib.error
import urllib.request
from pathlib import Path

# Windows UTF-8 stdout guard
if hasattr(sys.stdout, "reconfigure"):
    sys.stdout.reconfigure(encoding="utf-8", errors="replace")
if hasattr(sys.stderr, "reconfigure"):
    sys.stderr.reconfigure(encoding="utf-8", errors="replace")

DEFAULT_GOALS_PATH = Path(r"D:\00_WORKSPACE\GOALS.md")
DEFAULT_AGY_PATH = Path(os.path.expandvars(r"%LOCALAPPDATA%\agy\bin\agy.exe"))
PIHUX_HOME = Path(os.path.expanduser(r"~/.pihux"))
OUTBOUND_DB = PIHUX_HOME / "data" / "outbound.db"
STATE_FILE = PIHUX_HOME / "supervisor_state.json"
OLLAMA_API = "http://127.0.0.1:11434/api/generate"
MAX_RETRIES = 2
COOLDOWN_SEC = 3600  # 1 hour


def load_state() -> dict:
    """Loads retry count and timestamps from local JSON state file."""
    if STATE_FILE.is_file():
        try:
            return json.loads(STATE_FILE.read_text(encoding="utf-8"))
        except Exception:  # noqa: BLE001
            return {}
    return {}


def save_state(state: dict):
    """Persists supervisor state to disk."""
    try:
        STATE_FILE.parent.mkdir(parents=True, exist_ok=True)
        STATE_FILE.write_text(json.dumps(state, indent=2), encoding="utf-8")
    except Exception as e:  # noqa: BLE001
        print(f"[Supervisor State Warning] Could not save state: {e}", file=sys.stderr)


def log_outbound_receipt(task_id: str, result: str) -> bool:
    """Appends an escalation receipt to PihuX outbound.db."""
    try:
        OUTBOUND_DB.parent.mkdir(parents=True, exist_ok=True)
        conn = sqlite3.connect(str(OUTBOUND_DB))
        conn.execute("PRAGMA journal_mode=WAL;")
        conn.execute(
            """
            CREATE TABLE IF NOT EXISTS outbound_queue (
                id INTEGER PRIMARY KEY AUTOINCREMENT,
                task_id TEXT NOT NULL,
                result TEXT NOT NULL,
                status TEXT DEFAULT 'pending',
                created_at DATETIME DEFAULT CURRENT_TIMESTAMP
            );
        """
        )
        with conn:
            conn.execute(
                "INSERT INTO outbound_queue (task_id, result, status) VALUES (?, ?, 'completed');",
                (task_id, result),
            )
        conn.close()
        return True
    except Exception as e:  # noqa: BLE001
        print(f"[Outbound DB Warning] Could not record receipt: {e}", file=sys.stderr)
        return False


# ==============================================================================
# TIER 1: Deterministic Zero-Token Check
# ==============================================================================
def parse_goals_manifest(goals_path: Path) -> list[dict]:
    """Parses [ACTIVE_GOALS] section from GOALS.md."""
    if not goals_path.is_file():
        return []

    content = goals_path.read_text(encoding="utf-8")
    goals = []

    # Extract [ACTIVE_GOALS]
    m_active = re.search(
        r"##\s*\[ACTIVE_GOALS\](.*?)(?:##\s*\[SYSTEM_WATCHLIST\]|\Z)",
        content,
        re.DOTALL,
    )
    if not m_active:
        return []

    active_section = m_active.group(1)
    # Split by ### headers
    blocks = re.split(r"\n###\s+", active_section)

    for b in blocks:
        b = b.strip()
        if not b:
            continue
        lines = b.splitlines()
        header = lines[0].strip()

        goal_id_m = re.search(r"\*\*Goal ID\*\*:\s*`?([^\r\n`]+)`?", b)
        status_m = re.search(r"\*\*Status\*\*:\s*`?([^\r\n`]+)`?", b)
        path_m = re.search(r"\*\*Target Path\*\*:\s*`?([^\r\n`]+)`?", b)
        desc_m = re.search(r"\*\*Description\*\*:\s*([^\r\n]+)", b)

        goal_id = goal_id_m.group(1).strip() if goal_id_m else header.lower()
        status = status_m.group(1).strip().lower() if status_m else "active"
        target_path = path_m.group(1).strip() if path_m else ""
        desc = desc_m.group(1).strip() if desc_m else ""

        path_exists = os.path.exists(target_path) if target_path else False
        needs_build = (status in ["pending-build", "unbuilt", "todo"]) or (
            target_path and not path_exists
        )

        goals.append(
            {
                "id": goal_id,
                "header": header,
                "status": status,
                "target_path": target_path,
                "path_exists": path_exists,
                "description": desc,
                "needs_build": needs_build,
            }
        )

    return goals


def scan_system_watchlist() -> list[dict]:
    """Scans health of services, databases, and recent error logs."""
    issues = []

    # 1. PihuX HTTP Health check
    try:
        req = urllib.request.Request("http://localhost:8765/health")
        with urllib.request.urlopen(req, timeout=1.5) as resp:
            if resp.status != 200:
                issues.append(
                    {
                        "type": "service_down",
                        "target": "pihux_server",
                        "detail": f"HTTP status {resp.status}",
                    }
                )
    except Exception as e:  # noqa: BLE001
        issues.append(
            {
                "type": "service_down",
                "target": "pihux_server",
                "detail": f"Port 8765 offline ({e})",
            }
        )

    # 2. Database checks
    contacts_db = Path(r"D:\00_WORKSPACE\04_SECRETS_VAULT\contacts_master.db")
    if not contacts_db.is_file():
        issues.append(
            {
                "type": "database_missing",
                "target": "contacts_master.db",
                "detail": f"Missing at {contacts_db}",
            }
        )

    # 3. Log errors scan
    bridge_dir = Path(
        os.getenv(
            "MOBILE_AI_BRIDGE_DIR",
            r"D:\00_WORKSPACE\02_AREAS\system_and_mobile\Mobile_AI_Bridge",
        )
    )
    log_dirs = [
        Path(os.path.expanduser("~/.pihux/logs")),
        Path("logs"),
        bridge_dir / "logs",
    ]
    for ld in log_dirs:
        if ld.is_dir():
            for lf in ld.glob("*.log"):
                try:
                    txt = lf.read_text(encoding="utf-8", errors="ignore")[-4000:]
                    if any(
                        err_token in txt
                        for err_token in [
                            "Traceback (most recent call last)",
                            "Exception:",
                            "FATAL",
                        ]
                    ):
                        issues.append(
                            {
                                "type": "log_error",
                                "target": str(lf),
                                "detail": txt[-1500:],
                            }
                        )
                except Exception:  # noqa: BLE001, S110
                    pass

    return issues


# ==============================================================================
# TIER 2: Local Ollama Compression Filter (0 Cloud Tokens)
# ==============================================================================
def compress_with_local_ollama(raw_text: str, model: str = "smollm2:360m") -> dict:
    """Uses local Ollama to distill complex logs/notes into a 3-line structured JSON."""
    prompt = f"""You are a senior system supervisor. Summarize this error or note into a strict JSON object with 3 keys:
- "root_cause": One sentence explanation.
- "failing_component": File, function or line number.
- "proposed_fix": Concrete engineering action.

INPUT:
{raw_text[:1200]}

JSON OUTPUT:"""

    payload = {
        "model": model,
        "prompt": prompt,
        "stream": False,
        "format": "json",
    }
    try:
        req = urllib.request.Request(
            OLLAMA_API,
            data=json.dumps(payload).encode("utf-8"),
            headers={"Content-Type": "application/json"},
        )
        with urllib.request.urlopen(req, timeout=8) as resp:
            if resp.status == 200:
                body = json.loads(resp.read().decode())
                raw_response = body.get("response", "").strip()
                return json.loads(raw_response)
    except Exception:  # noqa: BLE001, S110
        pass

    # Heuristic fallback (0 tokens) if Ollama is busy/offline
    lines = [line.strip() for line in raw_text.splitlines() if line.strip()]
    last_err = lines[-1] if lines else "Unknown Error"
    return {
        "root_cause": last_err,
        "failing_component": "Detected in log scan",
        "proposed_fix": "Inspect script execution stack and review syntax/dependencies.",
    }


# ==============================================================================
# TIER 3: High-ROI Escalation to agy.exe
# ==============================================================================
def format_escalation_prompt(goal: dict, analysis: dict) -> str:
    """Creates a compact, self-verifying prompt for agy.exe."""
    target_path = goal.get("target_path", "")
    desc = goal.get("description", "")
    fix = analysis.get("proposed_fix", "")
    root = analysis.get("root_cause", "")

    prompt = (
        f"Goal: {goal['id']}. Target Path: {target_path}. "
        f"Description: {desc}. "
        f"Root Cause/Requirement: {root}. "
        f"Action: {fix} "
        f"Verification Contract: Run `ruff check --fix` and `pytest` on python files, "
        f"ensure clean execution, and append a concise entry to `CHANGELOG.md`."
    )
    return prompt.strip()


def can_escalate(goal_id: str, state: dict) -> tuple[bool, str]:
    """Guards against infinite loops with max-2 retries and 1h cooldown."""
    record = state.get(goal_id, {"retries": 0, "last_escalated": 0})
    now = time.time()

    if record["retries"] >= MAX_RETRIES:
        if now - record["last_escalated"] < COOLDOWN_SEC:
            rem_min = int((COOLDOWN_SEC - (now - record["last_escalated"])) / 60)
            return (
                False,
                f"Max retries ({MAX_RETRIES}) reached. In cooldown ({rem_min}m remaining).",
            )
        # Reset retries after cooldown
        record["retries"] = 0

    return True, "OK"


def run_supervisor(
    goals_path: Path = DEFAULT_GOALS_PATH,
    dry_run: bool = False,
    verbose: bool = False,
):
    """Executes single supervisor inspection cycle."""
    t0 = time.perf_counter()
    state = load_state()

    print("==================================================================")
    print(" PihuX Autonomous Supervisor (3-Tier Token Funnel)")
    print(f" Manifest:       {goals_path}")
    print(f" Mode:           {'🧪 DRY-RUN (Simulation)' if dry_run else '🚀 LIVE'}")
    print(f" agy.exe Path:   {DEFAULT_AGY_PATH}")
    print("==================================================================")

    # 1. Tier 1: Deterministic Check
    print("\n[Tier 1] Deterministic Scan (0 Tokens)...")
    goals = parse_goals_manifest(goals_path)
    print(f"  Parsed {len(goals)} active goal(s) from GOALS.md.")

    issues = scan_system_watchlist()
    print(
        f"  System Watchlist: {len(issues)} active issue(s) detected across services/logs."
    )

    unbuilt_goals = [g for g in goals if g["needs_build"]]
    print(f"  Goals Requiring Action: {len(unbuilt_goals)}")
    for g in unbuilt_goals:
        print(
            f"    - [{g['id']}] Status: '{g['status']}' | Path exists: {g['path_exists']} ({g['target_path']})"
        )

    # 2. Process Candidates for Escalation
    candidates = []
    for g in unbuilt_goals:
        candidates.append((g, "unbuilt_project"))
    for iss in issues:
        candidates.append(
            (
                {
                    "id": f"issue-{iss['target']}",
                    "header": iss["target"],
                    "target_path": iss["target"],
                    "description": iss["detail"][:200],
                    "raw_detail": iss["detail"],
                },
                "system_issue",
            )
        )

    if not candidates:
        elapsed = (time.perf_counter() - t0) * 1000
        print(
            f"\n✅ All systems healthy. No unbuilt goals or active errors. ({elapsed:.1f}ms, 0 tokens)"
        )
        return

    # 3. Tier 2 & Tier 3 Execution
    for item, cat in candidates:
        item_id = item["id"]
        print("\n------------------------------------------------------------------")
        print(f"Target: [{item_id}] (Category: {cat})")

        # Cooldown guard
        allowed, reason = can_escalate(item_id, state)
        if not allowed:
            print(f"  ⛔ Escalation Blocked: {reason}")
            continue

        # Tier 2: Ollama Compression Filter
        raw_text = item.get("raw_detail", item.get("description", ""))
        print("  [Tier 2] Compressing Context via Local Ollama (0 Cloud Tokens)...")
        analysis = compress_with_local_ollama(raw_text)
        print(f"    • Root Cause: {analysis.get('root_cause')}")
        print(f"    • Component:  {analysis.get('failing_component')}")
        print(f"    • Action:     {analysis.get('proposed_fix')}")

        # Tier 3: Escalation Prompt & CLI Invocation
        prompt = format_escalation_prompt(item, analysis)
        agy_cmd = [
            str(DEFAULT_AGY_PATH),
            "--dangerously-skip-permissions",
            "--mode",
            "auto",
            "-p",
            prompt,
        ]

        print("  [Tier 3] High-ROI Escalation Formatted:")
        print(f"    Prompt Length: {len(prompt)} chars (~{len(prompt) // 4} tokens)")
        print(f'    Command: {" ".join(agy_cmd[:4])} -p "{prompt[:120]}..."')

        if dry_run:
            print("  🧪 [DRY-RUN] agy.exe invocation skipped. Simulation verified.")
            continue

        # Live invocation
        print("  🚀 Launching agy.exe sub-agent...")
        try:
            res = subprocess.run(
                agy_cmd,
                check=False,
                capture_output=True,
                text=True,
                timeout=300,
            )
            status_code = res.returncode
            receipt = (
                f"agy.exe escalation for {item_id} completed with exit code {status_code}. "
                f"Stdout snippet: {res.stdout[-300:] if res.stdout else 'None'}"
            )
            log_outbound_receipt(f"agy_escalate_{item_id}", receipt)
            print(
                f"  ✅ Escalation finished (Exit code: {status_code}). Logged to outbound.db."
            )

            # Update state
            rec = state.get(item_id, {"retries": 0, "last_escalated": 0})
            rec["retries"] += 1
            rec["last_escalated"] = time.time()
            state[item_id] = rec
            save_state(state)
        except Exception as e:  # noqa: BLE001
            print(f"  ❌ agy.exe invocation failed: {e}")

    elapsed = (time.perf_counter() - t0) * 1000
    print("\n==================================================================")
    print(f" Supervisor Cycle Complete in {elapsed:.1f}ms")
    print("==================================================================")


def main():
    parser = argparse.ArgumentParser(
        description="PihuX Autonomous Supervisor (3-Tier Token Funnel)"
    )
    parser.add_argument(
        "--goals",
        type=Path,
        default=DEFAULT_GOALS_PATH,
        help="Path to GOALS.md manifest",
    )
    parser.add_argument(
        "--dry-run",
        action="store_true",
        help="Simulate scan and escalation without launching agy.exe",
    )
    parser.add_argument(
        "--loop",
        action="store_true",
        help="Run continuously in a loop",
    )
    parser.add_argument(
        "--interval",
        type=float,
        default=60.0,
        help="Loop interval in seconds (default: 60s)",
    )
    parser.add_argument(
        "--verbose",
        action="store_true",
        help="Verbose debugging output",
    )
    args = parser.parse_args()

    if args.loop:
        while True:
            run_supervisor(
                goals_path=args.goals, dry_run=args.dry_run, verbose=args.verbose
            )
            time.sleep(args.interval)
    else:
        run_supervisor(
            goals_path=args.goals, dry_run=args.dry_run, verbose=args.verbose
        )


if __name__ == "__main__":
    main()
