#!/usr/bin/env python3
"""
Instant Python Contact Watchdog & Auto-Sync for PihuX & Mobile AI Bridge.
Monitors Android contacts every 3 seconds using a sub-millisecond SHA-256 hash check.
Detects additions/modifications and immediately pushes delta to Desktop PihuX /rpc.
Supports automatic host discovery & ADB reverse port forwarding (tcp:8766 -> tcp:8765).
"""

import argparse
import hashlib
import json
import os
import re
import shutil
import socket
import sqlite3
import subprocess
import sys
import time
import urllib.error
import urllib.request
from datetime import datetime, timezone
from pathlib import Path

# Safe stdout encoding
if hasattr(sys.stdout, "reconfigure"):
    sys.stdout.reconfigure(encoding="utf-8", errors="replace")
if hasattr(sys.stderr, "reconfigure"):
    sys.stderr.reconfigure(encoding="utf-8", errors="replace")

# Default paths
IS_TERMUX = os.path.exists("/data/data/com.termux/files")
if IS_TERMUX:
    LOCAL_DB = Path("/data/data/com.termux/files/home/server/data/contacts_master.db")
else:
    LOCAL_DB = Path(r"D:\00_WORKSPACE\04_SECRETS_VAULT\contacts_master.db")

CANDIDATE_HOSTS = [
    "http://127.0.0.1:8766",  # ADB Reverse forwarding target
    "http://10.234.123.190:8765",  # Desktop Wi-Fi LAN IP
    "http://127.0.0.1:8765",  # Direct localhost
]


def normalize_phone(raw: str) -> str:
    clean = re.sub(r"[^\d+]", "", raw.strip())
    if not clean:
        return ""
    digits = re.sub(r"\D", "", clean)
    if len(digits) == 10:
        return "+91" + digits
    if len(digits) == 12 and digits.startswith("91"):
        return "+" + digits
    if clean.startswith("+"):
        return clean
    return clean


def fetch_contacts() -> list[dict]:
    """Fetches unique contacts from Android phone via ADB content query or Termux CLI."""
    contacts = []
    seen = set()

    # Strategy 1: Local ADB content query (Termux adb or PC adb)
    adb_bin = os.getenv("ADB_PATH") or shutil.which("adb")
    if not adb_bin or not os.path.isfile(adb_bin):
        adb_bin = None
        for cand in (
            "/data/data/com.termux/files/usr/bin/adb",
            r"D:\00_WORKSPACE\02_AREAS\system_and_mobile\tools\scrcpy\adb.exe",
        ):
            if os.path.isfile(cand):
                adb_bin = cand
                break

    if not adb_bin:
        return []

    if IS_TERMUX:
        target_args = ["-s", "127.0.0.1:5555"]
    else:
        bridge_dir = Path(
            os.getenv(
                "MOBILE_AI_BRIDGE_DIR",
                r"D:\00_WORKSPACE\02_AREAS\system_and_mobile\Mobile_AI_Bridge",
            )
        )
        last_ip_file = bridge_dir / "config" / ".last_ip"
        target_sock = "10.234.123.210:5555"
        if last_ip_file.is_file():
            ip_val = last_ip_file.read_text(encoding="utf-8", errors="ignore").strip()
            if ip_val and not ip_val.startswith("127."):
                target_sock = ip_val if ":" in ip_val else f"{ip_val}:5555"
        target_args = ["-s", target_sock]

    cmd = (
        [adb_bin]
        + target_args
        + [
            "shell",
            "content",
            "query",
            "--uri",
            "content://contacts/phones/",
            "--projection",
            "display_name:number",
        ]
    )

    try:
        res = subprocess.run(
            cmd,
            check=False,
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="ignore",
            timeout=5,
        )
        if res.returncode == 0 and res.stdout.strip():
            for line in res.stdout.splitlines():
                m_name = re.search(r"display_name=([^,]+)", line)
                m_num = re.search(r"number=([^\r\n]+)", line)
                if m_name and m_num:
                    name = m_name.group(1).strip()
                    num = normalize_phone(m_num.group(1).strip())
                    if num and num not in seen:
                        seen.add(num)
                        contacts.append(
                            {
                                "name": name,
                                "phone": num,
                                "whatsapp": num,
                                "aliases": "",
                                "is_primary": 0,
                            }
                        )
            return contacts
    except Exception:  # noqa: BLE001, S110
        pass

    # Strategy 2: termux-contact-list
    if IS_TERMUX and os.path.exists(
        "/data/data/com.termux/files/usr/bin/termux-contact-list"
    ):
        try:
            res = subprocess.run(
                ["termux-contact-list"],
                check=False,
                capture_output=True,
                text=True,
                encoding="utf-8",
                errors="ignore",
                timeout=5,
            )
            if res.returncode == 0:
                raw_json = json.loads(res.stdout)
                for item in raw_json:
                    name = item.get("name", "").strip()
                    num = normalize_phone(item.get("number", ""))
                    if name and num and num not in seen:
                        seen.add(num)
                        contacts.append(
                            {
                                "name": name,
                                "phone": num,
                                "whatsapp": num,
                                "aliases": "",
                                "is_primary": 0,
                            }
                        )
                return contacts
        except Exception:  # noqa: BLE001, S110
            pass

    return contacts


