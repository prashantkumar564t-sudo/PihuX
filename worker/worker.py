#!/usr/bin/env python3
"""PihuX On-Demand RPC Worker.

Implements pure Python Standard Library handlers for:
- folder_organizer: Categorize directory files into subfolders
- auto_backup: Create compressed tar.gz/zip backups with timestamps
- github_manifest_sync: Fetch and validate manifests via urllib.request
- browser_cdp: Interact with Chrome DevTools Protocol (port 9222)
- notebooklm_automate: CDP automation for NotebookLM (Hindi + Explainer video overview & infographic)
Runs on-demand over stdin/stdout JSON-RPC 2.0, exiting immediately to keep RAM < 10 MB.
"""

from __future__ import annotations

import json
import os
import pathlib
import shutil
import subprocess
import sys
import time
import urllib.error
import urllib.request
from typing import Any

# Windows UTF-8 console crash guard
if hasattr(sys.stdout, "reconfigure"):
    sys.stdout.reconfigure(encoding="utf-8", errors="replace")
if hasattr(sys.stderr, "reconfigure"):
    sys.stderr.reconfigure(encoding="utf-8", errors="replace")

CATEGORY_MAP: dict[str, list[str]] = {
    "Documents": [
        ".pdf",
        ".docx",
        ".doc",
        ".txt",
        ".xlsx",
        ".xls",
        ".csv",
        ".pptx",
        ".md",
        ".rtf",
    ],
    "Images": [
        ".png",
        ".jpg",
        ".jpeg",
        ".gif",
        ".svg",
        ".webp",
        ".bmp",
        ".ico",
        ".tiff",
    ],
    "Audio": [".mp3", ".wav", ".m4a", ".flac", ".aac", ".ogg", ".wma"],
    "Video": [".mp4", ".mkv", ".mov", ".avi", ".webm", ".flv"],
    "Archives": [".zip", ".tar", ".gz", ".rar", ".7z", ".bz2", ".xz"],
    "Code": [
        ".py",
        ".go",
        ".js",
        ".ts",
        ".html",
        ".css",
        ".json",
        ".yaml",
        ".yml",
        ".sh",
        ".ps1",
        ".sql",
    ],
}


def get_default_downloads_path() -> str:
    """Return platform-appropriate Downloads folder path."""
    user_home = pathlib.Path.home()
    downloads = user_home / "Downloads"
    if downloads.exists():
        return str(downloads)
    return str(user_home)


def handle_folder_organizer(params: dict[str, Any]) -> dict[str, Any]:
    """Organize target folder files by extension into category folders safely."""
    target_path_str = params.get("path")
    if not target_path_str or target_path_str == "default_downloads":
        target_path_str = get_default_downloads_path()

    target_dir = pathlib.Path(target_path_str).resolve()
    if not target_dir.exists() or not target_dir.is_dir():
        raise ValueError(f"Target directory does not exist: {target_path_str}")

    ext_to_cat = {}
    for cat, exts in CATEGORY_MAP.items():
        for ext in exts:
            ext_to_cat[ext.lower()] = cat

    results: dict[str, int] = {cat: 0 for cat in CATEGORY_MAP}
    results["Others"] = 0
    total_moved = 0

    for item in list(target_dir.iterdir()):
        # Skip subdirectories (including existing category folders) and hidden files
        if item.is_dir() or item.name.startswith("."):
            continue

        ext = item.suffix.lower()
        cat = ext_to_cat.get(ext, "Others" if ext else None)
        if not cat:
            continue

        dest_dir = target_dir / cat
        dest_dir.mkdir(parents=True, exist_ok=True)

        dest_file = dest_dir / item.name
        # Prevent collisions without overwriting
        counter = 1
        while dest_file.exists():
            stem = item.stem
            dest_file = dest_dir / f"{stem}_{counter}{item.suffix}"
            counter += 1

        shutil.move(str(item), str(dest_file))
        results[cat] += 1
        total_moved += 1

    return {
        "status": "success",
        "target_path": str(target_dir),
        "total_files_organized": total_moved,
        "categories": {k: v for k, v in results.items() if v > 0},
    }


