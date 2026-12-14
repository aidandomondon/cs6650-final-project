"""One-slide project timeline (Gantt) for the Project Management deliverable.

Dates come from the git history of the merged branch. Bars span from a
component's first commit date to its last in that phase, so real work began a
little earlier than the bars show.

    python docs/make_timeline.py      # writes docs/project-timeline.png and .pdf
"""
from datetime import date, timedelta

import matplotlib

matplotlib.use("Agg")
import matplotlib.dates as mdates
import matplotlib.pyplot as plt
from matplotlib.patches import Patch

# (lane, start, end, label, colour key)
BARS = [
    ("Aidan\nCRDT core", date(2026, 11, 22), date(2026, 11, 25), "v1 + tests", "crdt"),
    ("Aidan\nCRDT core", date(2026, 11, 27), date(2026, 12, 1), "v2 rewrite", "crdt"),
    ("Aidan\nCRDT core", date(2026, 12, 7), date(2026, 12, 8), "v3 design", "crdt"),
    ("Sharvari\nRelay + AWS", date(2026, 12, 3), date(2026, 12, 4), "protocol,\nstore, Gin", "relay"),
    ("Sharvari\nRelay + AWS", date(2026, 12, 9), date(2026, 12, 10), "Terraform,\nfinish", "relay"),
    ("Sharvari\nRelay + AWS", date(2026, 12, 13), date(2026, 12, 14), "merge", "relay"),
    ("Shraavya\nReplica client", date(2026, 12, 4), date(2026, 12, 5), "client,\nlog, CLI", "client"),
    ("Shraavya\nReplica client", date(2026, 12, 7), date(2026, 12, 8), "UI, lock,\ncrdt, demo", "client"),
    ("Shraavya\nReplica client", date(2026, 12, 13), date(2026, 12, 14), "test +\nAWS", "client"),
    ("Trisha\nTesting + metrics", date(2026, 12, 11), date(2026, 12, 12), "sim, exps,\nresults", "test"),
]
LANES = ["Aidan\nCRDT core", "Sharvari\nRelay + AWS", "Shraavya\nReplica client", "Trisha\nTesting + metrics"]
COLOURS = {"crdt": "#4C78A8", "relay": "#F58518", "client": "#54A24B", "test": "#B279A2"}

MILESTONES = [
    (date(2026, 12, 7), "Team meeting:\nnew CRDT design"),
    (date(2026, 12, 13), "All branches merged;\nPR to main"),
]

PROBLEMS = [
    "1  Contract had no stroke IDs, so the core\n    could not dedupe or ack. Fix: adapter layer.",
    "2  Two replicas with one ID corrupted a log.\n    Fix: process lock, torn-tail recovery.",
    "3  Progress report lost 3 marks: workloads\n    and results were drafted, not submitted.",
    "4  Nobody owned the sync client until\n    Dec 13. Fix: write owners on the diagram.",
    "5  Experiments found per-op fsync in catch-up\n    (3.2 s per 1,000 ops) and relay CPU limit.",
]


def build():
    fig = plt.figure(figsize=(13.33, 7.5))
    ax = fig.add_axes([0.135, 0.27, 0.565, 0.53])

    for i, lane in enumerate(LANES):
        y = len(LANES) - 1 - i
        if i % 2 == 0:
            ax.axhspan(y - 0.5, y + 0.5, color="#F4F4F4", zorder=0)

    for lane, start, end, label, key in BARS:
        y = len(LANES) - 1 - LANES.index(lane)
        ax.barh(y, (end - start).days, left=mdates.date2num(start), height=0.52,
                color=COLOURS[key], edgecolor="white", zorder=3)
        mid = mdates.date2num(start) + (end - start).days / 2
        ax.text(mid, y + 0.34, label, ha="center", va="bottom", fontsize=8, color="#222", zorder=4,
                bbox=dict(boxstyle="square,pad=0.15", fc="white", ec="none", alpha=0.9))

    for d, text in MILESTONES:
        x = mdates.date2num(d) + 0.5
        ax.axvline(x, color="#C0392B", lw=1.4, ls="--", zorder=2)
        ax.text(x - 0.15, len(LANES) - 0.45, text, color="#C0392B", fontsize=8.5, ha="right",
                va="bottom", fontweight="bold")

    ax.set_yticks(range(len(LANES)))
    ax.set_yticklabels(list(reversed(LANES)), fontsize=10.5)
    ax.set_ylim(-0.5, len(LANES) + 0.05)
    ax.set_xlim(mdates.date2num(date(2026, 11, 21)), mdates.date2num(date(2026, 12, 15)))
    ax.xaxis.set_major_locator(mdates.DayLocator(interval=3))
    ax.xaxis.set_major_formatter(mdates.DateFormatter("%b %d"))
    ax.tick_params(axis="x", labelsize=9)
    ax.grid(axis="x", color="#DDD", zorder=1)
    for s in ("top", "right", "left"):
        ax.spines[s].set_visible(False)
    ax.tick_params(axis="y", length=0)

    fig.text(0.04, 0.92, "Project timeline: offline-first collaborative whiteboard", fontsize=21, fontweight="bold")
    fig.text(0.04, 0.875, "Four components, one contract between each pair. Bars show when each phase was committed (git history, Nov 22 to Dec 13).",
             fontsize=11, color="#444")

    fig.text(0.73, 0.78, "Problems along the way", fontsize=13, fontweight="bold")
    y = 0.74
    for p in PROBLEMS:
        fig.text(0.73, y, p, fontsize=9.2, va="top", color="#222", linespacing=1.25)
        y -= 0.105

    fig.text(0.04, 0.185, "How the design changed", fontsize=11.5, fontweight="bold")
    fig.text(0.04, 0.16,
             "CRDT: merging pixel grids  →  immutable strokes ordered by Lamport timestamp.     "
             "Relay: in-memory store  →  DynamoDB with restart recovery, deployed on AWS Fargate.\n"
             "Client: log and sync loop  →  crash-safe log, process lock, browser canvas, scripted end-to-end demo.     "
             "Testing: 10,000-trial convergence simulator, load and partition experiments.",
             fontsize=9.2, va="top", color="#222", linespacing=1.5)

    handles = [Patch(color=COLOURS[k], label=l) for k, l in
               [("crdt", "CRDT core"), ("relay", "Relay and AWS"), ("client", "Replica client"), ("test", "Testing and metrics")]]
    fig.legend(handles=handles, loc="lower right", ncol=4, frameon=False, fontsize=9, bbox_to_anchor=(0.97, 0.01))
    fig.text(0.04, 0.025, "Source: git log of branch merging-all-code. Real work began before each bar's first commit.",
             fontsize=8, color="#777")
    return fig


if __name__ == "__main__":
    import pathlib

    out = pathlib.Path(__file__).parent
    fig = build()
    fig.savefig(out / "project-timeline.png", dpi=170)
    fig.savefig(out / "project-timeline.pdf")
    print("wrote", out / "project-timeline.png")
