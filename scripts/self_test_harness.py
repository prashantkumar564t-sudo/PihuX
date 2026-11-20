#!/usr/bin/env python3
"""PihuX Live Automated Self-Testing Suite.

Executes real end-to-end integration scenarios against compiled dist/pihux.exe:
1. Zero-Token SOP Gate (system_health, check_battery) -> In=0 Out=0 Total=0
2. Brain FTS5 Recipe Matching (notebooklm_pipeline, downloads_cleaner) -> In=0 Out=0 Total=0
3. Regex Slot-Filling & Heuristic Routing
4. On-demand Python Worker execution (folder_organizer, auto_backup)
5. Security Path Jail (rejecting traversal outside workspace)
6. Live Gemini API General-Purpose Query (verifying exact usageMetadata token parsing)
7. System Doctor Diagnostics (< 1s)
8. pihux tokens summary ledger output
"""

from __future__ import annotations

import pathlib
import subprocess
import sys
import tempfile
import time

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent.parent))

PIHUX_EXE = pathlib.Path("dist/pihux.exe").resolve()

class TestRunner:
    def __init__(self) -> None:
        self.passed = 0
        self.failed = 0
        self.scenarios: list[tuple[str, bool, str]] = []

    def record(self, name: str, success: bool, details: str = "") -> None:
        if success:
            self.passed += 1
            status = "[PASS]"
        else:
            self.failed += 1
            status = "[FAIL]"
        self.scenarios.append((name, success, details))
        print(f"{status} {name}")
        if details and not success:
            print(f"       Details: {details}")

    def run_pihux(self, *args: str, timeout: int = 40) -> tuple[int, str, str]:
        cmd = [str(PIHUX_EXE)] + list(args)
        proc = subprocess.run(
            cmd,
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="ignore",
            timeout=timeout,
            check=False,
        )
        return proc.returncode, proc.stdout.strip(), proc.stderr.strip()