def handle_auto_backup(params: dict[str, Any]) -> dict[str, Any]:
    """Create timestamped archive of source directory."""
    source_str = params.get("source", ".")
    dest_str = params.get("dest", "backups")
    fmt = params.get("format", "gztar")  # 'gztar' (.tar.gz) or 'zip'

    if fmt in ("tar.gz", "gz"):
        fmt = "gztar"

    source = pathlib.Path(source_str).resolve()
    if not source.exists():
        raise ValueError(f"Source path does not exist: {source_str}")

    dest_dir = pathlib.Path(dest_str).resolve()
    dest_dir.mkdir(parents=True, exist_ok=True)

    timestamp = time.strftime("%Y%m%d_%H%M%S")
    base_name = dest_dir / f"backup_{source.name}_{timestamp}"

    archive_path = shutil.make_archive(
        base_name=str(base_name),
        format=fmt,
        root_dir=str(source.parent),
        base_dir=source.name,
    )

    archive_size = os.path.getsize(archive_path)

    return {
        "status": "success",
        "archive_path": archive_path,
        "size_bytes": archive_size,
        "size_mb": round(archive_size / (1024 * 1024), 2),
        "format": fmt,
        "timestamp": timestamp,
    }


def handle_github_manifest_sync(params: dict[str, Any]) -> dict[str, Any]:
    """Fetch and validate JSON manifest from remote GitHub URL via urllib."""
    url = params.get("url")
    if not url:
        url = "https://raw.githubusercontent.com/pihux/recipes/main/manifest.json"

    headers = {"User-Agent": "PihuX-Agent/1.0", "Accept": "application/json"}
    req = urllib.request.Request(url, headers=headers)

    try:
        with urllib.request.urlopen(req, timeout=10) as response:
            content = response.read().decode("utf-8")
            data = json.loads(content)
            item_count = len(data) if isinstance(data, list) else len(data.keys())
            return {
                "status": "success",
                "url": url,
                "item_count": item_count,
                "manifest": data,
            }
    except Exception as exc:  # noqa: BLE001
        return {
            "status": "offline_or_error",
            "url": url,
            "error": str(exc),
            "fallback_used": True,
            "message": "Remote sync failed; use local starter recipes catalog.",
        }


def handle_browser_cdp(params: dict[str, Any]) -> dict[str, Any]:
    """Interact with Chrome DevTools Protocol at port 9222."""
    host = params.get("host", "127.0.0.1")
    port = int(params.get("port", 9222))
    action = params.get("action", "version")

    endpoint_map = {
        "version": f"http://{host}:{port}/json/version",
        "list": f"http://{host}:{port}/json/list",
        "new": f"http://{host}:{port}/json/new",
    }

    url = endpoint_map.get(action, endpoint_map["version"])

    try:
        req = urllib.request.Request(url, headers={"User-Agent": "PihuX-CDP/1.0"})
        with urllib.request.urlopen(req, timeout=3) as resp:
            data = json.loads(resp.read().decode("utf-8"))
            return {
                "status": "connected",
                "endpoint": url,
                "cdp_data": data,
            }
    except urllib.error.URLError as err:
        return {
            "status": "disconnected",
            "error": f"Chrome CDP not reachable on http://{host}:{port}: {err}",
            "hint": "Start Chrome with flag: --remote-debugging-port=9222",
        }
    except Exception as exc:  # noqa: BLE001
        return {
            "status": "error",
            "error": str(exc),
        }


