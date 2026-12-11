- **Docker and Docker Compose support** added for containerized development and production.

### Summary
Provides multi-stage Docker builds (`docker/Dockerfile` and `docker/Dockerfile.dev`), standalone `docker-compose.yml`, development mode `docker-compose.dev.yml` with live source mounts (`.:/app`), CGO support (`gcc`, `musl-dev`) for race detector tests, and updated documentation (`docker/README.md`).

### Verification
```sh
# 1. Run unit tests and gate suite inside dev container
docker compose -f docker-compose.dev.yml run --rm agentbus make test
docker compose -f docker-compose.dev.yml run --rm agentbus make gate

# 2. Test production container execution
docker compose up -d
docker exec agentbus agentbus version
docker compose down
```
