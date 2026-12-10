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
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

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
		if err != nil && !os.IsNotExist(err) {
			return nil, nil, err
		}
		var root struct {
			PackageManager string `json:"packageManager"`
		}
		if err == nil {
			if err := json.Unmarshal(manifest, &root); err != nil {
				return nil, nil, err
			}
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
	ignore, err = workspaceDockerIgnore(workspace, ignore)
	if err != nil {
		return nil, nil, err
	}
	if projectType.IsPython() {
		// Selection is scoped to the member, even though the Docker build uses the root.
		data.ProgramMain, err = findEntrypointInContext(dir, ignore, ProjectTypePythonUV, skipPrompts, workspace.AgentRel)
		if err != nil {
			return nil, nil, err
		}
	}
	content, err = renderDockerfile(content, data)
	return content, ignore, err
}
