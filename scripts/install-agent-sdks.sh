#!/usr/bin/env bash
# Installs the agent SDK releases that TestAgentSDKScripts runs `lk agent dev`
# with (cmd/lk/testdata/script-sdk), into DIR:
#
#   scripts/install-agent-sdks.sh DIR
#   LK_AGENT_SDKS=DIR go test ./cmd/lk -run TestAgentSDKScripts
#
# For each SDK: the first release with token mode (min, the same as
# tokenModeMinPython and tokenModeMinNode in cmd/lk/agent_token_mode.go) and
# the release before it (old). Needs uv and npm.
set -euo pipefail

PYTHON_MIN=1.9.1
PYTHON_OLD=1.9.0
NODE_MIN=1.11.1
NODE_OLD=1.11.0

dir=${1:?usage: $0 DIR}

python_sdk() { # ROLE VERSION
  uv venv --quiet --clear --python 3.12 "$dir/python-$1"
  uv pip install --quiet --compile-bytecode --python "$dir/python-$1" "livekit-agents==$2"
}

node_sdk() { # ROLE VERSION
  mkdir -p "$dir/node-$1"
  npm install --silent --no-audit --no-fund --prefix "$dir/node-$1" "@livekit/agents@$2"
}

python_sdk min "$PYTHON_MIN"
python_sdk old "$PYTHON_OLD"
node_sdk min "$NODE_MIN"
node_sdk old "$NODE_OLD"
