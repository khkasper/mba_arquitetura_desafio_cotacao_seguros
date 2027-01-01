# Environment of the "after" measurement (stage 2, R1 and declared R2)

Measured on the student's own Mac, the same machine that measured the "before"
([baseline/environment.md](baseline/environment.md)). All times are
America/Sao_Paulo (UTC-3) unless marked UTC. The raw command output, captured at
2027-01-01 09:10 America/Sao_Paulo after the runs and before `make down`, is in
[environment-after-raw.txt](environment-after-raw.txt). It contains no hostname
and no user name.

## Machine and tools

| Item | Value | Source | Same as the "before"? |
|---|---|---|---|
| Machine | Mac, Apple Silicon (Apple M1), MacBookAir10,1, arm64 | `sysctl -n hw.model`, raw lines 2 and 40 | yes |
| macOS | 27.3.1 (build 26C91) | `sw_vers`, raw lines 5-7 | yes |
| CPU cores | 8 | `sysctl -n hw.ncpu`, raw line 3 | yes |
| RAM | 16 GiB (17179869184 bytes) | `sysctl -n hw.memsize`, raw line 4 | yes |
| Go | go1.25.14 darwin/arm64 | `go version`, raw line 9 | yes |
| Docker CLI | client 29.10.2; server 29.5.2 | `docker version`, raw line 10 | yes |
| Docker context | `colima` (no Docker Desktop) | `docker context show`, raw line 35 | yes |
| Docker Compose | v5.8.1 | `docker compose version`, raw line 11 | yes |
| Colima | v0.10.3, VM default profile: aarch64, 4 CPUs, 6 GiB memory, 40 GiB disk, runtime docker, running | `colima version`, `colima list`, raw lines 12 and 30-32 | yes |
| Colima VM OS | Ubuntu 24.04.4 LTS, 4 CPUs, 6198624256 bytes of memory | `docker info`, raw line 38 | yes (the "before" recorded 6198628352 bytes, the same 6 GiB VM) |
| make | GNU Make 3.81 | `make --version`, raw line 15 | yes |
| git | 2.54.0 (Apple Git-157) | `git --version`, raw line 16 | yes |
| PATH | loaded from the shell profile, as in the "before" | — | yes |

Raw line 13, `git commit: 00f6c297e92a82c04a4ab507db0a61435650d7e8`, is the
build commit printed by `colima version`, not a commit of this repository (the
same line appears in [baseline/environment-raw.txt](baseline/environment-raw.txt)).
Raw line 14 is a misaligned copy of the `colima list` columns; the aligned
table in raw lines 30-32 is the source used above.

## Commit and configuration

| Item | Value |
|---|---|
| Commit | `c881f644ba41c355e03bbba52bb174464896ebef` (main), [after-commit.txt](after-commit.txt):1 |
| Working tree | the evidence kit under docs/evidencias/ was not yet tracked (`??` lines in [after-commit.txt](after-commit.txt):2-13); no tracked file was modified |
| Stage | stage 2: resilience on (cache, circuit breaker, fallback), parallelization off |
| Cache and fallback at boot | `quotation.WithCache(...)` and `quotation.WithFallback()` in `cmd/quotation-api/main.go:83-89` at c881f64 |
| Effective configuration (boot line) | `partner_timeout=2.5s breaker_failure_threshold=3 breaker_open_duration=10s breaker_half_open_probes=3 cache_ttl_ceiling=300s redis_timeout=50ms redis_addr=redis:6379` ([after-r1/effective-config.txt](after-r1/effective-config.txt):2, [after-r2/effective-config.txt](after-r2/effective-config.txt):2) |
| Resilience variables in the container | none set; `REDIS_ADDR=redis:6379` ([after-r1/env-check.txt](after-r1/env-check.txt), [after-r1/env-running.txt](after-r1/env-running.txt), [after-r2/env-running.txt](after-r2/env-running.txt)) |
| Partner profiles and load | defaults, unchanged; `cmd/loadgen/` and `cmd/partner-mock/` unchanged since the base commit cbc3c1e |

## Date and time of the runs

| Event | Time (America/Sao_Paulo) | Source |
|---|---|---|
| R1 `make down && make reproduce` started | 2027-01-01 08:56:26 | [after-r1/run-times.txt](after-r1/run-times.txt):1 |
| R1 baseline phase (loadgen, container clock) | 11:57:34 UTC to 11:57:44 UTC = 08:57:34 to 08:57:44 | [after-r1/make-down-and-reproduce-after.txt](after-r1/make-down-and-reproduce-after.txt):507 |
| R1 load phase (loadgen, container clock) | 11:57:44 UTC to 11:57:45 UTC = 08:57:44 to 08:57:45 | [after-r1/make-down-and-reproduce-after.txt](after-r1/make-down-and-reproduce-after.txt):512 |
| R1 finished | 2027-01-01 08:58:01 | [after-r1/run-times.txt](after-r1/run-times.txt):2 |
| R2 `FLUSHDB` on Redis, then `make load`, started | 2027-01-01 08:58:37 (36 s after the end of R1) | [after-r2/run-times.txt](after-r2/run-times.txt):1, [after-r2/redis-flushdb.txt](after-r2/redis-flushdb.txt):1 |
| R2 finished | 2027-01-01 08:59:04 | [after-r2/run-times.txt](after-r2/run-times.txt):2 |

Prometheus, Jaeger and the logs were exported while the stack was still up,
before `make down`.

## Images

From `docker images` after the runs (raw lines 19-28):

| Image | Image ID | Same ID as the "before"? |
|---|---|---|
| mba_arquitetura_desafio_cotacao_seguros-quotation-api:latest | 618f3bcda8ce | no: rebuilt from the delivery code (before: 4b8658d23a76) |
| mba_arquitetura_desafio_cotacao_seguros-loadgen:latest | 9126aa5b4279 | no: rebuilt (before: edd9bc90b86d); the loadgen source is unchanged since cbc3c1e |
| mba_arquitetura_desafio_cotacao_seguros-partner-slow:latest | 7a6fb010da3c | yes |
| mba_arquitetura_desafio_cotacao_seguros-partner-flaky:latest | 7a6fb010da3c | yes |
| mba_arquitetura_desafio_cotacao_seguros-partner-degrading:latest | 7a6fb010da3c | yes |
| redis:7-alpine | 7f7d30b7fdd0 | yes |
| jaegertracing/all-in-one:1.65.0 | 12fa17a231ab | yes |
| prom/prometheus:v3.1.0 | 6559acbd5d77 | yes |
| otel/opentelemetry-collector-contrib:0.116.1 | d0ebf65280da | yes |

As in the "before", the buildx Docker CLI plugin was not installed and Docker
Compose built with the classic builder
([after-r1/make-down-and-reproduce-after.txt](after-r1/make-down-and-reproduce-after.txt):270).
