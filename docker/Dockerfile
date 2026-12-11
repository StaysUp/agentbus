# Multi-stage Dockerfile for AgentBus

# ------------------------------------------------------------------------------
# 1. Builder stage
# ------------------------------------------------------------------------------
FROM golang:alpine AS builder

ENV GOTOOLCHAIN=auto

WORKDIR /app

# Install build dependencies
RUN apk add --no-cache git ca-certificates tzdata

# Cache Go modules
COPY go.mod go.sum ./
RUN go mod download

# Copy application source code
COPY . .

# Build static binary
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /app/bin/agentbus ./cmd/agentbus

# ------------------------------------------------------------------------------
# 2. Development stage
# ------------------------------------------------------------------------------
FROM golang:alpine AS dev

ENV GOTOOLCHAIN=auto
ENV CGO_ENABLED=1

WORKDIR /app

RUN apk add --no-cache git ca-certificates bash curl tzdata make gcc musl-dev && \
    git config --system --add safe.directory /app

# Create non-root user and group (UID 10001) matching prod stage
RUN addgroup -g 10001 -S agentbus && \
    adduser -u 10001 -S agentbus -G agentbus

# Create persistent data directory with proper ownership
RUN mkdir -p /data && chown -R agentbus:agentbus /data

COPY go.mod go.sum ./
RUN go mod download

COPY . .

# Grant permissions for agentbus user
RUN chown -R agentbus:agentbus /app /data /go

USER agentbus:agentbus

ENV AGENTBUS_HOME=/data
EXPOSE 8787
VOLUME ["/data"]

CMD ["go", "run", "./cmd/agentbus", "up", "-listen", "0.0.0.0:8787"]

# ------------------------------------------------------------------------------
# 3. Production stage (Default target)
# ------------------------------------------------------------------------------
FROM alpine:3.21 AS prod

RUN apk add --no-cache ca-certificates tzdata wget

# Create non-root user and group
RUN addgroup -g 10001 -S agentbus && \
    adduser -u 10001 -S agentbus -G agentbus

# Create persistent data directory with proper ownership
RUN mkdir -p /data && chown -R agentbus:agentbus /data

WORKDIR /app

# Copy compiled binary from builder
COPY --from=builder /app/bin/agentbus /usr/local/bin/agentbus

USER agentbus:agentbus

ENV AGENTBUS_HOME=/data
EXPOSE 8787
VOLUME ["/data"]

HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
  CMD wget --no-verbose --tries=1 --spider http://127.0.0.1:8787/api/v0/openapi.json || exit 1

CMD ["agentbus", "up", "-listen", "0.0.0.0:8787"]
