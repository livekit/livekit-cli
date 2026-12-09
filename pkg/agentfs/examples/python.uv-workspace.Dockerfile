# For build details, see https://docs.livekit.io/agents/ops/deployment/builds/
# Build from the workspace root: docker build -f apps/agent/Dockerfile .
ARG PYTHON_VERSION=3.13
FROM ghcr.io/astral-sh/uv:python${PYTHON_VERSION}-bookworm-slim AS base
# Flush logs immediately and compile bytecode during installation.
ENV PYTHONUNBUFFERED=1
ENV UV_COMPILE_BYTECODE=1

FROM base AS build
# Build tools are needed by dependencies with native extensions.
RUN apt-get update && apt-get install -y gcc g++ python3-dev && rm -rf /var/lib/apt/lists/*
WORKDIR /app
# Workspace packages may need their source and build metadata during installation.
COPY . .
# Use the frozen lockfile and install only the member and its dependencies.
RUN uv sync --frozen --no-dev --package {{shell .PackageName}}
# Pre-download models and files required by installed agent plugins.
RUN uv run --no-sync --package {{shell .PackageName}} --module livekit.agents download-files

FROM base
ARG UID=10001
# Run the agent as a non-privileged user.
RUN adduser --disabled-password --gecos "" --home "/app" --shell "/sbin/nologin" --uid "${UID}" appuser
COPY --from=build --chown=appuser:appuser /app /app
USER appuser
WORKDIR {{json .AgentDir}}
# The start argument connects the worker to LiveKit to wait for jobs.
# Use the prepared environment without re-syncing the workspace at startup.
CMD ["uv", "run", "--no-sync", "--package", {{json .PackageName}}, {{json .ProgramMain}}, "start"]
