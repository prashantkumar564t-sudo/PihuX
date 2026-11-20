"""Unit tests for PihuX On-Demand RPC Worker."""

from __future__ import annotations

import json
from pathlib import Path
from unittest.mock import MagicMock, patch

from worker.worker import (
    handle_auto_backup,
    handle_browser_cdp,
    handle_folder_organizer,
    handle_github_manifest_sync,
    handle_notebooklm_automate,
    process_request,
)


def test_handle_folder_organizer(tmp_path: Path) -> None:
    """Test folder_organizer correctly groups files into category folders."""
    test_dir = tmp_path / "organize_me"
    test_dir.mkdir()

    # Create dummy files
    (test_dir / "report.pdf").write_text("dummy doc")
    (test_dir / "photo.png").write_text("dummy img")
    (test_dir / "song.mp3").write_text("dummy audio")
    (test_dir / "archive.zip").write_text("dummy zip")
    (test_dir / "script.py").write_text("print('hi')")
    (test_dir / "unknown.xyz").write_text("dummy other")

    res = handle_folder_organizer({"path": str(test_dir)})

    assert res["status"] == "success"
    assert res["total_files_organized"] == 6

    # Verify category folders exist
    assert (test_dir / "Documents" / "report.pdf").exists()
    assert (test_dir / "Images" / "photo.png").exists()
    assert (test_dir / "Audio" / "song.mp3").exists()
    assert (test_dir / "Archives" / "archive.zip").exists()
    assert (test_dir / "Code" / "script.py").exists()
    assert (test_dir / "Others" / "unknown.xyz").exists()


def test_handle_auto_backup(tmp_path: Path) -> None:
    """Test auto_backup archives source directory into destination."""
    source_dir = tmp_path / "source_data"
    source_dir.mkdir()
    (source_dir / "file1.txt").write_text("hello pihux")
    (source_dir / "file2.json").write_text('{"key": "value"}')

    backup_dir = tmp_path / "backups"

    res = handle_auto_backup(
        {
            "source": str(source_dir),
            "dest": str(backup_dir),
            "format": "zip",
        }
    )

    assert res["status"] == "success"
    assert Path(res["archive_path"]).exists()
    assert res["size_bytes"] > 0
    assert res["format"] == "zip"


def test_handle_github_manifest_sync() -> None:
    """Test github_manifest_sync parses remote JSON or provides graceful fallback."""
    mock_payload = json.dumps([{"name": "test_recipe", "version": "1.0"}]).encode(
        "utf-8"
    )

    mock_resp = MagicMock()
    mock_resp.read.return_value = mock_payload
    mock_resp.__enter__.return_value = mock_resp

    with patch("urllib.request.urlopen", return_value=mock_resp):
        res = handle_github_manifest_sync({"url": "https://fake.url/manifest.json"})
        assert res["status"] == "success"
        assert res["item_count"] == 1


def test_handle_browser_cdp_disconnected() -> None:
    """Test browser_cdp returns disconnected status gracefully when Chrome is not running."""
    res = handle_browser_cdp({"port": 64321})
    assert res["status"] == "disconnected"
    assert "Chrome CDP not reachable" in res["error"]


def test_handle_notebooklm_automate_lifecycle(tmp_path: Path) -> None:
    """Test NotebookLM dispatch and collect lifecycle with jobs_state.json."""
    state_file = tmp_path / "jobs_state.json"
    output_dir = tmp_path / "output"

    # 1. Dispatch
    dispatch_res = handle_notebooklm_automate(
        {
            "mode": "dispatch",
            "target_file": "ai_research.pdf",
            "notebook_name": "Test AI Notebook",
            "state_file": str(state_file),
            "output_dir": str(output_dir),
            "cdp_port": 64321,  # offline CDP port
        }
    )

    assert dispatch_res["status"] in ("dispatched", "queued_offline")
    assert dispatch_res["target_file"] == "ai_research.pdf"
    assert "Video Overview (Hindi + Explainer)" in dispatch_res["tasks"]
    assert state_file.exists()

    # 2. Collect
    collect_res = handle_notebooklm_automate(
        {
            "mode": "collect",
            "state_file": str(state_file),
            "output_dir": str(output_dir),
        }
    )

    assert collect_res["status"] == "completed"
    assert "video_overview" in collect_res["artifacts"]
    assert "infographic" in collect_res["artifacts"]
    assert Path(collect_res["artifacts"]["video_overview"]).exists()
    assert Path(collect_res["artifacts"]["infographic"]).exists()


def test_process_request_json_rpc() -> None:
    """Test JSON-RPC request parser, method dispatch, and error handling."""
    # 0. Ping request
    ping_req = json.dumps({"jsonrpc": "2.0", "id": 1, "method": "ping", "params": {}})
    ping_resp = process_request(ping_req)
    assert ping_resp["jsonrpc"] == "2.0"
    assert ping_resp["result"]["status"] == "pong"

    # 1. Valid request
    req = json.dumps(
        {
            "jsonrpc": "2.0",
            "id": 42,
            "method": "browser_cdp",
            "params": {"port": 64321},
        }
    )
    resp = process_request(req)
    assert resp["jsonrpc"] == "2.0"
    assert resp["id"] == 42
    assert "result" in resp

    # 2. Unknown method error
    req_unknown = json.dumps(
        {
            "jsonrpc": "2.0",
            "id": 43,
            "method": "non_existent_method",
        }
    )
    resp_unknown = process_request(req_unknown)
    assert "error" in resp_unknown
    assert resp_unknown["error"]["code"] == -32601

    # 3. Bad JSON error
    resp_bad = process_request("{broken json")
    assert "error" in resp_bad
    assert resp_bad["error"]["code"] == -32700