def compute_contacts_hash(contacts: list[dict]) -> str:
    """Computes fast SHA-256 hash of sorted (name, phone) tuples."""
    simplified = sorted([(c["name"], c["phone"]) for c in contacts])
    return hashlib.sha256(repr(simplified).encode("utf-8")).hexdigest()


def upsert_local_sqlite(contacts: list[dict]) -> int:
    """Upserts contacts into local SQLite WAL database."""
    if not contacts:
        return 0
    LOCAL_DB.parent.mkdir(parents=True, exist_ok=True)
    conn = sqlite3.connect(str(LOCAL_DB))
    conn.execute("PRAGMA journal_mode=WAL;")
    conn.execute("PRAGMA synchronous=NORMAL;")
    conn.execute("""
        CREATE TABLE IF NOT EXISTS contacts (
            id INTEGER PRIMARY KEY AUTOINCREMENT,
            name TEXT NOT NULL,
            aliases TEXT DEFAULT '',
            phone TEXT NOT NULL UNIQUE,
            whatsapp TEXT DEFAULT '',
            whatsapp_phone TEXT DEFAULT '',
            is_primary INTEGER DEFAULT 0
        );
    """)
    cols = {r[1] for r in conn.execute("PRAGMA table_info(contacts);").fetchall()}
    if "whatsapp_phone" not in cols:
        conn.execute("ALTER TABLE contacts ADD COLUMN whatsapp_phone TEXT DEFAULT '';")
    conn.execute(
        "CREATE INDEX IF NOT EXISTS idx_contacts_name ON contacts(name COLLATE NOCASE);"
    )
    conn.execute(
        "CREATE INDEX IF NOT EXISTS idx_contacts_aliases ON contacts(aliases COLLATE NOCASE);"
    )

    upserted = 0
    with conn:
        for c in contacts:
            conn.execute(
                """
                INSERT INTO contacts (name, aliases, phone, whatsapp, is_primary)
                VALUES (?, ?, ?, ?, ?)
                ON CONFLICT(phone) DO UPDATE SET
                    name = CASE WHEN contacts.is_primary = 1 AND excluded.is_primary = 0 THEN contacts.name ELSE excluded.name END,
                    whatsapp = excluded.whatsapp;
            """,
                (c["name"], c["aliases"], c["phone"], c["whatsapp"], c["is_primary"]),
            )
            upserted += 1
    conn.close()
    return upserted


def discover_desktop_rpc() -> str | None:
    """Probes candidate URLs to find active Desktop PihuX JSON-RPC endpoint."""
    for base in CANDIDATE_HOSTS:
        try:
            req = urllib.request.Request(
                f"{base}/health",
                headers={"User-Agent": "PihuX-Contact-Watchdog/1.1"},
            )
            with urllib.request.urlopen(req, timeout=1.5) as resp:
                if resp.status == 200:
                    data = json.loads(resp.read().decode())
                    if data.get("framework", "").startswith("PihuX"):
                        return f"{base}/rpc"
        except Exception:  # noqa: BLE001, S112
            continue
    return None


