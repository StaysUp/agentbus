# AgentBus Docker Documentation

This folder contains the Docker containerization files for **AgentBus**.

## Overview

AgentBus provides two container modes:
- **Production (`prod`)**: Multi-stage build (`golang:alpine` -> `alpine:3.21`) producing a minimal static binary, running as non-root user `agentbus` (UID 10001) with volume persistence for `/data` (`agentbus-prod-data`).
- **Development (`dev`)**: Live development environment with `golang:alpine` running as non-root user `agentbus` (UID 10001) containing `make`, `gcc`, and CGO capabilities (`CGO_ENABLED=1`) for `-race` detector tests with volume persistence for `/data` (`agentbus-dev-data`).

> **Security & Isolation Note**:
> - All container ports are explicitly bound to `127.0.0.1` (loopback) to prevent exposing local API endpoints to external networks.
> - Development and production environments use separate volume names (`agentbus-dev-data` and `agentbus-prod-data`) and run under UID 10001 to prevent volume permission clashes or development runs from modifying production state.
> - **Runner Isolation Scope**: Container builds run the AgentBus API control service and direct agent turns. For Copy or Sandbox turns requiring host `srt` wall isolation, connect a host runner (`agentbus runner -server ...`).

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
```sh
# Start AgentBus in dev mode
docker compose -f docker-compose.dev.yml up -d

# View logs
docker compose -f docker-compose.dev.yml logs -f

# Retrieve API token from development container
docker exec agentbus-dev cat /data/token

# Stop container
docker compose -f docker-compose.dev.yml down
```

#### Using Standalone Docker
```sh
# Build dev image (once)
docker build -f docker/Dockerfile --target dev -t agentbus:dev .

# Run container in background bound to loopback
docker run -d --name agentbus-dev -p 127.0.0.1:8787:8787 -v $(pwd):/app -v agentbus-dev-data:/data agentbus:dev

# Retrieve API token
docker exec agentbus-dev cat /data/token
```

---

### 2. Production Mode

#### Using Docker Compose
```sh
# Start AgentBus production container
docker compose up -d

# View logs
docker compose logs -f

# Retrieve API token from production container
docker exec agentbus cat /data/token

# Stop container
docker compose down
```

#### Using Standalone Docker
```sh
# Build production image
docker build -f docker/Dockerfile -t agentbus:latest .

# Run production container bound to loopback
docker run -d --name agentbus -p 127.0.0.1:8787:8787 -v agentbus-prod-data:/data agentbus:latest

# Retrieve API token
docker exec agentbus cat /data/token
```

---

## Running Tests in Docker

Run tests using the development environment (which includes Go toolchain, `make`, `gcc`, `musl-dev`, and `CGO_ENABLED=1` for race detection):

### Fast Unit Tests
```sh
# Via Docker Compose (standalone agentbus repo)
docker compose -f docker-compose.dev.yml run --rm agentbus make test

# Via Standalone Docker
docker run --rm -v $(pwd):/app -w /app agentbus:dev make test
```

### Full Gate Check (`gofmt`, `go vet`, `-race` tests, build)
```sh
# Via Docker Compose
docker compose -f docker-compose.dev.yml run --rm agentbus make gate

# Via Standalone Docker
docker run --rm -v $(pwd):/app -w /app agentbus:dev make gate
```

> **Tips for Integration Tests**:
> - **Stream Live Progress**: `cmd/agentbus` contains extensive integration tests. Pass `-e GOFLAGS="-v -p=1"` to stream unbuffered progress as each test starts.
> - **Skip Long Process Tests**: To skip process-spawning tests (e.g. `TestXProc...`), pass `-e GOFLAGS="-skip=TestXProc"` without editing test files.

```sh
# Stream live test execution instantly
docker compose -f docker-compose.dev.yml run --rm -e GOFLAGS="-v -p=1" agentbus make gate

# Skip long xprocess integration tests
docker compose -f docker-compose.dev.yml run --rm -e GOFLAGS="-skip=TestXProc" agentbus make gate
```
