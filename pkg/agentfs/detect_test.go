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
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseLanguage(t *testing.T) {
	valid := []struct {
		input string
		want  Language
	}{
		{"python", LanguagePython},
		{"node", LanguageNode},
		{"PYTHON", LanguagePython},
		{"Node", LanguageNode},
		{"NODE", LanguageNode},
		{"  python  ", LanguagePython},
		{"\tnode\n", LanguageNode},
		{"PyThOn", LanguagePython},
	}

	for _, tc := range valid {
		t.Run("valid_"+tc.input, func(t *testing.T) {
			got, err := ParseLanguage(tc.input)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}

	invalid := []string{
		"",
		"   ",
		"\t\n",
		"rust",
		"python.uv",
		"python.pip",
		"py",
		"js",
		"nodejs",
		"typescript",
	}

	for _, input := range invalid {
		t.Run("invalid_"+input, func(t *testing.T) {
			got, err := ParseLanguage(input)
			require.Error(t, err)
			assert.Empty(t, got)
			assert.Contains(t, err.Error(), "unsupported language")
			assert.Contains(t, err.Error(), "(expected one of: python, node)")
		})
	}
}

func makeMapFS(files map[string]string) fstest.MapFS {
	m := make(fstest.MapFS, len(files))
	for name, content := range files {
		m[name] = &fstest.MapFile{Data: []byte(content)}
	}
	return m
}

func TestDetectProjectTypeForLanguage(t *testing.T) {
	tests := []struct {
		name        string
		files       map[string]string
		lang        Language
		want        ProjectType
		wantErrText string
	}{
		// Exact Issue #744 reproduction: mixed Node orchestrator + Python uv agent
		{
			name: "issue 744 polyglot dir with auto prefers node",
			files: map[string]string{
				"package.json":   `{"name":"workspace","private":true}`,
				"pyproject.toml": "[project]\nname = \"agent\"\n",
				"uv.lock":        "version = 1\n",
			},
			lang: LanguageAuto,
			want: ProjectTypeNode,
		},
		{
			name: "issue 744 polyglot dir with python selects python.uv",
			files: map[string]string{
				"package.json":   `{"name":"workspace","private":true}`,
				"pyproject.toml": "[project]\nname = \"agent\"\n",
				"uv.lock":        "version = 1\n",
			},
			lang: LanguagePython,
			want: ProjectTypePythonUV,
		},
		{
			name: "issue 744 polyglot dir with node selects node",
			files: map[string]string{
				"package.json":   `{"name":"workspace","private":true}`,
				"pyproject.toml": "[project]\nname = \"agent\"\n",
				"uv.lock":        "version = 1\n",
			},
			lang: LanguageNode,
			want: ProjectTypeNode,
		},
		// Python project subtype detection alongside package.json
		{
			name: "polyglot with pyproject tool.uv and no uv.lock selects python.uv",
			files: map[string]string{
				"package.json":   `{"name":"workspace"}`,
				"pyproject.toml": "[project]\nname = \"agent\"\n\n[tool.uv]\ndev-dependencies = []\n",
			},
			lang: LanguagePython,
			want: ProjectTypePythonUV,
		},
		{
			name: "polyglot with requirements.txt selects python.pip",
			files: map[string]string{
				"package.json":     `{"name":"workspace"}`,
				"requirements.txt": "livekit-agents>=1.0.0\n",
			},
			lang: LanguagePython,
			want: ProjectTypePythonPip,
		},
		{
			name: "polyglot with plain pyproject.toml selects python.pip",
			files: map[string]string{
				"package.json":   `{"name":"workspace"}`,
				"pyproject.toml": "[project]\nname = \"agent\"\n",
			},
			lang: LanguagePython,
			want: ProjectTypePythonPip,
		},
		{
			name: "polyglot with poetry.lock selects python.pip",
			files: map[string]string{
				"package.json": `{"name":"workspace"}`,
				"poetry.lock":  "[[package]]\nname = \"livekit-agents\"\n",
			},
			lang: LanguagePython,
			want: ProjectTypePythonPip,
		},
		{
			name: "polyglot with Pipfile.lock selects python.pip",
			files: map[string]string{
				"package.json": `{"name":"workspace"}`,
				"Pipfile.lock": `{}`,
			},
			lang: LanguagePython,
			want: ProjectTypePythonPip,
		},
		{
			name: "pyproject tool.poetry takes precedence over tool.uv",
			files: map[string]string{
				"pyproject.toml": "[tool.poetry]\nname = \"agent\"\n\n[tool.uv]\n",
			},
			lang: LanguagePython,
			want: ProjectTypePythonPip,
		},
		{
			name: "pyproject tool.pdm selects python.pip",
			files: map[string]string{
				"pyproject.toml": "[tool.pdm]\n",
			},
			lang: LanguagePython,
			want: ProjectTypePythonPip,
		},
		{
			name: "pyproject tool.hatch selects python.pip",
			files: map[string]string{
				"pyproject.toml": "[tool.hatch]\n",
			},
			lang: LanguagePython,
			want: ProjectTypePythonPip,
		},
		{
			name: "uv.lock takes precedence over poetry.lock and requirements.txt",
			files: map[string]string{
				"uv.lock":          "version = 1\n",
				"poetry.lock":      "",
				"requirements.txt": "livekit-agents\n",
			},
			lang: LanguagePython,
			want: ProjectTypePythonUV,
		},
		{
			name: "malformed pyproject.toml defaults to python.pip",
			files: map[string]string{
				"pyproject.toml": "[[[invalid toml",
			},
			lang: LanguagePython,
			want: ProjectTypePythonPip,
		},
		// Mismatched directories and invalid languages
		{
			name: "package.json-only with python errors clearly",
			files: map[string]string{
				"package.json": `{"name":"only-node"}`,
			},
			lang:        LanguagePython,
			want:        ProjectTypeUnknown,
			wantErrText: "no Python project detected (expected pyproject.toml, requirements.txt, uv.lock, poetry.lock, or Pipfile.lock)",
		},
		{
			name: "pyproject.toml-only with node errors clearly",
			files: map[string]string{
				"pyproject.toml": "[project]\nname = \"only-python\"\n",
			},
			lang:        LanguageNode,
			want:        ProjectTypeUnknown,
			wantErrText: "no Node.js project detected (expected package.json)",
		},
		{
			name:        "empty dir with auto errors with existing message",
			files:       map[string]string{},
			lang:        LanguageAuto,
			want:        ProjectTypeUnknown,
			wantErrText: "expected package.json, requirements.txt, pyproject.toml, or lock files",
		},
		{
			name:        "empty dir with python errors clearly",
			files:       map[string]string{},
			lang:        LanguagePython,
			want:        ProjectTypeUnknown,
			wantErrText: "no Python project detected",
		},
		{
			name:        "empty dir with node errors clearly",
			files:       map[string]string{},
			lang:        LanguageNode,
			want:        ProjectTypeUnknown,
			wantErrText: "no Node.js project detected",
		},
		{
			name: "invalid language returns unsupported error",
			files: map[string]string{
				"package.json":   `{"name":"workspace"}`,
				"pyproject.toml": "[project]\n",
			},
			lang:        Language("rust"),
			want:        ProjectTypeUnknown,
			wantErrText: `unsupported language "rust" (expected one of: python, node)`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fsys := makeMapFS(tc.files)
			got, err := DetectProjectTypeForLanguage(fsys, tc.lang)
			if tc.wantErrText != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErrText)
				assert.Equal(t, tc.want, got)
				if tc.lang == LanguageAuto {
					compatGot, compatErr := DetectProjectType(fsys)
					require.Error(t, compatErr)
					assert.Equal(t, got, compatGot)
					assert.Equal(t, err.Error(), compatErr.Error())
				}
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)

			// Verify DetectProjectType remains 100% compatible with LanguageAuto.
			if tc.lang == LanguageAuto {
				compatGot, compatErr := DetectProjectType(fsys)
				require.NoError(t, compatErr)
				assert.Equal(t, got, compatGot)
			}
		})
	}
}

