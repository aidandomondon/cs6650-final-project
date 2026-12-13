"""Turn the experiment CSVs in this folder into charts (PNG, same folder).

    python3 charts.py

Each chart is skipped if its CSV is missing. Only needs matplotlib.
"""
import csv
import os
import statistics
from collections import defaultdict

import matplotlib

matplotlib.use("Agg")
import matplotlib.pyplot as plt

HERE = os.path.dirname(os.path.abspath(__file__))


def rows(name):
    path = os.path.join(HERE, name)
    if not os.path.exists(path):
        print("skip (no file):", name)
        return None
    with open(path) as f:
        return list(csv.DictReader(f))


def by(data, key, value):
    """Group a value column by a key column -> {key: [values]} (keys sorted as numbers)."""
    out = defaultdict(list)
    for r in data:
        out[float(r[key])].append(float(r[value]))
    return dict(sorted(out.items()))


def line(ax, groups, label, **kw):
    xs = list(groups)
    med = [statistics.median(v) for v in groups.values()]
    lo = [m - min(v) for m, v in zip(med, groups.values())]
    hi = [max(v) - m for m, v in zip(med, groups.values())]
    ax.errorbar(xs, med, yerr=[lo, hi], marker="o", capsize=3, label=label, **kw)


def target(ax, y, text):
    ax.axhline(y, color="gray", linestyle="--", linewidth=1)
    ax.text(ax.get_xlim()[0], y, " " + text, va="bottom", color="gray", fontsize=8)


def save(fig, name):
    fig.tight_layout()
    fig.savefig(os.path.join(HERE, name), dpi=150)
    plt.close(fig)
    print("wrote", name)


def catchup():
    data = rows("catchup.csv")
    if not data:
        return
    fig, ax = plt.subplots(figsize=(6, 4))
    line(ax, by(data, "ops", "network_ms"), "relay catch-up (network)")
    line(ax, by(data, "ops", "apply_ms"), "client apply (fsync per op, macOS)")
    ax.set_xscale("log")
    ax.set_yscale("log")
    target(ax, 1000, "target 1 s")
    ax.set_xlabel("strokes missed while offline")
    ax.set_ylabel("time (ms), median with min-max")
    ax.set_title("Catch-up after reconnect (AWS relay)")
    ax.legend(fontsize=8)
    save(fig, "catchup.png")


def fanout():
    fig, ax = plt.subplots(figsize=(6, 4))
    drew = False
    for name, label in [("fanout_all.csv", "every client draws"), ("fanout_one.csv", "one client draws")]:
        data = rows(name)
        if not data:
            continue
        line(ax, by(data, "clients", "p99_ms"), f"p99, {label}")
        line(ax, by(data, "clients", "p50_ms"), f"p50, {label}", linestyle=":")
        drew = True
    if not drew:
        plt.close(fig)
        return
    ax.set_yscale("log")
    target(ax, 200, "target p99 200 ms")
    ax.set_xlabel("connected clients")
    ax.set_ylabel("stroke delivery latency (ms)")
    ax.set_title("Delivery latency vs clients (one AWS relay)")
    ax.legend(fontsize=8)
    save(fig, "fanout.png")


def partition():
    data = rows("partition.csv")
    if not data:
        return
    fig, (a, b) = plt.subplots(1, 2, figsize=(10, 4), sharey=True)
    durs = sorted({float(r["partition_s"]) for r in data})
    backlogs = sorted({float(r["backlog_per_side"]) for r in data})
    # Left: recovery vs backlog, at the most common partition length.
    d0 = max(durs, key=lambda d: sum(float(r["partition_s"]) == d for r in data))
    line(a, by([r for r in data if float(r["partition_s"]) == d0], "backlog_per_side", "recovery_ms"),
         f"{d0:g} s partition")
    a.set_xscale("log")
    a.set_ylim(0, 6000)
    a.axhline(5000, color="gray", linestyle="--", linewidth=1)
    a.text(a.get_xlim()[0], 5000, " client retry backoff cap (5 s)", va="bottom", color="gray", fontsize=8)
    a.set_xlabel("strokes drawn per side while partitioned")
    a.set_ylabel("time to converge after heal (ms)")
    a.set_title("Recovery vs backlog")
    a.legend(fontsize=8)
    # Right: recovery vs partition length, at the most common backlog.
    b0 = max(backlogs, key=lambda x: sum(float(r["backlog_per_side"]) == x for r in data))
    line(b, by([r for r in data if float(r["backlog_per_side"]) == b0], "partition_s", "recovery_ms"),
         f"{b0:g} strokes per side")
    b.set_xlabel("partition length (s)")
    b.set_title("Recovery vs partition length")
    b.legend(fontsize=8)
    save(fig, "partition.png")


def relay_size():
    small = rows("fanout_cpu512.csv")
    big = (rows("fanout_cpu2048.csv") or []) + (rows("fanout_cpu2048_300.csv") or [])
    if not small or not big:
        return
    fig, ax = plt.subplots(figsize=(6, 4))
    line(ax, by(small, "clients", "p99_ms"), "p99, 0.5 vCPU relay")
    line(ax, by(big, "clients", "p99_ms"), "p99, 2 vCPU relay")
    line(ax, by(small, "clients", "p50_ms"), "p50, 0.5 vCPU relay", linestyle=":")
    line(ax, by(big, "clients", "p50_ms"), "p50, 2 vCPU relay", linestyle=":")
    ax.set_yscale("log")
    target(ax, 200, "target p99 200 ms")
    ax.set_xlabel("connected clients (every client draws 1 stroke/s)")
    ax.set_ylabel("stroke delivery latency (ms)")
    ax.set_title("Bigger relay: 0.5 vCPU vs 2 vCPU (AWS)")
    ax.legend(fontsize=8)
    save(fig, "relay_size.png")


if __name__ == "__main__":
    catchup()
    fanout()
    partition()
    relay_size()