def push_contacts_to_rpc(
    rpc_url: str, contacts: list[dict], source: str = "termux_watchdog"
) -> bool:
    """Sends JSON-RPC 2.0 sync_contacts payload to Desktop PihuX."""
    payload = {
        "jsonrpc": "2.0",
        "id": int(time.time() * 1000),
        "method": "sync_contacts",
        "params": {
            "source": source,
            "contacts": contacts,
        },
    }
    data_bytes = json.dumps(payload).encode("utf-8")
    req = urllib.request.Request(
        rpc_url,
        data=data_bytes,
        headers={"Content-Type": "application/json"},
    )
    try:
        with urllib.request.urlopen(req, timeout=5) as resp:
            if resp.status == 200:
                res_json = json.loads(resp.read().decode())
                if "result" in res_json:
                    synced = res_json["result"].get("synced", 0)
                    print(
                        f"✅ Pushed {len(contacts)} contacts to {rpc_url} -> Synced {synced} rows."
                    )
                    return True
                if "error" in res_json:
                    print(f"❌ RPC returned error: {res_json['error']}")
    except Exception as e:  # noqa: BLE001
        print(f"⚠️ Failed to push to {rpc_url}: {e}")
    return False


def resolve_adb_bin() -> str | None:
    """Resolve ADB binary path with ADB_PATH env var and 02_AREAS fallback."""
    adb_bin = os.getenv("ADB_PATH") or shutil.which("adb")
    if adb_bin and os.path.isfile(adb_bin):
        return adb_bin
    for cand in (
        "/data/data/com.termux/files/usr/bin/adb",
        r"D:\00_WORKSPACE\02_AREAS\system_and_mobile\tools\scrcpy\adb.exe",
    ):
        if os.path.isfile(cand):
            return cand
    return None


def resolve_adb_target() -> str:
    """Resolve wireless ADB target socket from .last_ip or default."""
    if IS_TERMUX:
        return "127.0.0.1:5555"
    bridge_dir = Path(
        os.getenv(
            "MOBILE_AI_BRIDGE_DIR",
            r"D:\00_WORKSPACE\02_AREAS\system_and_mobile\Mobile_AI_Bridge",
        )
    )
    last_ip_file = bridge_dir / "config" / ".last_ip"
    target_sock = "10.234.123.210:5555"
    if last_ip_file.is_file():
        ip_val = last_ip_file.read_text(encoding="utf-8", errors="ignore").strip()
        if ip_val and not ip_val.startswith("127."):
            target_sock = ip_val if ":" in ip_val else f"{ip_val}:5555"
    return target_sock


def save_last_ip(ip_only: str) -> None:
    """Persist discovered phone IP into Mobile_AI_Bridge config/.last_ip."""
    bridge_dir = Path(
        os.getenv(
            "MOBILE_AI_BRIDGE_DIR",
            r"D:\00_WORKSPACE\02_AREAS\system_and_mobile\Mobile_AI_Bridge",
        )
    )
    last_ip_file = bridge_dir / "config" / ".last_ip"
    try:
        last_ip_file.parent.mkdir(parents=True, exist_ok=True)
        last_ip_file.write_text(ip_only.strip(), encoding="utf-8")
    except OSError:
        pass


def get_active_subnet_prefix() -> str:
    """Return local /24 subnet prefix (e.g. '10.234.123.') or empty string."""
    try:
        with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as s:
            s.connect(("8.8.8.8", 80))
            local_ip = s.getsockname()[0]
            parts = local_ip.split(".")
            if len(parts) == 4:
                return ".".join(parts[:3]) + "."
    except OSError:
        pass
    return ""


def discover_adb_via_arp(port: int = 5555) -> str | None:
    """Parse arp -a dynamic entries on active local subnet and probe ADB port 5555."""
    try:
        arp_res = subprocess.run(
            ["arp", "-a"],
            check=False,
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="ignore",
            timeout=5,
        )
        arp_out = arp_res.stdout or ""
    except Exception:  # noqa: BLE001
        return None

    subnet_prefix = get_active_subnet_prefix()
    candidates = re.findall(
        r"(\d+\.\d+\.\d+\.\d+)\s+[0-9a-fA-F:-]+\s+dynamic", arp_out, re.IGNORECASE
    )
    ordered = sorted(
        set(candidates),
        key=lambda ip: (0 if subnet_prefix and ip.startswith(subnet_prefix) else 1, ip),
    )
    for ip in ordered:
        try:
            with socket.create_connection((ip, port), timeout=0.6):
                return f"{ip}:{port}"
        except OSError:
            continue
    return None


