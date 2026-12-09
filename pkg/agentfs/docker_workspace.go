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
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// An explicitly resolved workspace takes precedence over automatic detection.
func dockerWorkspace(dir string, workspaces []*Workspace) (*Workspace, error) {
	if len(workspaces) != 0 {
		return workspaces[0], nil
	}
	return DetectWorkspace(dir)
}

func dockerJSON(value any) (string, error) {
	data, err := json.Marshal(value)
	return string(data), err
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

func generateWorkspaceDockerArtifacts(dir string, projectType ProjectType, skipPrompts bool, workspace *Workspace) ([]byte, []byte, error) {
	var example, name string
	data := struct {
		PackageName string
		AgentDir    string
		ProgramMain string
		PnpmVersion string
		PnpmLegacy  bool
		Manifests   [][]string
	}{AgentDir: path.Join("/app", workspace.AgentRel), PnpmVersion: "10", PnpmLegacy: true}
	switch {
	case workspace.Kind == WorkspaceKindPnpm && projectType.IsNode():
		example = "node.pnpm-workspace"
		manifest, err := os.ReadFile(filepath.Join(dir, "package.json"))
		if err != nil {
			return nil, nil, err
		}
		var member struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(manifest, &member); err != nil {
			return nil, nil, err
		}
		name = member.Name
		manifest, err = os.ReadFile(filepath.Join(workspace.Root, "package.json"))
		if err != nil {
			return nil, nil, err
		}
		var root struct {
			PackageManager string `json:"packageManager"`
		}
		if err := json.Unmarshal(manifest, &root); err != nil {
			return nil, nil, err
		}
		if root.PackageManager != "" {
			version := regexp.MustCompile(`^pnpm@(\d+)\.\d+\.\d+(?:\+sha\d+\.[a-fA-F0-9]+)?$`).FindStringSubmatch(root.PackageManager)
			if version == nil {
				return nil, nil, fmt.Errorf("unsupported packageManager %q: use a pnpm release version or provide a Dockerfile", root.PackageManager)
			}
			major, _ := strconv.Atoi(version[1])
			if major < 9 {
				return nil, nil, fmt.Errorf("workspace Dockerfile generation requires pnpm 9 or later; provide a Dockerfile for %s", root.PackageManager)
			}
			data.PnpmVersion = strings.Split(strings.TrimPrefix(root.PackageManager, "pnpm@"), "+")[0]
			data.PnpmLegacy = major >= 10
		}
		_, members, excludes, err := workspaceManifest(workspace.Root)
		if err != nil {
			return nil, nil, err
		}
		// Preserve each manifest's path so frozen installs can resolve workspace links.
		err = filepath.WalkDir(workspace.Root, func(file string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				switch entry.Name() {
				case "node_modules", ".git", ".venv":
					return filepath.SkipDir
				}
				return nil
			}
			if entry.Name() != "package.json" {
				return nil
			}
			rel, err := filepath.Rel(workspace.Root, file)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			parent := path.Dir(rel)
			if parent == "." || matchesWorkspaceMember(parent, members, excludes) {
				data.Manifests = append(data.Manifests, []string{rel, parent + "/"})
			}
			return nil
		})
		if err != nil {
			return nil, nil, err
		}
	case workspace.Kind == WorkspaceKindUV && projectType.IsPython():
		example = "python.uv-workspace"
		manifest, err := os.ReadFile(filepath.Join(dir, "pyproject.toml"))
		if err != nil {
			return nil, nil, err
		}
		var member struct {
			Project struct {
				Name string `toml:"name"`
			} `toml:"project"`
		}
		if err := toml.Unmarshal(manifest, &member); err != nil {
			return nil, nil, err
		}
		name = member.Project.Name
	default:
		return nil, nil, fmt.Errorf("dockerfile generation for %s workspaces is not supported; provide a Dockerfile in %s with COPY paths relative to %s", workspace.Kind, dir, workspace.Root)
	}
	if strings.TrimSpace(name) == "" {
		return nil, nil, fmt.Errorf("workspace member in %s must declare a package name", dir)
	}
	data.PackageName = name
	content, err := embedfs.ReadFile("examples/" + example + ".Dockerfile")
	if err != nil {
		return nil, nil, err
	}
	ignore, err := embedfs.ReadFile("examples/" + example + ".dockerignore")
	if err != nil {
		return nil, nil, err
	}
	if projectType.IsPython() {
		// Selection is scoped to the member, even though the Docker build uses the root.
		data.ProgramMain, err = findEntrypoint(dir, ignore, ProjectTypePythonUV, skipPrompts)
		if err != nil {
			return nil, nil, err
		}
	}
	content, err = renderDockerfile(content, data)
	return content, ignore, err
}
