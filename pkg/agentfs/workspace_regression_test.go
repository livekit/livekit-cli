// Copyright 2026 LiveKit, Inc.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package agentfs

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/livekit/server-sdk-go/v2/pkg/cloudagents"
)

func writeWorkspaceFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		file := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0755))
		require.NoError(t, os.WriteFile(file, []byte(content), 0644))
	}
	return root
}

func TestMixedEcosystemWorkspace(t *testing.T) {
	for _, node := range []string{"pnpm-workspace.yaml", "package.json"} {
		t.Run(node, func(t *testing.T) {
			nodeContent := "packages: ['web/*']"
			if node == "package.json" {
				nodeContent = `{"workspaces":["web/*"]}`
			}
			root := writeWorkspaceFiles(t, map[string]string{node: nodeContent, "pyproject.toml": "[tool.uv.workspace]\nmembers = ['services/*']", "services/agent/pyproject.toml": "[project]\nname = 'agent'", "uv.lock": "[[package]]\nname = 'agent'\nversion = '0.1.0'\nsource = {editable = 'services/agent'}\ndependencies = [{name = 'livekit-agents'}]\n[[package]]\nname = 'livekit-agents'\nversion = '1.6.7'", "services/agent/main.py": "from livekit.agents import AgentSession"})
			dir := filepath.Join(root, "services/agent")
			for _, explicit := range []string{"", root} {
				ws, err := ResolveWorkspace(dir, explicit)
				require.NoError(t, err)
				require.NotNil(t, ws)
				require.Equal(t, WorkspaceKindUV, ws.Kind)
				require.NoError(t, CheckSDKVersion(dir, ProjectTypePythonUV, map[string]string{"python-min-sdk-version": "1.6.0", "node-min-sdk-version": "1.6.0"}, ws))
				_, _, err = GenerateDockerArtifacts(dir, ProjectTypePythonUV, map[string]string{"any": "value"}, true, ws)
				require.NoError(t, err)
			}
		})
	}
}

func TestPnpmWorkspaceInstallInputs(t *testing.T) {
	for _, rootAgent := range []bool{false, true} {
		t.Run(map[bool]string{false: "member without root manifest", true: "root agent"}[rootAgent], func(t *testing.T) {
			rel := "apps/agent"
			if rootAgent {
				rel = "."
			}
			root := writeWorkspaceFiles(t, map[string]string{"pnpm-workspace.yaml": "packages: ['{apps,packages}/*']", filepath.Join(rel, "package.json"): `{"name":"agent","dependencies":{"shared":"workspace:*"}}`, "packages/shared/package.json": `{"name":"shared"}`, "apps/playground/package.json": `{"name":"playground"}`, ".gitignore": "apps/playground/\n", "patches/shared.patch": "patch"})
			ws, err := ResolveWorkspace(filepath.Join(root, rel), root)
			require.NoError(t, err)
			detected, err := DetectWorkspace(filepath.Join(root, rel))
			require.NoError(t, err)
			require.NotNil(t, detected)
			docker, _, err := GenerateDockerArtifacts(filepath.Join(root, rel), ProjectTypeNode, map[string]string{"any": "value"}, true, ws)
			require.NoError(t, err)
			text := string(docker)
			require.Contains(t, text, "pnpm deploy")
			require.Contains(t, text, "npm install -g pnpm@10\n")
			require.Less(t, strings.Index(text, "COPY . ."), strings.Index(text, "RUN pnpm install"))
			require.NotContains(t, text, `COPY ["apps/playground/package.json"`)
		})
	}
}

func TestWorkspaceSourceRejectsEscapingSymlinks(t *testing.T) {
	for _, name := range []string{"Dockerfile", ".dockerignore", "Dockerfile.dockerignore"} {
		t.Run(name, func(t *testing.T) {
			root := writeWorkspaceFiles(t, map[string]string{"apps/agent/Dockerfile": "FROM node"})
			outside := writeWorkspaceFiles(t, map[string]string{"secret": "secret"})
			target := filepath.Join(root, "apps/agent", name)
			require.NoError(t, os.RemoveAll(target))
			require.NoError(t, os.Symlink(filepath.Join(outside, "secret"), target))
			_, err := WorkspaceSource(&Workspace{Root: root, AgentRel: "apps/agent"})
			require.Error(t, err)
		})
	}
}

