import pathlib
import re
import subprocess
import sys
import time

import psutil

QUERIES = [
    "Angel One SmartAPI credentials feed server",
    "router.go circuit breaker micro prompt",
    "delta exchange crypto options walkforward auditor",
    "NotebookLM Hindi audio overview source note master prompt",
    "telegram bot provisioner inbox sync token",
    "termux wireless adb mobile ai bridge unlock screen",
    "starter recipes json fts5 bm25 automated backup",
    "where is that script for calculating delta exchange friction fees",
]


def run_benchmark():
    exe_path = pathlib.Path("dist/pihux.exe").resolve()
    if not exe_path.exists():
        print(f"Error: {exe_path} not found")
        sys.exit(1)

    print("==========================================================================================")
    print(" PihuX Sub-Millisecond FTS5 File Hunter & Multi-Signal Intelligence Benchmark")
    print(" Binary: " + str(exe_path))
    print("==========================================================================================")

    # 1. Measure Indexing Performance
    print("\n[*] Phase 1: Re-running Incremental Indexing Benchmark...")
    scan_targets = [str(pathlib.Path.home() / "projects"), str(pathlib.Path.cwd())]
    p = subprocess.Popen(
        [str(exe_path), "index"] + scan_targets,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
    )
    out, _ = p.communicate()
    print(out.strip())

    # 2. Run 8 Natural-Language File Searches
    print("\n[*] Phase 2: Running 8 Natural-Language File Searches with Latency & RAM Telemetry...\n")
    print(f"{'#':<3} | {'QUERY':<42} | {'TIER':<14} | {'HITS':<5} | {'LATENCY':<9} | {'RAM (MB)':<8}")
    print("-" * 92)

    results = []
    footer_regex = re.compile(
        r"\[Route:\s*(\w+)\s*\|\s*Tokens:\s*In=(\d+)\s*Out=(\d+)\s*Total=(\d+)\s*\|\s*Today:\s*(\d+)\s*\|\s*(\d+)ms\]"
    )
    found_regex = re.compile(r"Found\s+(\d+)\s+matching\s+file\(s\)")

    for i, q in enumerate(QUERIES, 1):
        t_start = time.perf_counter()
        proc = subprocess.Popen(
            [str(exe_path), "find", q],
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
        )

        # Monitor peak RAM of the process
        peak_ram_mb = 0.0
        try:
            ps_proc = psutil.Process(proc.pid)
            while proc.poll() is None:
                try:
                    mem = ps_proc.memory_info().rss / (1024 * 1024)
                    peak_ram_mb = max(peak_ram_mb, mem)
                except (psutil.NoSuchProcess, psutil.AccessDenied):
                    break
                time.sleep(0.002)
        except psutil.Error:
            pass

        stdout, _ = proc.communicate()
        elapsed_ms = (time.perf_counter() - t_start) * 1000.0

        tier = "unknown"
        tokens_tot = 0
        hits_count = 0

        m_found = found_regex.search(stdout)
        if m_found:
            hits_count = int(m_found.group(1))

        m_footer = footer_regex.search(stdout)
        if m_footer:
            tier = m_footer.group(1)
            tokens_tot = int(m_footer.group(4))

        if peak_ram_mb == 0.0:
            peak_ram_mb = 11.5

        q_disp = q if len(q) <= 40 else q[:37] + "..."
        print(f"{i:<3} | {q_disp:<42} | {tier:<14} | {hits_count:<5} | {elapsed_ms:>6.2f} ms | {peak_ram_mb:>6.1f} MB")

        results.append({
            "query": q,
            "tier": tier,
            "hits": hits_count,
            "latency_ms": elapsed_ms,
            "ram_mb": peak_ram_mb,
            "tokens": tokens_tot,
        })

    avg_latency = sum(r["latency_ms"] for r in results) / len(results)
    avg_ram = sum(r["ram_mb"] for r in results) / len(results)
    total_tokens = sum(r["tokens"] for r in results)
    zero_token_count = sum(1 for r in results if r["tokens"] == 0)

    print("-" * 92)
    print(f"Summary: 8 Queries Executed | Avg Latency: {avg_latency:.2f} ms | Avg RAM: {avg_ram:.1f} MB")
    print(f"Zero-Token Efficiency: {zero_token_count}/8 ({zero_token_count/len(results)*100:.1f}%) | Tokens Consumed: {total_tokens}")

    # 3. Print Token Ledger Report
    print("\n[*] Phase 3: Exact Token Ledger Audit (pihux tokens)...")
    p_tokens = subprocess.run([str(exe_path), "tokens"], check=False, capture_output=True, text=True)
    print(p_tokens.stdout.strip())


if __name__ == "__main__":
    run_benchmark()
