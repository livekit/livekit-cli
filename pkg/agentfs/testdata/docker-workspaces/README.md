# Workspace generation and upload fixtures

These pnpm and uv members import a shared package. Their generated Dockerfiles
and `.dockerignore` files are golden files checked by `go test ./pkg/agentfs/...`.
The CLI script tests also use them to verify generation and source uploads.

Lockfiles contain only the entries needed for SDK checks. They omit transitive
packages and artifact hashes, so they cannot be used for frozen Docker builds.
For a Docker smoke test, resolve a full lockfile in a temporary copy as described
below. No Docker daemon or package manager is needed for the Go tests.

To regenerate the golden files with a built CLI and configured LiveKit project,
run from this directory:

```shell
lk agent dockerfile --overwrite --root pnpm pnpm/apps/agent
lk agent dockerfile --overwrite --root uv uv/apps/agent
```

The pnpm fixture includes a committed dependency patch. To smoke-test the complete
Dockerfile, copy `pnpm` to a temporary directory, resolve a full lockfile there
with pnpm 10.34.4 (`pnpm install --lockfile-only`), then run:

```shell
docker build -t workspace-pnpm-patched -f apps/agent/Dockerfile .
docker run --rm workspace-pnpm-patched
docker run --rm --entrypoint grep workspace-pnpm-patched -Fxq \
  'workspace dependency patch applied' /app/node_modules/@livekit/agents/workspace-patch.txt
```

The container prints `shared workspace value`; the final command verifies that
the dependency patch was applied during the frozen install. Keep the compact SDK-check
lockfile in this directory rather than replacing it with the resolved lockfile.