func TestWorkspaceGenerationPreservesIgnore(t *testing.T) {
	root := writeWorkspaceFiles(t, map[string]string{"pnpm-workspace.yaml": "packages: ['apps/*']", "package.json": "{}", "apps/agent/package.json": `{"name":"agent"}`, ".dockerignore": "credentials/\n", "credentials/token": "root-excluded-secret"})
	dir := filepath.Join(root, "apps/agent")
	ws, err := DetectWorkspace(dir)
	require.NoError(t, err)
	_, generatedIgnore, err := GenerateDockerArtifacts(dir, ProjectTypeNode, map[string]string{"any": "value"}, true, ws)
	require.NoError(t, err)
	require.Contains(t, string(generatedIgnore), "credentials/")
	require.NoError(t, CreateDockerfile(dir, ProjectTypeNode, map[string]string{"any": "value"}, true, ws))
	require.NoError(t, CreateDockerIgnoreFile(dir, ProjectTypeNode, ws))
	source, err := WorkspaceSource(ws)
	require.NoError(t, err)
	ignore, err := fs.ReadFile(source, ".dockerignore")
	require.NoError(t, err)
	require.Contains(t, string(ignore), "credentials/")
	require.Equal(t, generatedIgnore, ignore)
	var archive bytes.Buffer
	require.NoError(t, cloudagents.CreateSourceTarball(source, nil, &archive))
	reader, err := gzip.NewReader(&archive)
	require.NoError(t, err)
	defer reader.Close()
	contents, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.NotContains(t, string(contents), "root-excluded-secret")
}

func TestUvLockTransitiveSDK(t *testing.T) {
	root := writeWorkspaceFiles(t, map[string]string{"uv.lock": `version = 1
[[package]]
name = "agent"
version = "0.1.0"
source = { editable = "apps/agent" }
dependencies = [{name = "common", source = { editable = "packages/common" }}]
[[package]]
name = "common"
version = "0.1.0"
source = { editable = "packages/common" }
dependencies = [{name = "agent"}, {name = "livekit-agents", version = "1.6.7", source = {registry = "https://pypi.org/simple"}}]
[[package]]
name = "unrelated"
version = "0.1.0"
source = { editable = "apps/unrelated" }
dependencies = [{name = "livekit-agents", version = "0.1.0"}]
[[package]]
name = "common"
version = "0.1.0"
source = { registry = "https://pypi.org/simple" }
dependencies = [{name = "livekit-agents", version = "0.1.0"}]
[[package]]
name = "livekit-agents"
version = "0.1.0"
source = {registry = "https://pypi.org/simple"}
[[package]]
name = "livekit-agents"
version = "1.6.7"
source = {registry = "https://pypi.org/simple"}
`})
	result := checkUvLock(filepath.Join(root, "uv.lock"), "1.6.0", "apps/agent")
	require.NoError(t, result.Error)
	require.Equal(t, "1.6.7", result.Version)
	require.True(t, result.Satisfied)
}

func TestUVRootAgentDockerArtifacts(t *testing.T) {
	root := writeWorkspaceFiles(t, map[string]string{"pyproject.toml": "[project]\nname = 'agent'\n[tool.uv.workspace]\nmembers = ['packages/*']", "main.py": "from livekit.agents import AgentSession"})
	ws, err := ResolveWorkspace(root, root)
	require.NoError(t, err)
	docker, ignore, err := GenerateDockerArtifacts(root, ProjectTypePythonUV, map[string]string{"any": "value"}, true, ws)
	require.NoError(t, err)
	require.Contains(t, string(docker), "uv sync --frozen --no-dev --package 'agent'")
	require.Contains(t, string(ignore), "**/.venv")
}

func TestWorkspaceBraceGlobs(t *testing.T) {
	for _, pattern := range []string{"{apps,packages}/*", "{apps,{services,packages}}/**", "{ignored/*,packages/**}"} {
		require.True(t, matchWorkspaceGlob(pattern, "packages/shared"), pattern)
	}
	require.False(t, matchesWorkspaceMember("packages/private", []string{"{apps,packages}/*", "!{apps,packages}/private"}, nil))
	require.False(t, matchWorkspaceGlob("{apps,packages}/*", "packages/shared/nested"))
}

func TestWorkspaceSourceAllowsInternalSymlinks(t *testing.T) {
	for _, absolute := range []bool{false, true} {
		for _, name := range []string{"Dockerfile", ".dockerignore", "Dockerfile.dockerignore"} {
			t.Run(fmt.Sprintf("%s/absolute=%t", name, absolute), func(t *testing.T) {
				root := writeWorkspaceFiles(t, map[string]string{"shared/" + name: "shared contents", "apps/agent/Dockerfile": "FROM node"})
				target := "../../shared/" + name
				if absolute {
					target = filepath.Join(root, "shared", name)
				}
				link := filepath.Join(root, "apps/agent", name)
				require.NoError(t, os.RemoveAll(link))
				require.NoError(t, os.Symlink(target, link))
				source, err := WorkspaceSource(&Workspace{Root: root, AgentRel: "apps/agent"})
				require.NoError(t, err)
				overlay := name
				if name == "Dockerfile.dockerignore" {
					overlay = ".dockerignore"
				}
				contents, err := fs.ReadFile(source, overlay)
				require.NoError(t, err)
				require.Equal(t, "shared contents", string(contents))
			})
		}
	}
}

