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
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/livekit/server-sdk-go/v2/pkg/cloudagents"
)

func TestWorkspaceDirectoryEntryInfo(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "nested")
	require.NoError(t, os.Mkdir(dir, 0755))
	info, err := os.Stat(dir)
	require.NoError(t, err)
	// Model Windows returning cached directory metadata from ReadDir.
	entry := workspaceDirectoryEntry{
		DirEntry: fs.FileInfoToDirEntry(info),
		root:     workspaceRootFS(root),
		name:     "nested",
	}
	modified := info.ModTime().Add(-time.Hour)
	require.NoError(t, os.Chtimes(dir, modified, modified))
	got, err := entry.Info()
	require.NoError(t, err)
	want, err := fs.Stat(workspaceRootFS(root), "nested")
	require.NoError(t, err)
	require.NotEqual(t, info.ModTime(), want.ModTime())
	require.Equal(t, want.ModTime(), got.ModTime())
	require.Equal(t, want.Size(), got.Size())
	require.Equal(t, want.Mode(), got.Mode())
}

func TestWorkspaceSource(t *testing.T) {
	for _, tt := range []struct {
		name, agentRel         string
		files                  map[string]string
		wantIgnore, wantShared bool
	}{
		{name: "Dockerfile ignore wins", agentRel: "apps/agent", files: map[string]string{"apps/agent/Dockerfile.dockerignore": "root-only\n", "apps/agent/.dockerignore": "packages/shared\n", ".dockerignore": "packages/shared\n"}, wantIgnore: true, wantShared: true},
		{name: "agent ignore wins", agentRel: "apps/agent", files: map[string]string{"apps/agent/.dockerignore": "root-only\n", ".dockerignore": "packages/shared\n"}, wantIgnore: true, wantShared: true},
		{name: "root ignore fallback", agentRel: "apps/agent", files: map[string]string{".dockerignore": "packages/shared\n"}, wantIgnore: true},
		{name: "no ignore", agentRel: "apps/agent", wantShared: true},
		{name: "root agent", agentRel: ".", files: map[string]string{"Dockerfile.dockerignore": "root-only\n", ".dockerignore": "packages/shared\n"}, wantIgnore: true, wantShared: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			files := map[string]string{"Dockerfile": "root dockerfile", "packages/shared/value": "shared", "root-only": "root", "node_modules/pkg/index.js": "dependency", "apps/agent/.venv/lib/pkg.py": "dependency", "apps/agent/livekit.toml": "secret", "livekit.toml": "secret"}
			files[filepath.ToSlash(filepath.Join(tt.agentRel, "Dockerfile"))] = "agent dockerfile"
			for name, content := range tt.files {
				files[name] = content
			}
			for name, content := range files {
				file := filepath.Join(root, filepath.FromSlash(name))
				require.NoError(t, os.MkdirAll(filepath.Dir(file), 0755))
				require.NoError(t, os.WriteFile(file, []byte(content), 0644))
			}
			source, err := WorkspaceSource(&Workspace{Root: root, AgentRel: tt.agentRel})
			require.NoError(t, err)
			require.NoError(t, fstest.TestFS(source, "Dockerfile", "packages/shared/value"))
			content, err := fs.ReadFile(source, "Dockerfile")
			require.NoError(t, err)
			require.Equal(t, "agent dockerfile", string(content))
			var archive bytes.Buffer
			require.NoError(t, cloudagents.CreateSourceTarball(source, []string{"**/livekit.toml"}, &archive))
			gzipReader, err := gzip.NewReader(&archive)
			require.NoError(t, err)
			defer gzipReader.Close()
			reader := tar.NewReader(gzipReader)
			uploaded := map[string]string{}
			for {
				header, err := reader.Next()
				if err == io.EOF {
					break
				}
				require.NoError(t, err)
				if header.Typeflag != tar.TypeReg {
					continue
				}
				data, err := io.ReadAll(reader)
				require.NoError(t, err)
				uploaded[header.Name] = string(data)
			}
			require.Equal(t, "agent dockerfile", uploaded["Dockerfile"])
			require.Equal(t, tt.wantShared, uploaded["packages/shared/value"] == "shared")
			require.NotContains(t, uploaded, "node_modules/pkg/index.js")
			require.NotContains(t, uploaded, "apps/agent/.venv/lib/pkg.py")
			require.NotContains(t, uploaded, "apps/agent/livekit.toml")
			require.NotContains(t, uploaded, "livekit.toml")
			_, err = fs.Stat(source, ".dockerignore")
			if tt.wantIgnore {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, fs.ErrNotExist)
			}
			// Preparing and archiving the overlay never writes to the workspace.
			data, err := os.ReadFile(filepath.Join(root, "Dockerfile"))
			require.NoError(t, err)
			require.Equal(t, files["Dockerfile"], string(data))
		})
	}
}

func TestWorkspaceSourceErrors(t *testing.T) {
	root := t.TempDir()
	_, err := WorkspaceSource(&Workspace{Root: root, AgentRel: "apps/agent"})
	require.ErrorIs(t, err, fs.ErrNotExist)
	require.NoError(t, os.MkdirAll(filepath.Join(root, "apps/agent/.dockerignore"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "apps/agent/Dockerfile"), []byte("FROM node"), 0644))
	_, err = WorkspaceSource(&Workspace{Root: root, AgentRel: "apps/agent"})
	require.ErrorIs(t, err, fs.ErrInvalid)
}
