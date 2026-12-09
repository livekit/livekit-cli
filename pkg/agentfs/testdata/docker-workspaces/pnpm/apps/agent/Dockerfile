# For build details, see https://docs.livekit.io/agents/ops/deployment/builds/
# Build from the workspace root: docker build -f apps/agent/Dockerfile .
ARG NODE_VERSION=22
FROM node:${NODE_VERSION}-slim AS base
ENV PNPM_HOME="/pnpm"
ENV PATH="$PNPM_HOME:$PATH"
# The native LiveKit SDK uses the system CA bundle for TLS.
RUN apt-get update -qq && apt-get install --no-install-recommends -y ca-certificates && rm -rf /var/lib/apt/lists/*
# Pin pnpm for reproducible builds.
RUN npm install -g pnpm@10.34.4

FROM base AS build
WORKDIR /app
# Copy dependency manifests first to cache installation across source changes.
COPY ["pnpm-workspace.yaml", "pnpm-lock.yaml", "./"]
COPY ["apps/agent/package.json","apps/agent/"]
COPY ["apps/unrelated/package.json","apps/unrelated/"]
COPY ["package.json","./"]
COPY ["packages/shared/package.json","packages/shared/"]
RUN pnpm install --frozen-lockfile --filter '@repo/agent...'
COPY . .
# Build dependencies before the agent, then export a standalone production package.
# Each built package needs a "build" script, such as "build": "tsc".
RUN pnpm --filter '@repo/agent...' --recursive run build
# Legacy deploy also supports workspaces without injectWorkspacePackages enabled.
RUN pnpm deploy --filter '@repo/agent' --prod --legacy /out
WORKDIR /out
# Pre-download models and files required by installed agent plugins.
RUN pnpm exec livekit-agents download-files

FROM base
ARG UID=10001
# Run the agent as a non-privileged user.
RUN adduser --disabled-password --gecos "" --home "/app" --shell "/sbin/nologin" --uid "${UID}" appuser
WORKDIR /app
COPY --from=build --chown=appuser:appuser /out /app
USER appuser
ENV NODE_ENV=production
# bash execs a single-command start script so node receives SIGTERM and can drain.
# Debian sh (dash) stays as the parent and can prevent graceful shutdown.
ENV npm_config_script_shell=/bin/bash
# package.json needs a "start" script, such as "start": "node dist/agent.js start".
# The start argument connects the worker to LiveKit to wait for jobs.
CMD ["pnpm", "start"]
