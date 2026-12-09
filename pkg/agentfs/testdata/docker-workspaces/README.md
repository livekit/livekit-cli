# Workspace Docker build fixtures

These pnpm and uv workspaces exercise generated Dockerfiles with a real LiveKit
Agents SDK and a local shared dependency. Each agent prints `shared workspace
value` after importing the shared package. The pnpm workspace also contains an
unrelated package whose build fails, so a successful build proves it was skipped.
The uv workspace includes an unrelated dependency (`humanize`) that must not be
installed in the agent environment.

The agent Dockerfiles and `.dockerignore` files are golden files checked by
`go test ./pkg/agentfs/...`. No Docker daemon or package manager is needed for
that test. To regenerate them, run the built CLI against a configured LiveKit
project from this directory:

```shell
lk agent dockerfile --overwrite pnpm/apps/agent
lk agent dockerfile --overwrite uv/apps/agent
```

To build and exercise the images locally, run from this directory with Docker:

```shell
cd pnpm
docker build -f apps/agent/Dockerfile -t lk-workspace-pnpm-test .
docker run --rm lk-workspace-pnpm-test
cd ../uv
docker build -f apps/agent/Dockerfile -t lk-workspace-uv-test .
docker run --rm lk-workspace-uv-test
# The unrelated member's dependency must be absent.
docker run --rm lk-workspace-uv-test /app/.venv/bin/python -c "import importlib.util; assert importlib.util.find_spec('humanize') is None"
```

Both default commands should print `shared workspace value` and exit successfully.
These smoke agents check packaging and imports; they do not connect to LiveKit.
The root `.dockerignore` files mirror the generated member rules for local Docker
builds. Cloud uploads apply the member's ignore file at the archive root.