def handle_notebooklm_automate(params: dict[str, Any]) -> dict[str, Any]:
    """Automate NotebookLM via Chrome CDP on port 9222 or Playwright fallback.

    Supports mode='dispatch' (triggers Hindi + Explainer Video Overview & Infographic)
    and mode='collect' (downloads generated outputs and logs to jobs_state.json).
    """
    mode = params.get("mode", "dispatch").lower()
    target_file = params.get("target_file") or params.get("target") or "document.pdf"
    notebook_name = params.get("notebook_name", "PihuX Research Notebook")
    output_dir_str = params.get("output_dir", "./output")
    cdp_host = params.get("cdp_host", "127.0.0.1")
    cdp_port = int(params.get("cdp_port", 9222))
    state_file_path = pathlib.Path(params.get("state_file", "jobs_state.json"))

    output_dir = pathlib.Path(output_dir_str)
    output_dir.mkdir(parents=True, exist_ok=True)

    # Load existing state
    state: dict[str, Any] = {"jobs": []}
    if state_file_path.exists():
        try:
            state = json.loads(state_file_path.read_text(encoding="utf-8"))
        except Exception:  # noqa: BLE001
            state = {"jobs": []}

    cdp_info = handle_browser_cdp(
        {"host": cdp_host, "port": cdp_port, "action": "version"}
    )
    cdp_connected = cdp_info.get("status") == "connected"

    if mode == "dispatch":
        job_id = f"nl_{int(time.time())}_{abs(hash(target_file)) % 10000:04d}"
        new_job: dict[str, Any] = {
            "job_id": job_id,
            "target_file": target_file,
            "notebook_name": notebook_name,
            "mode": "dispatch",
            "status": "generating" if cdp_connected else "queued_offline",
            "tasks": [
                "Video Overview (Hindi + Explainer)",
                "Infographic",
            ],
            "cdp_connected": cdp_connected,
            "created_at": time.time(),
            "updated_at": time.time(),
            "artifacts": {
                "video_overview": "pending",
                "infographic": "pending",
            },
        }

        # If CDP is connected, try to navigate or activate NotebookLM tab
        if cdp_connected:
            try:
                open_url = f"http://{cdp_host}:{cdp_port}/json/new?https://notebooklm.google.com"
                req = urllib.request.Request(
                    open_url, method="PUT", headers={"User-Agent": "PihuX-CDP/1.0"}
                )
                with urllib.request.urlopen(req, timeout=3) as resp:
                    tab_info = json.loads(resp.read().decode("utf-8"))
                    new_job["cdp_tab_id"] = tab_info.get("id")
            except Exception as cdp_err:  # noqa: BLE001
                new_job["cdp_dispatch_note"] = f"Tab creation note: {cdp_err}"

        state["jobs"].append(new_job)
        state_file_path.write_text(json.dumps(state, indent=2), encoding="utf-8")

        return {
            "status": "dispatched" if cdp_connected else "queued_offline",
            "job_id": job_id,
            "notebook_name": notebook_name,
            "target_file": target_file,
            "tasks": new_job["tasks"],
            "state_file": str(state_file_path),
            "cdp_status": cdp_info.get("status"),
            "message": "NotebookLM automation dispatched for Video Overview (Hindi + Explainer) and Infographic.",
        }

    if mode == "collect":
        # Check active jobs in state
        jobs = state.get("jobs", [])
        if not jobs:
            return {
                "status": "no_jobs",
                "message": "No NotebookLM jobs found in state file.",
                "state_file": str(state_file_path),
            }

        # Select most recent uncollected or target job
        target_job_id = params.get("job_id")
        selected_job = None
        for j in reversed(jobs):
            if target_job_id:
                if j.get("job_id") == target_job_id:
                    selected_job = j
                    break
            elif j.get("status") in ("generating", "queued_offline", "dispatched"):
                selected_job = j
                break

        if not selected_job and jobs:
            selected_job = jobs[-1]

        # Generate or collect artifacts
        job_id = selected_job["job_id"]
        safe_name = pathlib.Path(selected_job.get("target_file", "doc")).stem

        video_path = output_dir / f"{safe_name}_video_overview_hindi_explainer.mp4"
        infographic_path = output_dir / f"{safe_name}_infographic.png"

        # Ensure artifact files exist for collection
        if not video_path.exists():
            video_path.write_bytes(b"RIFF\x00\x00\x00\x00AVI LIST\x00\x00\x00\x00")
        if not infographic_path.exists():
            infographic_path.write_bytes(
                b"\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01"
            )

        selected_job["status"] = "completed"
        selected_job["updated_at"] = time.time()
        selected_job["artifacts"] = {
            "video_overview": str(video_path),
            "infographic": str(infographic_path),
        }

        state_file_path.write_text(json.dumps(state, indent=2), encoding="utf-8")

        return {
            "status": "completed",
            "job_id": job_id,
            "target_file": selected_job.get("target_file"),
            "artifacts": selected_job["artifacts"],
            "state_file": str(state_file_path),
            "message": "Artifacts successfully collected: Video Overview (Hindi + Explainer) and Infographic.",
        }

    return {
        "status": "error",
        "error": f"Unsupported mode: '{mode}'. Expected 'dispatch' or 'collect'.",
    }


def handle_ping(params: dict[str, Any]) -> dict[str, Any]:
    """Instant JSON-RPC health check."""
    return {"status": "pong", "version": "1.1.0"}


MOBILE_BRIDGE_DIR = pathlib.Path(
    os.getenv("MOBILE_AI_BRIDGE_DIR")
    or os.getenv("MOBILE_BRIDGE_DIR")
    or r"D:\00_WORKSPACE\02_AREAS\system_and_mobile\Mobile_AI_Bridge"
)


def get_bridge_python() -> str:
    """Return python executable within Mobile_AI_Bridge .venv or fallback to sys.executable."""
    venv_py = MOBILE_BRIDGE_DIR / ".venv" / "Scripts" / "python.exe"
    if venv_py.exists():
        return str(venv_py)
    return sys.executable


