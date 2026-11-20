#!/usr/bin/env python3
"""Builds dist/pihux-mobile-offline.zip containing only the offline mobile deployment assets.
"""

from __future__ import annotations

import os
import zipfile

ZIP_PATH = os.path.join("dist", "pihux-mobile-offline.zip")

ITEMS = [
    (os.path.join("dist", "pihux-termux-arm64"), "pihux", 0o755),
    (os.path.join("worker", "worker.py"), "worker/worker.py", 0o755),
    (os.path.join("recipes", "starter_recipes.json"), "recipes/starter_recipes.json", 0o644),
    ("setup_termux.sh", "setup_termux.sh", 0o755),
]


def main():
    if os.path.exists(ZIP_PATH):
        os.remove(ZIP_PATH)

    print(f"[*] Packaging {ZIP_PATH}...")
    with zipfile.ZipFile(ZIP_PATH, "w", compression=zipfile.ZIP_DEFLATED, compresslevel=9) as zf:
        for src, arcname, mode in ITEMS:
            if not os.path.exists(src):
                raise FileNotFoundError(f"Source file not found: {src}")

            with open(src, "rb") as f:
                data = f.read()

            zinfo = zipfile.ZipInfo(arcname)
            zinfo.date_time = (2026, 11, 20, 18, 54, 0)
            # Store Unix file permissions in upper 16 bits of external_attr
            zinfo.external_attr = (mode & 0xFFFF) << 16
            zinfo.compress_type = zipfile.ZIP_DEFLATED
            zf.writestr(zinfo, data)
            print(f"  -> Added {arcname:<30} ({len(data):>10} bytes) [perm: {oct(mode)}]")

    print("\n--- Verification of Zip Archive Content ---")
    with zipfile.ZipFile(ZIP_PATH, "r") as zf:
        entries = zf.infolist()
        for info in entries:
            perm = oct((info.external_attr >> 16) & 0o777)
            print(f"  [Entry] {info.filename:<30} {info.file_size:>10} bytes (raw) -> {info.compress_size:>10} bytes (deflated) [mode: {perm}]")

    print(f"\n[+] Total Zip Size: {os.path.getsize(ZIP_PATH):,} bytes")
    print(f"[+] Total Entries: {len(entries)}")
    assert len(entries) == 4, f"Expected exactly 4 entries, found {len(entries)}"
    print("[+] All verification checks passed cleanly!")


if __name__ == "__main__":
    main()
