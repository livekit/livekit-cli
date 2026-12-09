# Workspace generation and upload fixtures

These pnpm and uv members import a shared package. Their generated Dockerfiles
and `.dockerignore` files are golden files checked by `go test ./pkg/agentfs/...`.
The CLI script tests also use them to verify generation and source uploads.

Lockfiles contain only the entries needed for SDK checks. They omit transitive
packages and artifact hashes, so they cannot be used for frozen Docker builds.
Full dependency resolution and Docker build smoke tests are a separate follow-up.
No Docker daemon or package manager is needed for these tests.

To regenerate the golden files with a built CLI and configured LiveKit project,
run from this directory:

```shell
lk agent dockerfile --overwrite --root pnpm pnpm/apps/agent
lk agent dockerfile --overwrite --root uv uv/apps/agent
```
