# Environment of the baseline measurement (stage 1, "before")

Measured on the student's own Mac, as decided for the "before" and the "after" measurements.
All times are America/Sao_Paulo (UTC-3) unless marked UTC. The raw command output is in
[environment-raw.txt](environment-raw.txt) (home-directory paths redacted to `~`).

## Machine and tools

| Item | Value | Source |
|---|---|---|
| Machine | Mac, Apple Silicon (Apple M1), arm64 | `uname -sm`, `sysctl -n machdep.cpu.brand_string` |
| macOS | 27.3.1 (build 26C91) | `sw_vers` |
| CPU cores | 8 | `sysctl -n hw.ncpu` |
| RAM | 16 GiB (17179869184 bytes) | `sysctl -n hw.memsize` |
| Go | go1.25.14 darwin/arm64, installed in `~/.local/go/bin/go` | `go version`, `which go` |
| Docker CLI | client 29.10.2; server 29.5.2 linux/arm64 | `docker version` |
| Docker context | `colima` (no Docker Desktop) | `docker context show` |
| Docker Compose | v5.8.1 | `docker compose version` |
| Colima | v0.10.3, VM default profile: aarch64, 4 CPUs, 6 GiB memory, 40 GiB disk, runtime docker, running | `colima version`, `colima list` |
| Colima VM OS | Ubuntu 24.04.4 LTS, 4 CPUs, 6198628352 bytes of memory | `docker info` |
| make | GNU Make 3.81 | `make --version` |
| git | 2.54.0 (Apple Git-157) | `git --version` |
| PATH | loaded from the shell profile (`~/.zprofile`, `~/.zshrc`) in every command | — |

Colima was already running, so `colima start` was not needed; `docker version` and `docker info` responded before the run.

## Commit

| Item | Value |
|---|---|
| Commit | `cbc3c1ee7f595d066d44fa2825c019c74da8bc6d` (base commit, "Initial commit") |
| Branch at measurement time | `main` |
| Working tree before the measurement | clean (`git status --porcelain` and `git diff --stat HEAD` empty), see [pre-measurement-state.txt](pre-measurement-state.txt) |

## Date and time of the run

| Event | Time (America/Sao_Paulo) |
|---|---|
| `make down && make reproduce` started | 2026-12-31 12:15:15 |
| `make down && make reproduce` finished (exit code 0) | 2026-12-31 12:17:10 |
| Baseline phase (loadgen, container clock) | 15:16:26 UTC to 15:16:45 UTC = 12:16:26 to 12:16:45 |
| Load phase (loadgen, container clock) | 15:16:45 UTC to 15:17:10 UTC = 12:16:45 to 12:17:10 |
| Prometheus and Jaeger exports | 2026-12-31 12:17:16 to 12:17:33, stack still up |

See [run-times.txt](run-times.txt) and [make-down-and-reproduce-before.txt](make-down-and-reproduce-before.txt).

## Images

From `docker compose images` after the run ([docker-compose-images.txt](docker-compose-images.txt)):

| Service | Image | Platform | Image ID |
|---|---|---|---|
| quotation-api | mba_arquitetura_desafio_cotacao_seguros-quotation-api:latest | linux/arm64 | 4b8658d23a76 |
| partner-slow | mba_arquitetura_desafio_cotacao_seguros-partner-slow:latest | linux/arm64 | 7a6fb010da3c |
| partner-flaky | mba_arquitetura_desafio_cotacao_seguros-partner-flaky:latest | linux/arm64 | 7a6fb010da3c |
| partner-degrading | mba_arquitetura_desafio_cotacao_seguros-partner-degrading:latest | linux/arm64 | 7a6fb010da3c |
| loadgen (run container, removed after the run) | mba_arquitetura_desafio_cotacao_seguros-loadgen:latest | linux/arm64 | edd9bc90b86d |
| jaeger | jaegertracing/all-in-one:1.65.0 | linux/arm64 | 12fa17a231ab |
| otel-collector | otel/opentelemetry-collector-contrib:0.116.1 | linux/arm64 | d0ebf65280da |
| prometheus | prom/prometheus:v3.1.0 | linux/arm64/v8 | 6559acbd5d77 |
| redis | redis:7-alpine | linux/arm64/v8 | 7f7d30b7fdd0 |

Build base images: golang:1.25-alpine (1ae0735f00da) and alpine:3.20 (d9e853e87e55).

Note: `docker compose` printed the warning "buildx Docker CLI plugin not found: falling back to the classic builder". The build succeeded and all services became healthy.
