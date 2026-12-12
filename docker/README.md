# AgentBus Docker Documentation

This folder contains the Docker containerization files for **AgentBus**.

## Overview

AgentBus provides two container modes:
- **Production (`prod`)**: Multi-stage build (`golang:alpine` -> `alpine:3.21`) producing a minimal static binary, running as non-root user `agentbus` (UID 10001) with volume persistence for `/data` (`agentbus-prod-data`).
- **Development (`dev`)**: Live development environment with `golang:alpine` running as non-root user `agentbus` (UID 10001) containing `make`, `gcc`, and CGO capabilities (`CGO_ENABLED=1`) for `-race` detector tests with volume persistence for `/data` (`agentbus-dev-data`).

> **Security & Isolation Note**:
> - All container ports are explicitly bound to `127.0.0.1` (loopback) to prevent exposing local API endpoints to external networks.
> - Development and production environments use separate volume names (`agentbus-dev-data` and `agentbus-prod-data`) and run under UID 10001 to prevent volume permission clashes or development runs from modifying production state.
> - **Runner & Agent Scope**: Container builds run the central AgentBus API control service. To execute agent turns (whether using local logins like `claude`/`codex` or API keys like OpenRouter), join a host runner using `agentbus join http://127.0.0.1:8787`, approve it on the Runners page, and run the `agentbus runner ...` command printed by `join` on a host where the agent CLI tools are installed.

---

## Development Mode & Hot Reloading

When running in development mode, the local repository directory is mounted directly into the container (`.:/app`).

### No Rebuilds Required for Code Changes
Because source code is mounted live into `/app`:
- **Code Edits**: Any changes you make to Go source files on your host machine are immediately reflected inside the container.
- **Test Runs**: Running `make test` or `make gate` executes against your latest local code changes instantly without needing to rebuild the container image.
- **Restarting Service**: Standard `go run ./cmd/agentbus` compiles and runs your live mounted code.

---

## Quickstart Commands

### 1. Development Mode

#### Using Docker Compose (Recommended)

Start AgentBus in dev mode:
```sh
docker compose -f docker-compose.dev.yml up -d
```

View logs:
```sh
docker compose -f docker-compose.dev.yml logs
```

Retrieve API token from development container:
```sh
docker exec agentbus-dev cat /data/token
```

Stop container:
```sh
docker compose -f docker-compose.dev.yml down
```

#### Using Standalone Docker

Build dev image (once):
```sh
docker build -f docker/Dockerfile --target dev -t agentbus:dev .
```

Run container in background bound to loopback:
```sh
docker run -d --name agentbus-dev -p 127.0.0.1:8787:8787 -v "$(pwd):/app" -v agentbus-dev-data:/data agentbus:dev
```

Retrieve API token:
```sh
docker exec agentbus-dev cat /data/token
```

---

### 2. Production Mode

#### Using Docker Compose

Start AgentBus production container:
```sh
docker compose up -d
```

View logs:
```sh
docker compose logs
```

Retrieve API token from production container:
```sh
docker exec agentbus cat /data/token
```

Stop container:
```sh
docker compose down
```

#### Using Standalone Docker

Build production image:
```sh
docker build -f docker/Dockerfile -t agentbus:latest .
```

Run production container bound to loopback:
```sh
docker run -d --name agentbus -p 127.0.0.1:8787:8787 -v agentbus-prod-data:/data agentbus:latest
```

Retrieve API token:
```sh
docker exec agentbus cat /data/token
```

---

## Running Tests in Docker

Run tests using the development environment (which includes Go toolchain, `make`, `gcc`, `musl-dev`, and `CGO_ENABLED=1` for race detection):

### Fast Unit Tests

Via Docker Compose:
```sh
docker compose -f docker-compose.dev.yml run --rm agentbus make test
```

Via Standalone Docker:
```sh
docker run --rm -v "$(pwd):/app" -w /app agentbus:dev make test
```

### Full Gate Check (`gofmt`, `go vet`, `-race` tests, build)

Via Docker Compose:
```sh
docker compose -f docker-compose.dev.yml run --rm agentbus make gate
```

Via Standalone Docker:
```sh
docker run --rm -v "$(pwd):/app" -w /app agentbus:dev make gate
```

> **Tips for Integration Tests**:
> - **Stream Live Progress**: `cmd/agentbus` contains extensive integration tests. Pass `-e GOFLAGS="-v -p=1"` to stream unbuffered progress as each test starts.
> - **Skip Long Process Tests**: To skip process-spawning tests (e.g. `TestXProc...`), pass `-e GOFLAGS="-skip=TestXProc"` without editing test files.

Stream live test execution instantly:
```sh
docker compose -f docker-compose.dev.yml run --rm -e GOFLAGS="-v -p=1" agentbus make gate
```

Skip long xprocess integration tests:
```sh
docker compose -f docker-compose.dev.yml run --rm -e GOFLAGS="-skip=TestXProc" agentbus make gate
```
