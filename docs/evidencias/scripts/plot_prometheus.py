#!/usr/bin/env python3
"""Render the POST /quotes latency charts for one measurement stage.

Reads the Prometheus query_range exports and the loadgen report from an
evidence directory. All stages use the same fixed y-axis
(0-12 seconds) so that the "before" and "after" charts can be compared.

Usage (from the repository root):
    python3 docs/evidencias/scripts/plot_prometheus.py docs/evidencias/baseline \
        --loadgen make-down-and-reproduce-before.txt \
        --title "Baseline (stage 1, 'before')" \
        --start 1798730130 --end 1798730340 \
        --captured "about 12:17:21"

Requires matplotlib (python3 -m pip install matplotlib).
"""

import argparse
import datetime as dt
import json
import math
import re
import sys
import textwrap
from pathlib import Path
from zoneinfo import ZoneInfo

import matplotlib

matplotlib.use("Agg")
import matplotlib.dates as mdates  # noqa: E402
import matplotlib.pyplot as plt  # noqa: E402

TZ = ZoneInfo("America/Sao_Paulo")
Y_MIN, Y_MAX = 0, 12
QUERY = (
    "histogram_quantile({p}, sum by (le) (rate("
    'http_server_request_duration_seconds_bucket{{http_route="/quotes",'
    'http_request_method="POST"}}[5m])))'
)
SERIES = [
    ("0.50", "p50", "prometheus-p50-post-quotes.json", "#2c7fb8"),
    ("0.95", "p95", "prometheus-p95-post-quotes.json", "#c0392b"),
    ("0.99", "p99", "prometheus-p99-post-quotes.json", "#6a3d9a"),
]
PHASE = re.compile(
    r"^(baseline|load) — (\d+) requests, (\d+) in flight, "
    r"(\d{2}:\d{2}:\d{2}) UTC to (\d{2}:\d{2}:\d{2}) UTC",
    re.MULTILINE,
)


def instant(value):
    """Parse a Unix timestamp or an ISO 8601 date-time with a UTC offset."""
    try:
        return dt.datetime.fromtimestamp(float(value), dt.timezone.utc)
    except ValueError:
        parsed = dt.datetime.fromisoformat(value)
        if parsed.tzinfo is None:
            raise argparse.ArgumentTypeError(f"time zone offset required: {value}")
        return parsed


def load_series(path):
    data = json.loads(path.read_text())
    if data.get("status") != "success":
        sys.exit(f"{path}: Prometheus response is not successful")
    result = data["data"]["result"]
    if len(result) != 1:
        sys.exit(f"{path}: expected one series, found {len(result)}")
    xs, ys = [], []
    for t, v in result[0]["values"]:
        y = float(v)
        if math.isfinite(y) and not (Y_MIN <= y <= Y_MAX):
            sys.exit(f"{path}: value {y} s is outside the fixed axis {Y_MIN}-{Y_MAX} s")
        xs.append(dt.datetime.fromtimestamp(t, TZ))
        ys.append(y)
    return xs, ys


def load_phases(path, start):
    text = path.read_text(errors="replace")
    phases = []
    for name, requests, concurrency, begin, end in PHASE.findall(text):
        times = []
        day = start.astimezone(dt.timezone.utc).date()
        for clock in (begin, end):
            t = dt.datetime.combine(
                day, dt.time.fromisoformat(clock), tzinfo=dt.timezone.utc
            )
            # Handle a run that crosses midnight UTC.
            while times and t < times[-1]:
                t += dt.timedelta(days=1)
            while not times and t < start - dt.timedelta(hours=1):
                t += dt.timedelta(days=1)
            times.append(t)
            day = t.date()
        phases.append((name, requests, concurrency, times[0], times[1]))
    if not phases:
        sys.exit(f"{path}: no loadgen phase found")
    return phases


