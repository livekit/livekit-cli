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
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"gopkg.in/yaml.v3"
)

type WorkspaceKind string

const (
	WorkspaceKindPnpm WorkspaceKind = "pnpm"
	WorkspaceKindNpm  WorkspaceKind = "npm"
	WorkspaceKindYarn WorkspaceKind = "yarn"
	WorkspaceKindUV   WorkspaceKind = "uv"
	// WorkspaceKindExplicit is a root supplied without a workspace manifest.
	WorkspaceKindExplicit WorkspaceKind = "explicit"
)

// Workspace separates the build context from the directory holding livekit.toml.
// Root is absolute and AgentRel is slash-separated, relative to Root.
type Workspace struct {
	Root     string
	AgentRel string
	Kind     WorkspaceKind
}

// DetectWorkspace returns the nearest workspace that lists agentDir as a member.
// It returns nil when no workspace includes the agent. A workspace root itself
// is also a member, so commands run at the root retain their existing context.
func DetectWorkspace(agentDir string) (*Workspace, error) {
	agent, err := workspaceDir(agentDir)
	if err != nil {
		return nil, err
	}
	projectType, _ := DetectProjectType(os.DirFS(agent))
	for root := agent; ; root = filepath.Dir(root) {
		kind, members, excludes, err := workspaceManifest(root, projectType)
		if err != nil {
			return nil, err
		}
		rel, err := filepath.Rel(root, agent)
		if err != nil {
			return nil, err
		}
		rel = filepath.ToSlash(rel)
		if kind != "" && (rel == "." || matchesWorkspaceMember(rel, members, excludes)) {
			return &Workspace{Root: root, AgentRel: rel, Kind: kind}, nil
		}
		if filepath.Dir(root) == root {
			return nil, nil
		}
	}
}

// ResolveWorkspace uses an explicit root when supplied, otherwise it detects a
// workspace. Relative roots are resolved against the process working directory.
// The explicit root need not declare a workspace or list the agent as a member.
func ResolveWorkspace(agentDir, root string) (*Workspace, error) {
	if root == "" {
		return DetectWorkspace(agentDir)
	}
	agent, err := workspaceDir(agentDir)
	if err != nil {
		return nil, err
	}
	root, err = workspaceDir(root)
	if err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(root, agent)
	if err != nil {
		return nil, err
	}
	if !filepath.IsLocal(rel) {
		return nil, fmt.Errorf("agent directory %s is outside workspace root %s", agentDir, root)
	}
	projectType, _ := DetectProjectType(os.DirFS(agent))
	kind, _, _, err := workspaceManifest(root, projectType)
	if err != nil {
		return nil, err
	}
	if kind == "" {
		kind = WorkspaceKindExplicit
	}
	return &Workspace{Root: root, AgentRel: filepath.ToSlash(rel), Kind: kind}, nil
}

func workspaceDir(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("resolve workspace directory %s: %w", dir, err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("workspace path %s is not a directory", dir)
	}
	return resolved, nil
}

