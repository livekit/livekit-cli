# Build from the workspace root: docker build -f apps/agent/Dockerfile .
ARG PYTHON_VERSION=3.13
FROM ghcr.io/astral-sh/uv:python${PYTHON_VERSION}-bookworm-slim AS base
ENV PYTHONUNBUFFERED=1
ENV UV_COMPILE_BYTECODE=1

FROM base AS build
RUN apt-get update && apt-get install -y gcc g++ python3-dev && rm -rf /var/lib/apt/lists/*
WORKDIR /app
# Workspace packages may need their source and build metadata during installation.
COPY . .
RUN uv sync --frozen --no-dev --package {{shell .PackageName}}
RUN uv run --no-sync --package {{shell .PackageName}} --module livekit.agents download-files

FROM base
ARG UID=10001
RUN adduser --disabled-password --gecos "" --home "/app" --shell "/sbin/nologin" --uid "${UID}" appuser
COPY --from=build --chown=appuser:appuser /app /app
USER appuser
WORKDIR {{json .AgentDir}}
# Use the prepared environment without re-syncing the workspace at startup.
CMD ["uv", "run", "--no-sync", "--package", {{json .PackageName}}, {{json .ProgramMain}}, "start"]