func writeTestFiles(t *testing.T, base string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		full := filepath.Join(base, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(content), 0o644))
	}
}

func TestDetectProjectRootForLanguage(t *testing.T) {
	t.Run("root package.json + child polyglot dir", func(t *testing.T) {
		root := t.TempDir()
		child := filepath.Join(root, "apps", "voice-agent")
		nested := filepath.Join(child, "src")
		writeTestFiles(t, root, map[string]string{
			"package.json":                     `{"name":"monorepo","private":true}`,
			"apps/voice-agent/package.json":    `{"name":"voice-agent-scripts"}`,
			"apps/voice-agent/pyproject.toml":  "[project]\nname = \"voice-agent\"\n",
			"apps/voice-agent/uv.lock":         "version = 1\n",
			"apps/voice-agent/src/placeholder": "",
		})

		gotDir, gotType, err := DetectProjectRootForLanguage(child, LanguageAuto)
		require.NoError(t, err)
		assert.Equal(t, child, gotDir)
		assert.Equal(t, ProjectTypeNode, gotType)

		// DetectProjectRoot matches LanguageAuto.
		compatDir, compatType, err := DetectProjectRoot(child)
		require.NoError(t, err)
		assert.Equal(t, gotDir, compatDir)
		assert.Equal(t, gotType, compatType)

		gotDir, gotType, err = DetectProjectRootForLanguage(child, LanguagePython)
		require.NoError(t, err)
		assert.Equal(t, child, gotDir)
		assert.Equal(t, ProjectTypePythonUV, gotType)

		gotDir, gotType, err = DetectProjectRootForLanguage(child, LanguageNode)
		require.NoError(t, err)
		assert.Equal(t, child, gotDir)
		assert.Equal(t, ProjectTypeNode, gotType)

		// Walking up from nested subdir lands on child for both python and node.
		gotDir, gotType, err = DetectProjectRootForLanguage(nested, LanguagePython)
		require.NoError(t, err)
		assert.Equal(t, child, gotDir)
		assert.Equal(t, ProjectTypePythonUV, gotType)
	})

	t.Run("root package.json + child pyproject.toml-only", func(t *testing.T) {
		root := t.TempDir()
		child := filepath.Join(root, "agent")
		writeTestFiles(t, root, map[string]string{
			"package.json":         `{"name":"monorepo","private":true}`,
			"agent/pyproject.toml": "[project]\nname = \"agent\"\n",
		})

		// Selecting python stays at child.
		gotDir, gotType, err := DetectProjectRootForLanguage(child, LanguagePython)
		require.NoError(t, err)
		assert.Equal(t, child, gotDir)
		assert.Equal(t, ProjectTypePythonPip, gotType)

		// Selecting node walks up to root.
		gotDir, gotType, err = DetectProjectRootForLanguage(child, LanguageNode)
		require.NoError(t, err)
		assert.Equal(t, root, gotDir)
		assert.Equal(t, ProjectTypeNode, gotType)
	})

	t.Run("root pyproject.toml+uv.lock + child package.json-only", func(t *testing.T) {
		root := t.TempDir()
		child := filepath.Join(root, "web")
		writeTestFiles(t, root, map[string]string{
			"pyproject.toml":   "[project]\nname = \"root-agent\"\n",
			"uv.lock":          "version = 1\n",
			"web/package.json": `{"name":"frontend"}`,
		})

		// Selecting node stays at child.
		gotDir, gotType, err := DetectProjectRootForLanguage(child, LanguageNode)
		require.NoError(t, err)
		assert.Equal(t, child, gotDir)
		assert.Equal(t, ProjectTypeNode, gotType)

		// Selecting python walks up to root.
		gotDir, gotType, err = DetectProjectRootForLanguage(child, LanguagePython)
		require.NoError(t, err)
		assert.Equal(t, root, gotDir)
		assert.Equal(t, ProjectTypePythonUV, gotType)
	})

	t.Run("invalid language fails immediately without walking", func(t *testing.T) {
		root := t.TempDir()
		writeTestFiles(t, root, map[string]string{
			"package.json":   `{"name":"workspace"}`,
			"pyproject.toml": "[project]\n",
		})

		gotDir, gotType, err := DetectProjectRootForLanguage(root, Language("rust"))
		require.Error(t, err)
		assert.Empty(t, gotDir)
		assert.Equal(t, ProjectTypeUnknown, gotType)
		assert.EqualError(t, err, `unsupported language "rust" (expected one of: python, node)`)
	})

	t.Run("no-match error names the requested language", func(t *testing.T) {
		empty := t.TempDir()

		_, gotType, err := DetectProjectRootForLanguage(empty, LanguageAuto)
		require.Error(t, err)
		assert.Equal(t, ProjectTypeUnknown, gotType)
		assert.Contains(t, err.Error(), "could not detect project type in")

		_, gotType, err = DetectProjectRootForLanguage(empty, LanguagePython)
		require.Error(t, err)
		assert.Equal(t, ProjectTypeUnknown, gotType)
		assert.Contains(t, err.Error(), "could not detect Python project in")

		_, gotType, err = DetectProjectRootForLanguage(empty, LanguageNode)
		require.Error(t, err)
		assert.Equal(t, ProjectTypeUnknown, gotType)
		assert.Contains(t, err.Error(), "could not detect Node.js project in")
	})
}