def ensure_adb_connected(adb_bin: str | None, target: str) -> tuple[bool, bool, str]:
    """Verify ADB device is online; auto-reconnect or ARP-discover on drop.

    Returns (connected, reconnected, active_target).
    """
    if not adb_bin:
        return False, False, target
    try:
        res = subprocess.run(
            [adb_bin, "devices"],
            check=False,
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="ignore",
            timeout=5,
        )
        if res.returncode == 0 and re.search(
            rf"{re.escape(target)}\s+device\b", res.stdout
        ):
            return True, False, target
    except Exception:  # noqa: BLE001, S110
        pass

    def _try_connect(sock: str) -> bool:
        try:
            conn_res = subprocess.run(
                [adb_bin, "connect", sock],
                check=False,
                capture_output=True,
                text=True,
                encoding="utf-8",
                errors="ignore",
                timeout=5,
            )
            out = (conn_res.stdout or "") + (conn_res.stderr or "")
            low = out.lower()
            return (
                conn_res.returncode == 0
                and "connected to" in low
                and not any(err in low for err in ("unable", "cannot", "failed"))
            )
        except Exception:  # noqa: BLE001
            return False

    if _try_connect(target):
        return True, True, target

    discovered = discover_adb_via_arp(5555)
    if discovered and _try_connect(discovered):
        save_last_ip(discovered.split(":")[0])
        return True, True, discovered

    return False, False, target


def probe_termux_ssh(host_ip: str, port: int = 8022, timeout: float = 1.5) -> bool:
    """Probe TCP port 8022 (Termux sshd) on target device."""
    try:
        with socket.create_connection((host_ip, port), timeout=timeout):
            return True
    except OSError:
        return False


def compute_file_sha256(path: Path) -> str:
    """Compute SHA-256 hex digest of a file, or empty string if missing."""
    if not path.is_file():
        return ""
    h = hashlib.sha256()
    with open(path, "rb") as f:
        while chunk := f.read(65536):
            h.update(chunk)
    return h.hexdigest()


def get_watchdog_status_path() -> Path:
    """Return path for watchdog_status.json."""
    env_path = os.getenv("PIHUX_WATCHDOG_STATUS_FILE")
    if env_path:
        return Path(env_path)
    return Path(__file__).resolve().parent.parent / "logs" / "watchdog_status.json"


def read_watchdog_status(status_path: Path) -> dict:
    """Load previous watchdog_status.json if present."""
    if not status_path.is_file():
        return {}
    try:
        return json.loads(status_path.read_text(encoding="utf-8"))
    except Exception:  # noqa: BLE001
        return {}


def write_watchdog_status(status_path: Path, payload: dict) -> None:
    """Atomically write watchdog_status.json via temp file + os.replace."""
    status_path.parent.mkdir(parents=True, exist_ok=True)
    tmp_path = status_path.with_suffix(".json.tmp")
    tmp_path.write_text(json.dumps(payload, indent=2) + "\n", encoding="utf-8")
    os.replace(tmp_path, status_path)


def push_db_to_termux(adb_bin: str | None, target: str, db_path: Path) -> bool:
    """Push contacts_master.db to Termux server & .pihux data directories via ADB."""
    if not adb_bin or not db_path.is_file() or IS_TERMUX:
        return False
    sdcard_dest = "/sdcard/Download/contacts_master.db"
    server_dest = "/data/data/com.termux/files/home/server/data/contacts_master.db"
    pihux_dest = "/data/data/com.termux/files/home/.pihux/data/contacts_master.db"
    try:
        r1 = subprocess.run(
            [adb_bin, "-s", target, "push", str(db_path), sdcard_dest],
            check=False,
            capture_output=True,
            timeout=10,
        )
        if r1.returncode != 0:
            return False
        shell_cmd = (
            f"mkdir -p $(dirname {server_dest}) $(dirname {pihux_dest}) && "
            f"cp -f {sdcard_dest} {server_dest} && "
            f"cp -f {sdcard_dest} {pihux_dest} && "
            f"rm -f {sdcard_dest}"
        )
        r2 = subprocess.run(
            [adb_bin, "-s", target, "shell", shell_cmd],
            check=False,
            capture_output=True,
            timeout=10,
        )
        return r2.returncode == 0
    except Exception:  # noqa: BLE001
        return False


