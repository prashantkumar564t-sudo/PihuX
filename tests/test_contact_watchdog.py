import json
import sys
from pathlib import Path
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parent.parent / "scripts"))
import contact_watchdog as cw


def test_watchdog_once_writes_status_and_skips_unchanged_hash(tmp_path, monkeypatch):
    db_file = tmp_path / "contacts_master.db"
    db_file.write_bytes(b"sqlite-test-payload")
    status_file = tmp_path / "watchdog_status.json"

    monkeypatch.setenv("PIHUX_WATCHDOG_STATUS_FILE", str(status_file))
    monkeypatch.setattr(cw, "LOCAL_DB", db_file)
    monkeypatch.setattr(cw, "IS_TERMUX", False)

    push_calls = []

    def fake_push(adb_bin, target, db_path):
        push_calls.append((adb_bin, target, str(db_path)))
        return True

    with (
        patch.object(cw, "resolve_adb_bin", return_value="adb.exe"),
        patch.object(cw, "resolve_adb_target", return_value="10.234.123.210:5555"),
        patch.object(cw, "ensure_adb_connected", return_value=(True, True)),
        patch.object(cw, "probe_termux_ssh", return_value=True),
        patch.object(cw, "fetch_contacts", return_value=[]),
        patch.object(cw, "push_db_to_termux", side_effect=fake_push),
    ):
        cw.run_watchdog_loop(interval_sec=0.1, once=True)

    assert status_file.is_file()
    data = json.loads(status_file.read_text(encoding="utf-8"))
    assert data["adb_connected"] is True
    assert data["adb_target"] == "10.234.123.210:5555"
    assert data["termux_ssh_reachable"] is True
    assert data["contacts_sha256"] == cw.compute_file_sha256(db_file)
    assert data["last_sync_at"] != ""
    assert data["reconnect_count"] == 1
    assert len(push_calls) == 1

    # Second pass with identical hash must NOT push again
    with (
        patch.object(cw, "resolve_adb_bin", return_value="adb.exe"),
        patch.object(cw, "resolve_adb_target", return_value="10.234.123.210:5555"),
        patch.object(cw, "ensure_adb_connected", return_value=(True, False)),
        patch.object(cw, "probe_termux_ssh", return_value=False),
        patch.object(cw, "fetch_contacts", return_value=[]),
        patch.object(cw, "push_db_to_termux", side_effect=fake_push),
    ):
        cw.run_watchdog_loop(interval_sec=0.1, once=True)

    assert len(push_calls) == 1
    data2 = json.loads(status_file.read_text(encoding="utf-8"))
    assert data2["termux_ssh_reachable"] is False
    assert data2["reconnect_count"] == 1