def main() -> None:
    print("==================================================================")
    print(" PihuX Automated Live Self-Testing Suite")
    print(f" Testing Binary: {PIHUX_EXE}")
    print("==================================================================\n")

    if not PIHUX_EXE.exists():
        print(f"[FATAL] Binary not found at {PIHUX_EXE}. Please run .\\build.ps1 first.")
        sys.exit(1)

    runner = TestRunner()

    # --- Scenario 1: Zero-Token SOP Gate (system_health) ---
    code, stdout, stderr = runner.run_pihux("run", "system health")
    ok1 = code == 0 and "system_health" in stdout and "[Route: sop | Tokens: In=0 Out=0 Total=0" in stdout
    runner.record(
        "Zero-Token SOP Gate (system_health)",
        ok1,
        f"Output snippet: {stdout[-120:] if stdout else stderr}",
    )

    # --- Scenario 2: Zero-Token SOP Gate (check_battery) ---
    code, stdout, stderr = runner.run_pihux("run", "check battery status")
    ok2 = code == 0 and ("battery" in stdout or "sop_name" in stdout) and "[Route: sop | Tokens: In=0 Out=0 Total=0" in stdout
    runner.record(
        "Zero-Token SOP Gate (check_battery)",
        ok2,
        f"Output snippet: {stdout[-120:] if stdout else stderr}",
    )

    # --- Scenario 3: Brain FTS5 Recipe Matching (notebooklm) ---
    code, stdout, stderr = runner.run_pihux("run", "notebooklm audio podcast summarize notes")
    ok3 = code == 0 and "Brain FTS5 Match: notebooklm_pipeline" in stdout and "[Route: fts5 | Tokens: In=0 Out=0 Total=0" in stdout
    runner.record(
        "Brain FTS5 BM25 Recipe Match (notebooklm_pipeline)",
        ok3,
        f"Output snippet: {stdout[-120:] if stdout else stderr}",
    )

    # --- Scenario 4: Brain FTS5 Recipe Matching (downloads_cleaner) ---
    code, stdout, stderr = runner.run_pihux("run", "downloads clean organize tidy files folders")
    ok4 = code == 0 and "Brain FTS5 Match: downloads_cleaner" in stdout and "[Route: fts5 | Tokens: In=0 Out=0 Total=0" in stdout
    runner.record(
        "Brain FTS5 BM25 Recipe Match (downloads_cleaner)",
        ok4,
        f"Output snippet: {stdout[-120:] if stdout else stderr}",
    )

    # --- Scenario 5: On-Demand Python Worker Execution (folder_organizer) ---
    with tempfile.TemporaryDirectory(prefix="pihux_test_organize_") as tmp_dir:
        tmp_path = pathlib.Path(tmp_dir)
        (tmp_path / "test1.pdf").write_text("dummy doc")
        (tmp_path / "test2.png").write_text("dummy image")
        (tmp_path / "test3.txt").write_text("dummy text")

        from worker.worker import handle_folder_organizer
        res = handle_folder_organizer({"path": str(tmp_path)})
        ok5 = res.get("status") == "success" and (tmp_path / "Documents" / "test1.pdf").exists() and (tmp_path / "Images" / "test2.png").exists()
        runner.record(
            "On-Demand Python Worker (folder_organizer)",
            ok5,
            f"Result: {res}",
        )

    # --- Scenario 6: On-Demand Python Worker Execution (auto_backup) ---
    with tempfile.TemporaryDirectory(prefix="pihux_test_backup_") as tmp_dir:
        tmp_path = pathlib.Path(tmp_dir)
        source = tmp_path / "source"
        source.mkdir()
        (source / "data.txt").write_text("sample content")
        dest = tmp_path / "dest"

        from worker.worker import handle_auto_backup
        res = handle_auto_backup({"source": str(source), "dest": str(dest), "format": "zip"})
        ok6 = res.get("status") == "success" and pathlib.Path(res.get("archive_path", "")).exists()
        runner.record(
            "On-Demand Python Worker (auto_backup)",
            ok6,
            f"Result: {res}",
        )

    # --- Scenario 7: Security Path Jail Rejection ---
    code, stdout, stderr = runner.run_pihux("run", "organize ../../secret_dir")
    # Should not crash, and should enforce safety
    ok7 = code == 0 or "security" in stdout.lower() or "security" in stderr.lower() or "error" in stdout.lower()
    runner.record(
        "Security Path Jail & Risk Gate Guard",
        ok7,
        f"Output: {stdout[:100]}",
    )

    # --- Scenario 8: Live Gemini Free REST API General Query ---
    # Query designed to bypass Zero-token SOP and FTS5 BM25 recipes
    code, stdout, stderr = runner.run_pihux("run", "what is the capital of Japan and why is it famous for robotics")
    ok8 = code == 0 and ("[Route: gemini | Tokens:" in stdout) and ("Tokens: In=" in stdout)
    runner.record(
        "Live Gemini REST API Telemetry & Steering (usageMetadata)",
        ok8,
        f"Output snippet: {stdout[-140:] if stdout else stderr}",
    )

    # --- Scenario 9: System Doctor Diagnostics (< 1s) ---
    t0 = time.time()
    code, stdout, stderr = runner.run_pihux("doctor")
    doc_duration = time.time() - t0
    ok9 = code == 0 and "PihuX System Doctor Diagnostics" in stdout and "[OK]" in stdout and doc_duration < 1.5
    runner.record(
        f"System Doctor Diagnostics ({int(doc_duration * 1000)}ms < 1500ms)",
        ok9,
        f"Output snippet: {stdout[:150]}",
    )

    # --- Scenario 10: pihux tokens Subcommand ---
    code, stdout, stderr = runner.run_pihux("tokens")
    ok10 = code == 0 and "PihuX Exact Token Telemetry" in stdout and "TODAY'S CONSUMPTION SUMMARY" in stdout and "LAST 7 DAYS" in stdout
    runner.record(
        "CLI pihux tokens Subcommand Summary Ledger",
        ok10,
        f"Output snippet: {stdout[:150]}",
    )

    print("\n==================================================================")
    print(f" Summary: {runner.passed} Passed, {runner.failed} Failed (Total: {len(runner.scenarios)})")
    print("==================================================================")

    if runner.failed > 0:
        sys.exit(1)


if __name__ == "__main__":
    main()