def run_watchdog_loop(interval_sec: float = 3.0, once: bool = False):
    """Main loop checking ADB, Termux SSH, and contacts_master.db SHA-256."""
    status_path = get_watchdog_status_path()
    prev_status = read_watchdog_status(status_path)
    last_db_sha256 = str(prev_status.get("contacts_sha256", ""))
    last_sync_at = str(prev_status.get("last_sync_at", ""))
    reconnect_count = int(prev_status.get("reconnect_count", 0))

    print("==================================================================")
    print(" PihuX Self-Healing ADB + Termux + Contact Watchdog (v1.2)")
    print(f" Monitoring Environment: {'Termux (Mobile)' if IS_TERMUX else 'Desktop'}")
    print(f" Local SQLite Cache:    {LOCAL_DB}")
    print(f" Watchdog Status File:  {status_path}")
    print(f" Check Interval:        {interval_sec}s (Near-zero CPU/battery)")
    print("==================================================================")

    last_hash = ""
    last_count = 0

    while True:
        t0 = time.perf_counter()
        adb_bin = resolve_adb_bin()
        adb_target = resolve_adb_target()
        host_ip = adb_target.split(":")[0]

        adb_connected, did_reconnect, adb_target = ensure_adb_connected(adb_bin, adb_target)
        host_ip = adb_target.split(":")[0]
        if did_reconnect:
            reconnect_count += 1
            print(f"[{time.strftime('%X')}] 🔄 Auto-reconnected Wireless ADB to {adb_target}")

        termux_ssh_reachable = probe_termux_ssh(host_ip, 8022)

        contacts = fetch_contacts() if adb_connected or IS_TERMUX else []
        lookup_ms = (time.perf_counter() - t0) * 1000

        if contacts:
            current_hash = compute_contacts_hash(contacts)
            current_count = len(contacts)

            if current_hash != last_hash:
                print(
                    f"[{time.strftime('%X')}] 🔔 Contacts change detected! (Rows: {current_count}, Prev: {last_count}, Lookup: {lookup_ms:.1f}ms)"
                )
                upserted = upsert_local_sqlite(contacts)
                print(f"  💾 Upserted {upserted} records into local {LOCAL_DB.name}")

                rpc_url = discover_desktop_rpc()
                if rpc_url:
                    push_contacts_to_rpc(
                        rpc_url,
                        contacts,
                        source="termux_watchdog" if IS_TERMUX else "pc_watchdog",
                    )

                last_hash = current_hash
                last_count = current_count

        db_sha256 = compute_file_sha256(LOCAL_DB)
        if db_sha256 and db_sha256 != last_db_sha256:
            if adb_connected and push_db_to_termux(adb_bin, adb_target, LOCAL_DB):
                last_sync_at = datetime.now(timezone.utc).isoformat().replace("+00:00", "Z")
                last_db_sha256 = db_sha256
                print(f"[{time.strftime('%X')}] 📲 Synced {LOCAL_DB.name} (SHA-256 changed) to Termux")
            elif not last_db_sha256:
                last_db_sha256 = db_sha256

        write_watchdog_status(
            status_path,
            {
                "adb_connected": adb_connected,
                "adb_target": adb_target,
                "termux_ssh_reachable": termux_ssh_reachable,
                "contacts_sha256": db_sha256,
                "last_sync_at": last_sync_at,
                "reconnect_count": reconnect_count,
            },
        )

        if once:
            break

        time.sleep(interval_sec)


def main():
    parser = argparse.ArgumentParser(
        description="PihuX Instant Contact Watchdog & Auto-Sync Daemon"
    )
    parser.add_argument(
        "--interval",
        type=float,
        default=3.0,
        help="Polling interval in seconds (default: 3.0)",
    )
    parser.add_argument(
        "--once",
        action="store_true",
        help="Execute single check & sync, then exit",
    )
    args = parser.parse_args()

    run_watchdog_loop(interval_sec=args.interval, once=args.once)


if __name__ == "__main__":
    main()
