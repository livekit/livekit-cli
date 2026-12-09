# Build from the workspace root: docker build -f apps/agent/Dockerfile .
ARG NODE_VERSION=22
FROM node:${NODE_VERSION}-slim AS base
ENV PNPM_HOME="/pnpm"
ENV PATH="$PNPM_HOME:$PATH"
RUN apt-get update -qq && apt-get install --no-install-recommends -y ca-certificates && rm -rf /var/lib/apt/lists/*
RUN npm install -g pnpm@{{.PnpmVersion}}

FROM base AS build
WORKDIR /app
COPY ["pnpm-workspace.yaml", "pnpm-lock.yaml", "./"]
{{range .Manifests}}COPY {{json .}}
{{end}}RUN pnpm install --frozen-lockfile --filter {{shell (printf "%s..." .PackageName)}}
COPY . .
# Build dependencies before the agent, then export a standalone production package.
RUN pnpm --filter {{shell (printf "%s..." .PackageName)}} --recursive run build
# Legacy deploy also supports workspaces without injectWorkspacePackages enabled.
RUN pnpm deploy --filter {{shell .PackageName}} --prod {{if .PnpmLegacy}}--legacy {{end}}/out
WORKDIR /out
RUN pnpm exec livekit-agents download-files

FROM base
ARG UID=10001
RUN adduser --disabled-password --gecos "" --home "/app" --shell "/sbin/nologin" --uid "${UID}" appuser
WORKDIR /app
COPY --from=build --chown=appuser:appuser /out /app
USER appuser
ENV NODE_ENV=production
ENV npm_config_script_shell=/bin/bash
CMD ["pnpm", "start"]
