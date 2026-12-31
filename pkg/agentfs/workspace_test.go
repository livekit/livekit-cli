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
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDetectWorkspace(t *testing.T) {
	tests := []struct {
		name      string
		files     map[string]string
		agent     string
		root      string
		kind      WorkspaceKind
		wantError bool
	}{
		{name: "pnpm", files: map[string]string{"pnpm-workspace.yaml": "packages: [apps/*, packages/*]"}, agent: "apps/agent", kind: WorkspaceKindPnpm},
		{name: "npm", files: map[string]string{"package.json": `{"workspaces":["apps/*"]}`}, agent: "apps/agent", kind: WorkspaceKindNpm},
		{name: "yarn package manager", files: map[string]string{"package.json": `{"packageManager":"yarn@4.9.0","workspaces":["apps/*"]}`}, agent: "apps/agent", kind: WorkspaceKindYarn},
		{name: "yarn classic", files: map[string]string{"package.json": `{"workspaces":{"packages":["apps/*"],"nohoist":["**"]}}`, "yarn.lock": ""}, agent: "apps/agent", kind: WorkspaceKindYarn},
		{name: "uv", files: map[string]string{"pyproject.toml": "[tool.uv.workspace]\nmembers = ['apps/*']"}, agent: "apps/agent", kind: WorkspaceKindUV},
		{name: "uv excluded", files: map[string]string{"pyproject.toml": "[tool.uv.workspace]\nmembers = ['apps/*']\nexclude = ['apps/agent']"}, agent: "apps/agent"},
		{name: "pnpm excluded", files: map[string]string{"pnpm-workspace.yaml": "packages: ['!apps/agent', 'apps/*']"}, agent: "apps/agent"},
		{name: "nested non-member", files: map[string]string{"package.json": `{"workspaces":["apps/*"]}`}, agent: "apps/agent/nested"},
		{name: "unlisted agent", files: map[string]string{"package.json": `{"workspaces":["packages/*"]}`}, agent: "apps/agent"},
		{name: "recursive glob", files: map[string]string{"pnpm-workspace.yaml": "packages: ['apps/**/agent']"}, agent: "apps/team/voice/agent", kind: WorkspaceKindPnpm},
		{name: "recursive glob zero components", files: map[string]string{"pnpm-workspace.yaml": "packages: ['apps/**/agent']"}, agent: "apps/agent", kind: WorkspaceKindPnpm},
		{name: "workspace root", files: map[string]string{"pnpm-workspace.yaml": "packages: ['apps/*']"}, agent: ".", kind: WorkspaceKindPnpm},
		{name: "nearest member workspace", files: map[string]string{"pnpm-workspace.yaml": "packages: ['apps/**']", "apps/package.json": `{"workspaces":["agent"]}`}, agent: "apps/agent", root: "apps", kind: WorkspaceKindNpm},
		{name: "non-member inner workspace", files: map[string]string{"pnpm-workspace.yaml": "packages: ['apps/**']", "apps/package.json": `{"workspaces":["other"]}`}, agent: "apps/agent", kind: WorkspaceKindPnpm},
		{name: "standalone", files: map[string]string{"apps/agent/package.json": `{"name":"agent"}`}, agent: "apps/agent"},
		{name: "no manifests", agent: "apps/agent"},
		{name: "malformed pnpm", files: map[string]string{"pnpm-workspace.yaml": "packages: ["}, agent: "apps/agent", wantError: true},
		{name: "malformed npm", files: map[string]string{"package.json": `{"workspaces":42}`}, agent: "apps/agent", wantError: true},
		{name: "malformed uv", files: map[string]string{"pyproject.toml": "[tool.uv.workspace"}, agent: "apps/agent", wantError: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			for name, content := range tt.files {
				filename := filepath.Join(root, filepath.FromSlash(name))
				require.NoError(t, os.MkdirAll(filepath.Dir(filename), 0755))
				require.NoError(t, os.WriteFile(filename, []byte(content), 0644))
			}
			agent := filepath.Join(root, filepath.FromSlash(tt.agent))
			require.NoError(t, os.MkdirAll(agent, 0755))
			ws, err := DetectWorkspace(agent)
			if tt.wantError {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			if tt.kind == "" {
				require.Nil(t, ws)
				return
			}
			wantRoot, err := filepath.EvalSymlinks(filepath.Join(root, tt.root))
			require.NoError(t, err)
			rel, err := filepath.Rel(filepath.Join(root, tt.root), agent)
			require.NoError(t, err)
			require.Equal(t, &Workspace{Root: wantRoot, AgentRel: filepath.ToSlash(rel), Kind: tt.kind}, ws)
		})
	}
}

func TestResolveWorkspace(t *testing.T) {
	root := t.TempDir()
	agent := filepath.Join(root, "apps", "agent")
	require.NoError(t, os.MkdirAll(agent, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"workspaces":["other/*"]}`), 0644))
	t.Chdir(root)
	for _, tt := range []struct {
		name, agent, root string
		kind              WorkspaceKind
		wantError         string
	}{
		{name: "relative override non-member", agent: "apps/agent", root: ".", kind: WorkspaceKindNpm},
		{name: "absolute override", agent: agent, root: root, kind: WorkspaceKindNpm},
		{name: "no manifest", agent: agent, root: agent, kind: WorkspaceKindExplicit},
		{name: "outside root", agent: root, root: agent, wantError: "outside workspace root"},
		{name: "missing root", agent: agent, root: "missing", wantError: "resolve workspace directory"},
		{name: "root is file", agent: agent, root: "package.json", wantError: "not a directory"},
		{name: "missing agent", agent: "missing", root: root, wantError: "resolve workspace directory"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ws, err := ResolveWorkspace(tt.agent, tt.root)
			if tt.wantError != "" {
				require.ErrorContains(t, err, tt.wantError)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.kind, ws.Kind)
			wantRoot, err := filepath.Abs(tt.root)
			require.NoError(t, err)
			wantRoot, err = filepath.EvalSymlinks(wantRoot)
			require.NoError(t, err)
			require.Equal(t, wantRoot, ws.Root)
			wantAgent, err := filepath.EvalSymlinks(agent)
			require.NoError(t, err)
			require.Equal(t, wantAgent, filepath.Clean(filepath.Join(ws.Root, ws.AgentRel)))
		})
	}
}

func TestWorkspaceSymlinks(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "pnpm-workspace.yaml"), []byte("packages: ['apps/*']"), 0644))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "apps"), 0755))
	link := filepath.Join(root, "apps", "agent")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	ws, err := DetectWorkspace(link)
	require.NoError(t, err)
	require.Nil(t, ws)
	_, err = ResolveWorkspace(link, root)
	require.ErrorContains(t, err, "outside workspace root")
}
