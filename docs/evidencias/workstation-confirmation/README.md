# Workstation confirmation of the per-partner HTTP client series

This folder holds the default run made on the target workstation to confirm, for plan #33, that the partner latency histogram `http_client_request_duration_seconds` separates the three partners on that machine. The check is summarized in [stage3-parallel-report.md](../stage3-parallel-report.md#workstation-confirmation-of-the-per-partner-http-client-series).

## Why the check exists

Plan #33 asks for confirmation on the target workstation that the query below returns one series per partner. The partner latency is read from the base client histogram grouped by `server_address, server_port`, so the evidence depends on those labels being present and distinct for partner-slow, partner-flaky and partner-degrading.

## Command and files

- Command: `make down && make reproduce` with defaults and `PARALLEL_AGGREGATION` unset ([run.txt](run.txt)).
- Boot line: [boot-log.txt](boot-log.txt).
- Query and result: [http-client-series.txt](http-client-series.txt) and [http-client-series.json](http-client-series.json).
- Full run output: [make-down-and-reproduce.txt](make-down-and-reproduce.txt).

```promql
sum by (server_address, server_port) (http_client_request_duration_seconds_count{job="quotation-api"})
```

## PASS criterion

The check passes when the query returns exactly 3 series, one per partner, and every series has a count above zero. The recorded result is 3 series: partner-degrading 5, partner-flaky 47 and partner-slow 5, followed by `PASS` ([http-client-series.txt](http-client-series.txt):2-6).

## Configuration

No environment snapshot was saved for this run. The boot line in [boot-log.txt](boot-log.txt) shows the default configuration: partner timeout 2.5 s, breaker threshold 3, open duration 10 s, 3 half-open probes, cache TTL ceiling 300 s, Redis timeout 50 ms, and `parallel_aggregation=false`.

## Query time window

The loadgen output in [make-down-and-reproduce.txt](make-down-and-reproduce.txt) places the baseline phase from 13:39:52 UTC to 13:40:02 UTC and the load phase from 13:40:02 UTC to 13:40:02 UTC on 2027-01-01. The instant query result carries the evaluation timestamp 1798810823.023, which is 2027-01-01 13:40:23 UTC, after the load phase ended.
