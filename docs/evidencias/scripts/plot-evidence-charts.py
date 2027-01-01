#!/usr/bin/env python3
"""Render the breaker-state and cache hit-rate charts from Prometheus exports.

Reads the query_range JSON files written by collect-round.sh and draws:
  1. breaker-state chart: circuit_breaker_state{partner="partner-flaky"} on the
     left axis and the raw counter
     sum by (partner, from, to) (circuit_breaker_transitions_total{partner="partner-flaky"})
     on the right axis, same time axis.
  2. cache hit-rate chart: the SAD hit-rate query per partner, plus the
     cumulative hit ratio as a supporting view of the cache warming up.

Each chart prints the PromQL query and the time window in the image, and the
same text is written next to it in <round>/charts.txt.

Usage:
  python3 docs/evidencias/scripts/plot-evidence-charts.py docs/evidencias/after-r2

Requires matplotlib (python3 -m pip install matplotlib).
"""

import json
import sys
from datetime import datetime
from pathlib import Path
from zoneinfo import ZoneInfo

import matplotlib

matplotlib.use("Agg")
import matplotlib.dates as mdates  # noqa: E402
import matplotlib.pyplot as plt  # noqa: E402

TZ = ZoneInfo("America/Sao_Paulo")


def load(path):
    data = json.loads(Path(path).read_text())
    if data.get("status") != "success":
        raise SystemExit(f"{path}: Prometheus status {data.get('status')}")
    series = []
    for item in data["data"]["result"]:
        metric = item.get("metric", {})
        points = [(datetime.fromtimestamp(float(t), TZ), float(v)) for t, v in item.get("values", []) if v not in ("NaN", "+Inf", "-Inf")]
        series.append((metric, points))
    return series


def query_text(folder, name):
    p = folder / f"prom-{name}.promql"
    return p.read_text().strip() if p.exists() else name


def label(metric, keys):
    return " ".join(f"{k}={metric[k]}" for k in keys if k in metric) or "series"


def footer(fig, lines):
    fig.text(0.01, 0.01, "\n".join(lines), fontsize=7, family="monospace", va="bottom")


def window(series_list):
    times = [t for series in series_list for _, pts in series for t, _ in pts]
    if not times:
        return "no samples"
    return f"{min(times):%Y-%m-%d %H:%M:%S} to {max(times):%H:%M:%S} America/Sao_Paulo, step 5s"


def breaker_chart(folder, notes):
    state = load(folder / "prom-breaker-state.json")
    trans = load(folder / "prom-breaker-transitions.json")
    fig, left = plt.subplots(figsize=(11, 6))
    right = left.twinx()
    for metric, pts in state:
        if pts:
            left.step([t for t, _ in pts], [v for _, v in pts], where="post", label="circuit_breaker_state", color="#1f4e79", linewidth=2)
    for metric, pts in trans:
        if pts:
            right.step([t for t, _ in pts], [v for _, v in pts], where="post", linestyle="--",
                       label=f"transitions {metric.get('from')}->{metric.get('to')}")
    left.set_yticks([0, 1, 2])
    left.set_yticklabels(["0 closed", "1 half_open", "2 open"])
    left.set_ylabel("circuit_breaker_state")
    right.set_ylabel("circuit_breaker_transitions_total (raw)")
    right.set_ylim(bottom=0)
    left.xaxis.set_major_formatter(mdates.DateFormatter("%H:%M:%S", tz=TZ))
    left.set_xlabel("time (America/Sao_Paulo)")
    handles = left.get_legend_handles_labels()[0] + right.get_legend_handles_labels()[0]
    labels = left.get_legend_handles_labels()[1] + right.get_legend_handles_labels()[1]
    left.legend(handles, labels, loc="upper left", fontsize=8)
    left.set_title("Breaker state over time, partner-flaky")
    lines = [
        "PromQL (left):  " + query_text(folder, "breaker-state"),
        "PromQL (right): " + query_text(folder, "breaker-transitions"),
        "Window: " + window([state, trans]) + ". Half-open lasts less than the 10 s export interval, so it shows through the transitions.",
    ]
    fig.tight_layout(rect=(0, 0.12, 1, 1))
    footer(fig, lines)
    out = folder / "breaker-state.png"
    fig.savefig(out, dpi=120)
    plt.close(fig)
    notes.append(f"{out.name}\n  " + "\n  ".join(lines))


def hit_rate_chart(folder, notes):
    rate = load(folder / "prom-cache-hit-rate.json")
    cumulative = load(folder / "prom-cache-hit-ratio-cumulative.json")
    fig, ax = plt.subplots(figsize=(11, 6))
    for metric, pts in rate:
        if pts:
            ax.plot([t for t, _ in pts], [v for _, v in pts], label=f"rate [5m] {metric.get('partner')}")
    for metric, pts in cumulative:
        if pts:
            ax.plot([t for t, _ in pts], [v for _, v in pts], linestyle=":", label=f"cumulative {metric.get('partner')}")
    ax.set_ylim(-0.02, 1.02)
    ax.set_ylabel("cache hit ratio")
    ax.xaxis.set_major_formatter(mdates.DateFormatter("%H:%M:%S", tz=TZ))
    ax.set_xlabel("time (America/Sao_Paulo)")
    ax.legend(loc="lower right", fontsize=8)
    ax.set_title("Cache hit rate by partner")
    lines = [
        "PromQL: " + query_text(folder, "cache-hit-rate"),
        "Support (cumulative): " + query_text(folder, "cache-hit-ratio-cumulative"),
        "Window: " + window([rate, cumulative]) + ". The value is a property of the standard load, not of production.",
    ]
    fig.tight_layout(rect=(0, 0.12, 1, 1))
    footer(fig, lines)
    out = folder / "cache-hit-rate.png"
    fig.savefig(out, dpi=120)
    plt.close(fig)
    notes.append(f"{out.name}\n  " + "\n  ".join(lines))


def main():
    if len(sys.argv) != 2:
        raise SystemExit("usage: plot-evidence-charts.py ROUND_DIR")
    folder = Path(sys.argv[1])
    notes = []
    breaker_chart(folder, notes)
    hit_rate_chart(folder, notes)
    (folder / "charts.txt").write_text("\n\n".join(notes) + "\n")
    print("\n\n".join(notes))


if __name__ == "__main__":
    main()
