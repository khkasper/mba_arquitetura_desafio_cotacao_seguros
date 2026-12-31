# Environment of the baseline measurement (stage 1, "before")

Measured on the student's own Mac, as decided for the "before" and the "after" measurements.
All times are America/Sao_Paulo (UTC-3) unless marked UTC. The raw command output is in
[environment-raw.txt](environment-raw.txt) (home-directory paths redacted to `~`; two lines listing unrelated local Docker images, not used by this project, were removed).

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

## Builder, Redis and image digests

The buildx Docker CLI plugin was not installed, so Docker Compose warned "buildx Docker CLI plugin not found: falling back to the classic builder" and built the application images with the classic builder. The build succeeded and all services became healthy. The Dockerfile is a conventional multi-stage build that uses no BuildKit-only feature. All images are native linux/arm64, as is the Colima VM, so there is no emulation.

The tags `redis:7-alpine`, `golang:1.25-alpine`, `alpine:3.20` and the local `latest` images are floating tags. The running Redis is **Redis 7.4.12**, from `docker compose exec -T redis redis-server --version` and `docker compose exec -T redis redis-cli INFO server`. The baseline does not use Redis for caching.

The following details were recorded at 2026-12-31 12:27:58 America/Sao_Paulo on the same stack. The image IDs match those recorded during the measurement. Raw output: [environment-supplement.txt](environment-supplement.txt).

| Image | Image ID | Digest | Platform |
|---|---|---|---|
| mba_arquitetura_desafio_cotacao_seguros-quotation-api:latest | `sha256:4b8658d23a763372884992636d0d21c35c87537ee5e23ce641d947cd33b837bd` | `mba_arquitetura_desafio_cotacao_seguros-quotation-api`sha256:4b8658d23a763372884992636d0d21c35c87537ee5e23ce641d947cd33b837bd` | linux/arm64 |
| mba_arquitetura_desafio_cotacao_seguros-partner-slow:latest | `sha256:7a6fb010da3ce4b7c4e03b98c1cc968a62b7181904bc04227e221a938599d14c` | `mba_arquitetura_desafio_cotacao_seguros-partner-slow`sha256:7a6fb010da3ce4b7c4e03b98c1cc968a62b7181904bc04227e221a938599d14c` | linux/arm64 |
| mba_arquitetura_desafio_cotacao_seguros-partner-flaky:latest | `sha256:7a6fb010da3ce4b7c4e03b98c1cc968a62b7181904bc04227e221a938599d14c` | `mba_arquitetura_desafio_cotacao_seguros-partner-flaky`sha256:7a6fb010da3ce4b7c4e03b98c1cc968a62b7181904bc04227e221a938599d14c` | linux/arm64 |
| mba_arquitetura_desafio_cotacao_seguros-partner-degrading:latest | `sha256:7a6fb010da3ce4b7c4e03b98c1cc968a62b7181904bc04227e221a938599d14c` | `mba_arquitetura_desafio_cotacao_seguros-partner-degrading`sha256:7a6fb010da3ce4b7c4e03b98c1cc968a62b7181904bc04227e221a938599d14c` | linux/arm64 |
| mba_arquitetura_desafio_cotacao_seguros-loadgen:latest | `sha256:edd9bc90b86dd1e48d0c8cbaa5ac1475b58432c531a7387ec754d0967278fe99` | `mba_arquitetura_desafio_cotacao_seguros-loadgen`sha256:edd9bc90b86dd1e48d0c8cbaa5ac1475b58432c531a7387ec754d0967278fe99` | linux/arm64 |
| jaegertracing/all-in-one:1.65.0 | `sha256:12fa17a231abded2c3b5b715bd252a043678495c588cbe772173991fbdcdf7c8` | `jaegertracing/all-in-one`sha256:12fa17a231abded2c3b5b715bd252a043678495c588cbe772173991fbdcdf7c8` | linux/arm64 |
| otel/opentelemetry-collector-contrib:0.116.1 | `sha256:d0ebf65280da2e1b1491d1b93648281afd353d4b9ea19160090303cec9a233bd` | `otel/opentelemetry-collector-contrib`sha256:d0ebf65280da2e1b1491d1b93648281afd353d4b9ea19160090303cec9a233bd` | linux/arm64 |
| prom/prometheus:v3.1.0 | `sha256:6559acbd5d770b15bb3c954629ce190ac3cbbdb2b7f1c30f0385c4e05104e218` | `prom/prometheus`sha256:6559acbd5d770b15bb3c954629ce190ac3cbbdb2b7f1c30f0385c4e05104e218` | linux/arm64 |
| redis:7-alpine | `sha256:7f7d30b7fdd09467bac58198a1f166dd69789d348d4fe859cccb20e0cf287fbe` | `redis`sha256:7f7d30b7fdd09467bac58198a1f166dd69789d348d4fe859cccb20e0cf287fbe` | linux/arm64 |
| golang:1.25-alpine | `sha256:1ae0735f00daffa3aaf1363a5184c0d2dc55c78e3db4ec70241cdac97bf84b59` | `golang`sha256:1ae0735f00daffa3aaf1363a5184c0d2dc55c78e3db4ec70241cdac97bf84b59` | linux/arm64 |
| alpine:3.20 | `sha256:d9e853e87e55526f6b2917df91a2115c36dd7c696a35be12163d44e6e2a4b6bc` | `alpine`sha256:d9e853e87e55526f6b2917df91a2115c36dd7c696a35be12163d44e6e2a4b6bc` | linux/arm64 |

Docker reports the same values for image IDs and digests on this machine. For locally built images, the full list of repository digests also contains aliases from other local tags; the table keeps the digest of the named repository. Later measurements should reuse the same local images and record the same details.

