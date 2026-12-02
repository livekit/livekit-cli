// Copyright 2025 LiveKit, Inc.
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
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/livekit/livekit-cli/v2/pkg/util"
	"github.com/pelletier/go-toml/v2"
)

type Language string

const (
	LanguageAuto   Language = ""
	LanguagePython Language = "python"
	LanguageNode   Language = "node"
)

func ParseLanguage(s string) (Language, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case string(LanguagePython):
		return LanguagePython, nil
	case string(LanguageNode):
		return LanguageNode, nil
	default:
		return "", fmt.Errorf("unsupported language %q (expected one of: python, node)", s)
	}
}

type ProjectType string

const (
	ProjectTypePythonPip ProjectType = "python.pip"
	ProjectTypePythonUV  ProjectType = "python.uv"
	ProjectTypeNode      ProjectType = "node"
	ProjectTypeUnknown   ProjectType = "unknown"
)

func (p ProjectType) IsPython() bool {
	return p == ProjectTypePythonPip || p == ProjectTypePythonUV
}

func (p ProjectType) IsNode() bool {
	return p == ProjectTypeNode
}

func (p ProjectType) Lang() string {
	switch {
	case p.IsPython():
		return "Python"
	case p.IsNode():
		return "Node.js"
	default:
		return ""
	}
}

func (p ProjectType) FileExt() string {
	switch {
	case p.IsPython():
		return ".py"
	case p.IsNode():
		return ".js"
	default:
		return ""
	}
}

func (p ProjectType) DefaultEntrypoint() string {
	switch {
	case p.IsPython():
		return "agent.py"
	case p.IsNode():
		return "agent.js"
	default:
		return ""
	}
}

func detectNodeProjectType(dir fs.FS) (ProjectType, bool) {
	if util.FileExists(dir, "package.json") {
		return ProjectTypeNode, true
	}
	return ProjectTypeUnknown, false
}

func detectPythonProjectType(dir fs.FS) (ProjectType, bool) {
	if util.FileExists(dir, "uv.lock") {
		return ProjectTypePythonUV, true
	}
	if util.FileExists(dir, "poetry.lock") || util.FileExists(dir, "Pipfile.lock") {
		return ProjectTypePythonPip, true // We can treat as pip-compatible
	}
	if util.FileExists(dir, "requirements.txt") {
		return ProjectTypePythonPip, true
	}
	if util.FileExists(dir, "pyproject.toml") {
		data, err := fs.ReadFile(dir, "pyproject.toml")
		if err == nil {
			var doc map[string]any
			if err := toml.Unmarshal(data, &doc); err == nil {
				if tool, ok := doc["tool"].(map[string]any); ok {
					if _, hasPoetry := tool["poetry"]; hasPoetry {
						return ProjectTypePythonPip, true
					}
					if _, hasPdm := tool["pdm"]; hasPdm {
						return ProjectTypePythonPip, true
					}
					if _, hasHatch := tool["hatch"]; hasHatch {
						return ProjectTypePythonPip, true
					}
					if _, hasUv := tool["uv"]; hasUv {
						return ProjectTypePythonUV, true
					}
				}
			}
		}
		// Default to pip if pyproject.toml is present but not informative
		return ProjectTypePythonPip, true
	}
	return ProjectTypeUnknown, false
}

func DetectProjectType(dir fs.FS) (ProjectType, error) {
	return DetectProjectTypeForLanguage(dir, LanguageAuto)
}

func DetectProjectTypeForLanguage(dir fs.FS, lang Language) (ProjectType, error) {
	switch lang {
	case LanguageAuto:
		if pt, ok := detectNodeProjectType(dir); ok {
			return pt, nil
		}
		if pt, ok := detectPythonProjectType(dir); ok {
			return pt, nil
		}
		return ProjectTypeUnknown, errors.New("expected package.json, requirements.txt, pyproject.toml, or lock files")
	case LanguagePython:
		if pt, ok := detectPythonProjectType(dir); ok {
			return pt, nil
		}
		return ProjectTypeUnknown, errors.New("no Python project detected (expected pyproject.toml, requirements.txt, uv.lock, poetry.lock, or Pipfile.lock)")
	case LanguageNode:
		if pt, ok := detectNodeProjectType(dir); ok {
			return pt, nil
		}
		return ProjectTypeUnknown, errors.New("no Node.js project detected (expected package.json)")
	default:
		return ProjectTypeUnknown, fmt.Errorf("unsupported language %q (expected one of: python, node)", lang)
	}
}

// DetectProjectRoot walks up from dir to find a directory containing project
// files (pyproject.toml, requirements.txt, package.json, etc). Returns the
// absolute path to the project root and the detected project type.
func DetectProjectRoot(dir string) (string, ProjectType, error) {
	return DetectProjectRootForLanguage(dir, LanguageAuto)
}

// DetectProjectRootForLanguage walks up from dir to find a directory containing
// project files matching lang (or any supported language when lang is LanguageAuto).
func DetectProjectRootForLanguage(dir string, lang Language) (string, ProjectType, error) {
	switch lang {
	case LanguageAuto, LanguagePython, LanguageNode:
	default:
		return "", ProjectTypeUnknown, fmt.Errorf("unsupported language %q (expected one of: python, node)", lang)
	}

	absDir, err := filepath.Abs(dir)
	if err != nil {
		return "", ProjectTypeUnknown, err
	}

	for {
		pt, err := DetectProjectTypeForLanguage(os.DirFS(absDir), lang)
		if err == nil {
			return absDir, pt, nil
		}

		parent := filepath.Dir(absDir)
		if parent == absDir {
			switch lang {
			case LanguagePython:
				return "", ProjectTypeUnknown, fmt.Errorf("could not detect Python project in %s or any parent directory", dir)
			case LanguageNode:
				return "", ProjectTypeUnknown, fmt.Errorf("could not detect Node.js project in %s or any parent directory", dir)
			default:
				return "", ProjectTypeUnknown, fmt.Errorf("could not detect project type in %s or any parent directory", dir)
			}
		}
		absDir = parent
	}
}