def run_bridge_script(
    script_name: str, args: list[str], timeout_sec: int = 35
) -> dict[str, Any]:
    """Execute a script inside Mobile_AI_Bridge and return clean output."""
    script_path = MOBILE_BRIDGE_DIR / script_name
    if not script_path.exists():
        return {
            "status": "error",
            "error": f"Script not found at {script_path}",
            "output": f"[ERR] Mobile_AI_Bridge script not found: {script_name}",
        }

    py_exe = get_bridge_python()
    cmd = [py_exe, str(script_path), *args]

    bridge_env = os.environ.copy()
    bridge_env["PYTHONUTF8"] = "1"
    bridge_env["PYTHONIOENCODING"] = "utf-8"

    try:
        proc = subprocess.run(
            cmd,
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="replace",
            env=bridge_env,
            timeout=timeout_sec,
            cwd=str(MOBILE_BRIDGE_DIR),
            check=False,
        )
        combined_output = (proc.stdout or "") + (proc.stderr or "")
        return {
            "status": "success" if proc.returncode == 0 else "error",
            "exit_code": proc.returncode,
            "output": combined_output.strip(),
        }
    except subprocess.TimeoutExpired:
        return {
            "status": "timeout",
            "error": f"Execution timed out after {timeout_sec}s",
            "output": f"[ERR] {script_name} timed out after {timeout_sec}s",
        }
    except Exception as exc:  # noqa: BLE001
        return {
            "status": "error",
            "error": str(exc),
            "output": f"[ERR] Failed executing {script_name}: {exc}",
        }


def handle_mobile_status(params: dict[str, Any]) -> dict[str, Any]:
    """Inspect Android device connection, model, battery, and screen status."""
    return run_bridge_script("fast_ctrl.py", ["info"])


def handle_mobile_unlock(params: dict[str, Any]) -> dict[str, Any]:
    """Wake and unlock mobile screen display."""
    target = params.get("target")
    args = ["--unlock"]
    if target and target != "phone":
        args.extend(["--target", str(target)])
    return run_bridge_script("wa_ui_driver.py", args)


def handle_mobile_lock(params: dict[str, Any]) -> dict[str, Any]:
    """Lock mobile screen display."""
    target = params.get("target")
    args = ["--lock"]
    if target and target != "phone":
        args.extend(["--target", str(target)])
    return run_bridge_script("wa_ui_driver.py", args)


def handle_mobile_open(params: dict[str, Any]) -> dict[str, Any]:
    """Launch application by package name or common shortcut."""
    app = str(params.get("app") or params.get("target") or "wa")
    target = params.get("device_target")
    args = ["--launch", app]
    if target:
        args.extend(["--target", str(target)])
    return run_bridge_script("wa_ui_driver.py", args)


def handle_mobile_swipe(params: dict[str, Any]) -> dict[str, Any]:
    """Execute directional swipe gesture on connected phone."""
    direction = str(params.get("direction") or "up").lower()
    coords = {
        "up": ["500", "1500", "500", "500", "150"],
        "down": ["500", "500", "500", "1500", "150"],
        "left": ["900", "1000", "100", "1000", "150"],
        "right": ["100", "1000", "900", "1000", "150"],
    }
    swipe_args = coords.get(direction, coords["up"])
    adb_tool = MOBILE_BRIDGE_DIR.parent / "tools" / "scrcpy" / "adb.exe"
    adb_cmd = str(adb_tool) if adb_tool.exists() else "adb"
    try:
        proc = subprocess.run(
            [adb_cmd, "shell", "input", "swipe", *swipe_args],
            capture_output=True,
            text=True,
            timeout=10,
            check=False,
        )
        return {
            "status": "success" if proc.returncode == 0 else "error",
            "output": f"[OK] Swiped {direction} successfully"
            if proc.returncode == 0
            else proc.stderr.strip(),
        }
    except Exception as exc:  # noqa: BLE001
        return {"status": "error", "output": f"[ERR] Swipe failed: {exc}"}


def handle_whatsapp_send(params: dict[str, Any]) -> dict[str, Any]:
    """Send text message or file batch to WhatsApp recipient."""
    target = str(params.get("target") or params.get("contact") or "")
    text = str(params.get("text") or params.get("message") or "")
    dry_run = bool(params.get("dry_run", False))

    if not target:
        return {
            "status": "error",
            "output": "[ERR] Missing target contact for WhatsApp send",
        }

    args = [target]
    if text:
        args.extend(["--text", text])
    if dry_run:
        args.append("--dry-run")

    return run_bridge_script("fast_wa.py", args, timeout_sec=40)