def render(args, directory, phases, series, filename, heading):
    fig, ax = plt.subplots(figsize=(12, 7))
    colors = {"baseline": "#cfe8ff", "load": "#ffe0b3"}
    for name, requests, concurrency, begin, end in phases:
        ax.axvspan(
            begin,
            end,
            color=colors[name],
            alpha=0.6,
            label=f"{name} phase ({requests} requests, {concurrency} in flight)",
        )
    for p, label, color in series:
        xs, ys = load_series(directory / f"prometheus-{label}-post-quotes.json")
        ax.plot(xs, ys, marker="o", ms=3, color=color, label=f"{label} POST /quotes (server-side)")

    ax.set_xlim(args.start, args.end)
    ax.set_ylim(Y_MIN, Y_MAX)
    ax.set_yticks(range(Y_MIN, Y_MAX + 1))
    ax.xaxis.set_major_formatter(mdates.DateFormatter("%H:%M:%S", tz=TZ))
    ax.set_xlabel("time (America/Sao_Paulo, UTC-3)")
    ax.set_ylabel("latency (seconds)")
    ax.grid(True, alpha=0.3)
    ax.legend(loc="upper left", fontsize=8)

    start_local, end_local = args.start.astimezone(TZ), args.end.astimezone(TZ)
    start_utc = args.start.astimezone(dt.timezone.utc)
    end_utc = args.end.astimezone(dt.timezone.utc)
    queries = "\n".join("PromQL: " + QUERY.format(p=p) for p, _, _ in series)
    fig.suptitle(f"{args.title}: {heading} latency of POST /quotes", fontsize=12, y=0.98)

    notes = [
        f"Window: {start_local:%Y-%m-%d %H:%M:%S} to {end_local:%Y-%m-%d %H:%M:%S} "
        f"America/Sao_Paulo ({start_utc:%H:%M:%S} to {end_utc:%H:%M:%S} UTC), "
        "step 5s, range [5m]. Fixed y-axis: 0-12 s, the same for every measurement stage.",
        "The [5m] range includes the baseline requests together with the load requests. "
        "Prometheus measures on the server; the loadgen report measures on the client.",
        "The API exports metrics every 10 s and Prometheus scrapes every 5 s, "
        "so the chart lags behind the requests.",
    ]
    if args.captured:
        notes.append(
            f"Exported at {args.captured} (America/Sao_Paulo) while the stack was up. "
            "Evaluation points after the export time may repeat the last scraped sample."
        )
    fig.subplots_adjust(left=0.07, right=0.98, top=0.93, bottom=0.25 + 0.025 * len(series))

    y = ax.get_position().y0 - 0.085
    fig.text(0.02, y, queries, fontsize=8, family="monospace", va="top")
    wrapped = []
    for note in notes:
        wrapped.extend(textwrap.wrap(note, width=185))
    fig.text(
        0.02,
        y - 0.023 * len(series) - 0.015,
        "\n".join(wrapped),
        fontsize=8,
        va="top",
    )
    out = directory / filename
    fig.savefig(out, dpi=130)
    plt.close(fig)
    print(out)


def main():
    parser = argparse.ArgumentParser(
        description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter
    )
    parser.add_argument("directory", type=Path, help="evidence directory containing the JSON exports")
    parser.add_argument(
        "--loadgen",
        type=Path,
        required=True,
        help="loadgen output; relative paths are resolved inside the evidence directory",
    )
    parser.add_argument("--title", required=True, help="stage name used in the chart titles")
    parser.add_argument("--start", type=instant, required=True, help="window start")
    parser.add_argument("--end", type=instant, required=True, help="window end")
    parser.add_argument("--captured", help="time the Prometheus data was exported, America/Sao_Paulo")
    args = parser.parse_args()

    directory = args.directory
    if args.end <= args.start:
        parser.error("--end must be after --start")
    loadgen = args.loadgen if args.loadgen.is_file() else directory / args.loadgen
    phases = load_phases(loadgen, args.start)
    series = [(p, label, color) for p, label, _, color in SERIES]

    render(
        args,
        directory,
        phases,
        [series[1]],
        "prometheus-p95-post-quotes.png",
        "p95",
    )
    render(
        args,
        directory,
        phases,
        series,
        "prometheus-p50-p95-p99-post-quotes.png",
        "p50, p95 and p99",
    )


if __name__ == "__main__":
    main()