func TestWorkspaceEntrypointUsesRootIgnorePaths(t *testing.T) {
	root := writeWorkspaceFiles(t, map[string]string{
		"pyproject.toml":            "[tool.uv.workspace]\nmembers = ['apps/*']",
		"apps/agent/pyproject.toml": "[project]\nname = 'agent'",
		"apps/agent/main.py":        "print('excluded')",
		"apps/agent/src/worker.py":  "print('included')",
		".dockerignore":             "apps/agent/main.py\n",
	})
	dir := filepath.Join(root, "apps/agent")
	ws, err := ResolveWorkspace(dir, root)
	require.NoError(t, err)
	docker, _, err := GenerateDockerArtifacts(dir, ProjectTypePythonUV, map[string]string{"any": "value"}, true, ws)
	require.NoError(t, err)
	require.Contains(t, string(docker), `"src/worker.py", "start"`)
	require.NotContains(t, string(docker), `"main.py", "start"`)
}

func TestUvLockSelectedExtras(t *testing.T) {
	for _, extra := range []string{"", "voice"} {
		t.Run("extra="+extra, func(t *testing.T) {
			selection := ""
			if extra != "" {
				selection = `, extra = ["` + extra + `"]`
			}
			root := writeWorkspaceFiles(t, map[string]string{"uv.lock": `
[[package]]
name = "agent"
source = { editable = "apps/agent" }
dependencies = [{name = "common"}, {name = "wrapper"}]
[[package]]
name = "wrapper"
dependencies = [{name = "common"` + selection + `}]
[[package]]
name = "common"
[package.optional-dependencies]
voice = [{name = "bridge", extra = ["sdk"]}]
unused = [{name = "livekit-agents", version = "0.1.0"}]
[[package]]
name = "bridge"
dependencies = [{name = "common", extra = ["voice"]}]
[package.optional-dependencies]
sdk = [{name = "livekit-agents", version = "1.6.7"}]
[[package]]
name = "livekit-agents"
version = "1.6.7"
[[package]]
name = "livekit-agents"
version = "0.1.0"
`})
			result := checkUvLock(filepath.Join(root, "uv.lock"), "1.6.0", "apps/agent")
			require.NoError(t, result.Error)
			if extra == "voice" {
				require.Equal(t, "1.6.7", result.Version)
				require.True(t, result.Satisfied)
			} else {
				require.Empty(t, result.Version)
			}
		})
	}
}

func TestUvLockPlatformSpecificExtras(t *testing.T) {
	for _, extraVersion := range []string{"1.6.6", "1.7.0", "1.5.0"} {
		t.Run(extraVersion, func(t *testing.T) {
			root := writeWorkspaceFiles(t, map[string]string{
				"apps/agent/pyproject.toml": "[project]\nname = \"agent\"\nversion = \"0.1.0\"\ndependencies = [\"wrapper[voice]\"]\n",
				"uv.lock": `
[[package]]
name = "agent"
source = { editable = "apps/agent" }
dependencies = [{name = "wrapper", extra = ["voice"]}]
[[package]]
name = "wrapper"
dependencies = [{name = "livekit-agents", version = "1.6.7", marker = "sys_platform == 'linux'"}]
[package.optional-dependencies]
voice = [{name = "livekit-agents", version = "` + extraVersion + `", marker = "sys_platform != 'linux'"}]
unused = [{name = "livekit-agents", version = "0.1.0"}]
[[package]]
name = "livekit-agents"
version = "1.6.7"
[[package]]
name = "livekit-agents"
version = "` + extraVersion + `"
[[package]]
name = "livekit-agents"
version = "0.1.0"
`,
			})
			result := checkUvLock(filepath.Join(root, "uv.lock"), "1.6.0", "apps/agent")
			require.NoError(t, result.Error)
			expectedVersion := "1.6.7"
			if extraVersion != "1.7.0" {
				expectedVersion = extraVersion
			}
			require.Equal(t, expectedVersion, result.Version)
			require.Equal(t, extraVersion != "1.5.0", result.Satisfied)
			err := CheckSDKVersion(filepath.Join(root, "apps/agent"), ProjectTypePythonUV, map[string]string{
				"python-min-sdk-version": "1.6.0",
				"node-min-sdk-version":   "1.6.0",
			}, &Workspace{Root: root, AgentRel: "apps/agent"})
			if extraVersion == "1.5.0" {
				require.ErrorContains(t, err, "version 1.5.0 is too old")
			} else {
				require.NoError(t, err)
			}
		})
	}
}
