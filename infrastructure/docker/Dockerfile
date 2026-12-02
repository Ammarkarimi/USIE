# USIE image: the API, the worker and the analysis engine in one image.
# Build from the repository root:
#   docker build -f infrastructure/docker/Dockerfile -t usie .

FROM rust:1.90-bookworm AS engine
WORKDIR /src/engines
COPY engines/ ./
RUN cargo build --release --locked -p usie-engine

FROM node:22-bookworm-slim AS web
WORKDIR /src
RUN corepack enable
COPY package.json pnpm-lock.yaml pnpm-workspace.yaml tsconfig.base.json ./
COPY packages/ packages/
COPY apps/web/ apps/web/
RUN pnpm install --frozen-lockfile && pnpm --filter @usie/web build

FROM golang:1.25-bookworm AS services
WORKDIR /src
ENV CGO_ENABLED=0 GOTOOLCHAIN=local
COPY go.mod go.sum ./
RUN go mod download
COPY database/ database/
COPY internal/ internal/
COPY services/ services/
ARG VERSION=dev
RUN go build -trimpath -ldflags "-s -w -X github.com/ammarkarimi/usie/internal/platform/runtime.Version=${VERSION}" \
      -o /out/ ./services/api-gateway/cmd/usie-api ./services/execution-orchestrator/cmd/usie-worker \
 && go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/ ./services/scanner/cmd/usie

FROM debian:bookworm-slim AS runtime
# git is needed by the worker to clone repositories. bubblewrap and
# util-linux (prlimit) back the verification sandbox, which is off unless
# USIE_SANDBOX=bubblewrap; python3 lets the Python profiles run. Other
# toolchains are not installed (see docs/operations/verification.md).
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates git bubblewrap util-linux python3 \
 && rm -rf /var/lib/apt/lists/* \
 && useradd --system --uid 10001 --home-dir /var/lib/usie --create-home usie
COPY --from=engine /src/engines/target/release/usie-engine /usr/local/bin/usie-engine
COPY --from=services /out/usie-api /out/usie-worker /out/usie /usr/local/bin/
COPY --from=web /src/apps/web/dist /usr/share/usie/web
COPY infrastructure/docker/usie-all.sh /usr/local/bin/usie-all
ENV USIE_ENGINE_BIN=/usr/local/bin/usie-engine \
    USIE_WEB_DIR=/usr/share/usie/web \
    USIE_DATA_DIR=/var/lib/usie \
    USIE_HTTP_ADDR=:8080
USER usie
WORKDIR /var/lib/usie
EXPOSE 8080
CMD ["usie-api"]

# Single-machine variant (Fly.io): API, worker and, unless USIE_DATABASE_URL
# is set, PostgreSQL on one volume. The entrypoint starts as root to prepare
# the volume and start PostgreSQL, then runs USIE as the `usie` user.
FROM runtime AS single-machine
USER root
RUN apt-get update \
 && apt-get install -y --no-install-recommends postgresql-15 \
 && rm -rf /var/lib/apt/lists/*
COPY infrastructure/docker/fly-start.sh /usr/local/bin/fly-start
ENV USIE_DATA_DIR=/data/usie
CMD ["fly-start"]

# The CI scanner (ADR 0017): the usie command-line program and the engine,
# nothing else. It reads the mounted code and never runs it. Used by the
# GitHub Action in action.yml.
FROM debian:bookworm-slim AS scanner
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates \
 && rm -rf /var/lib/apt/lists/*
COPY --from=engine /src/engines/target/release/usie-engine /usr/local/bin/usie-engine
COPY --from=services /out/usie /usr/local/bin/usie
COPY infrastructure/docker/usie-action.sh /usr/local/bin/usie-action
ENV USIE_ENGINE_BIN=/usr/local/bin/usie-engine
ENTRYPOINT ["usie"]
CMD ["scan", "."]