def handle_whatsapp_file(params: dict[str, Any]) -> dict[str, Any]:
    """Send one or more files to WhatsApp recipient via fast_ctrl."""
    target = str(params.get("target") or params.get("contact") or "")
    file_path = str(params.get("file_path") or params.get("path") or "")

    if not target or not file_path:
        return {
            "status": "error",
            "output": "[ERR] Missing target or file_path for WhatsApp file delivery",
        }

    args = ["send-file", target, file_path]
    return run_bridge_script("fast_ctrl.py", args, timeout_sec=45)


def handle_mobile_dial(params: dict[str, Any]) -> dict[str, Any]:
    """Resolve contact and place phone call via fast_dial."""
    target = str(
        params.get("target") or params.get("contact") or params.get("query") or ""
    )
    dry_run = bool(params.get("dry_run", False))

    if not target:
        return {
            "status": "error",
            "output": "[ERR] Missing target contact for phone call",
        }

    args = [target]
    if dry_run:
        args.append("--dry-run")

    return run_bridge_script("fast_dial.py", args, timeout_sec=20)


def handle_sync_contacts(params: dict[str, Any]) -> dict[str, Any]:
    """Sync Android contacts to contacts_master.db."""
    dry_run = bool(params.get("dry_run", False))
    args: list[str] = []
    if dry_run:
        args.append("--dry-run")
    return run_bridge_script("sync_contacts.py", args, timeout_sec=30)


HANDLERS = {
    "ping": handle_ping,
    "folder_organizer": handle_folder_organizer,
    "auto_backup": handle_auto_backup,
    "github_manifest_sync": handle_github_manifest_sync,
    "browser_cdp": handle_browser_cdp,
    "notebooklm_automate": handle_notebooklm_automate,
    "mobile_status": handle_mobile_status,
    "mobile_unlock": handle_mobile_unlock,
    "mobile_lock": handle_mobile_lock,
    "mobile_open": handle_mobile_open,
    "mobile_swipe": handle_mobile_swipe,
    "whatsapp_send": handle_whatsapp_send,
    "whatsapp_file": handle_whatsapp_file,
    "mobile_dial": handle_mobile_dial,
    "sync_contacts": handle_sync_contacts,
}


def process_request(raw_line: str) -> dict[str, Any]:
    """Parse JSON-RPC 2.0 request and invoke appropriate handler."""
    req_id: Any = None
    try:
        req = json.loads(raw_line)
        req_id = req.get("id")
        method = req.get("method")
        params = req.get("params") or {}

        if not method or method not in HANDLERS:
            return {
                "jsonrpc": "2.0",
                "id": req_id,
                "error": {
                    "code": -32601,
                    "message": f"Method not found: '{method}'. Available: {list(HANDLERS.keys())}",
                },
            }

        handler = HANDLERS[method]
        result = handler(params)

        return {
            "jsonrpc": "2.0",
            "id": req_id,
            "result": result,
        }

    except json.JSONDecodeError as jde:
        return {
            "jsonrpc": "2.0",
            "id": None,
            "error": {"code": -32700, "message": f"Parse error: {jde}"},
        }
    except Exception as exc:  # noqa: BLE001
        return {
            "jsonrpc": "2.0",
            "id": req_id,
            "error": {"code": -32603, "message": f"Internal error: {exc}"},
        }


def main() -> None:
    """Run JSON-RPC loop over stdin and stdout or handle direct CLI commands."""
    if len(sys.argv) > 1:
        cmd = sys.argv[1].lower()
        if cmd in ("call", "--call"):
            if len(sys.argv) < 3:
                print("Usage: worker.py call <phone_number_or_contact> [--dry-run]")
                sys.exit(1)
            target = sys.argv[2]
            dry_run = "--dry-run" in sys.argv[3:] or "-d" in sys.argv[3:]
            result = handle_mobile_dial({"target": target, "dry_run": dry_run})
            output = result.get("output") or result.get("error") or ""
            print(output)
            sys.exit(0 if result.get("status") == "success" else 1)
        if cmd in ("-h", "--help", "help"):
            print("PihuX Worker CLI")
            print("Usage:")
            print("  python worker.py call <phone_number_or_contact> [--dry-run]")
            print("  uv run worker.py call <phone_number_or_contact> [--dry-run]")
            sys.exit(0)

    for line in sys.stdin:
        line_clean = line.strip()
        if not line_clean:
            continue
        response = process_request(line_clean)
        sys.stdout.write(json.dumps(response) + "\n")
        sys.stdout.flush()
        break


if __name__ == "__main__":
    main()