func workspaceManifest(root string, projectType ProjectType) (WorkspaceKind, []string, []string, error) {
	if projectType.IsPython() {
		return uvWorkspaceManifest(root)
	}
	data, err := os.ReadFile(filepath.Join(root, "pnpm-workspace.yaml"))
	if err == nil {
		var doc struct {
			Packages []string `yaml:"packages"`
		}
		if err := yaml.Unmarshal(data, &doc); err != nil {
			return "", nil, nil, fmt.Errorf("parse %s: %w", filepath.Join(root, "pnpm-workspace.yaml"), err)
		}
		return WorkspaceKindPnpm, doc.Packages, nil, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", nil, nil, err
	}
	data, err = os.ReadFile(filepath.Join(root, "package.json"))
	if err == nil {
		var doc struct {
			Workspaces     json.RawMessage `json:"workspaces"`
			PackageManager string          `json:"packageManager"`
		}
		if err := json.Unmarshal(data, &doc); err != nil {
			return "", nil, nil, fmt.Errorf("parse %s: %w", filepath.Join(root, "package.json"), err)
		}
		if len(doc.Workspaces) > 0 && string(doc.Workspaces) != "null" {
			var members []string
			if err := json.Unmarshal(doc.Workspaces, &members); err != nil {
				var object struct {
					Packages []string `json:"packages"`
				}
				if err := json.Unmarshal(doc.Workspaces, &object); err != nil {
					return "", nil, nil, fmt.Errorf("parse workspaces in %s: %w", filepath.Join(root, "package.json"), err)
				}
				members = object.Packages
			}
			kind := WorkspaceKindNpm
			_, yarnErr := os.Stat(filepath.Join(root, "yarn.lock"))
			if strings.HasPrefix(doc.PackageManager, "yarn@") || yarnErr == nil {
				kind = WorkspaceKindYarn
			}
			return kind, members, nil, nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", nil, nil, err
	}
	if projectType.IsNode() {
		return "", nil, nil, nil
	}
	return uvWorkspaceManifest(root)
}

func uvWorkspaceManifest(root string) (WorkspaceKind, []string, []string, error) {
	data, err := os.ReadFile(filepath.Join(root, "pyproject.toml"))
	if err == nil {
		var doc struct {
			Tool struct {
				UV struct {
					Workspace *struct {
						Members []string `toml:"members"`
						Exclude []string `toml:"exclude"`
					} `toml:"workspace"`
				} `toml:"uv"`
			} `toml:"tool"`
		}
		if err := toml.Unmarshal(data, &doc); err != nil {
			return "", nil, nil, fmt.Errorf("parse %s: %w", filepath.Join(root, "pyproject.toml"), err)
		}
		if ws := doc.Tool.UV.Workspace; ws != nil {
			return WorkspaceKindUV, ws.Members, ws.Exclude, nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", nil, nil, err
	}
	return "", nil, nil, nil
}

func matchesWorkspaceMember(rel string, members, excludes []string) bool {
	included := false
	for _, pattern := range members {
		if strings.HasPrefix(pattern, "!") {
			excludes = append(excludes, strings.TrimPrefix(pattern, "!"))
		} else if matchWorkspaceGlob(pattern, rel) {
			included = true
		}
	}
	for _, pattern := range excludes {
		if matchWorkspaceGlob(pattern, rel) {
			return false
		}
	}
	return included
}

// Match whole directory paths, with ** matching zero or more path components.
// Unlike an ignore pattern, apps/* must not include apps/agent/nested.
func matchWorkspaceGlob(pattern, name string) bool {
	// Expand brace alternatives before splitting paths, including nested braces.
	if start := strings.IndexByte(pattern, '{'); start >= 0 {
		depth, optionStart := 0, start+1
		var options []string
		for i := start; i < len(pattern); i++ {
			switch pattern[i] {
			case '{':
				depth++
			case ',':
				if depth == 1 {
					options = append(options, pattern[optionStart:i])
					optionStart = i + 1
				}
			case '}':
				depth--
				if depth == 0 {
					options = append(options, pattern[optionStart:i])
					for _, option := range options {
						if matchWorkspaceGlob(pattern[:start]+option+pattern[i+1:], name) {
							return true
						}
					}
					return false
				}
			}
		}
		return false
	}
	pattern = strings.TrimSuffix(strings.TrimPrefix(pattern, "./"), "/")
	parts := strings.SplitN(pattern, "/", 2)
	names := strings.SplitN(name, "/", 2)
	if parts[0] == "**" {
		if len(parts) == 1 {
			return true
		}
		return matchWorkspaceGlob(parts[1], name) || (len(names) == 2 && matchWorkspaceGlob(pattern, names[1]))
	}
	matched, err := path.Match(parts[0], names[0])
	if err != nil || !matched {
		return false
	}
	if len(parts) == 1 || len(names) == 1 {
		return len(parts) == len(names)
	}
	return matchWorkspaceGlob(parts[1], names[1])
}
