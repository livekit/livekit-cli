package agentfs

import (
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadDockerFiles(t *testing.T) {
	expectedFiles := []string{
		path.Join("examples", "node.Dockerfile"),
		path.Join("examples", "node.dockerignore"),
		path.Join("examples", "python.pip.Dockerfile"),
		path.Join("examples", "python.pip.dockerignore"),
		path.Join("examples", "python.uv.Dockerfile"),
		path.Join("examples", "python.uv.dockerignore"),
	}

	for _, file := range expectedFiles {
		bytes, err := embedfs.ReadFile(file)
		if err != nil {
			t.Fatalf("failed to read Dockerfile: %v", err)
		}
		if len(bytes) == 0 {
			t.Fatalf("Dockerfile empty: %s", file)
		}
	}
}

func TestGenerateDockerArtifacts_PolyglotProjectWithLanguageOverride(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"package.json": `{"name": "workspace-orchestrator", "private": true, "scripts": {"dev": "pnpm -r dev"}}`,
		"pyproject.toml": `[project]
name = "voice-agent"
version = "0.1.0"
dependencies = ["livekit-agents>=1.0"]`,
		"uv.lock": `version = 1

[[package]]
name = "livekit-agents"
version = "1.6.0"
source = { registry = "https://pypi.org/simple" }`,
		"agent.py": "print('hello')\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatalf("failed to write %s: %v", name, err)
		}
	}

	oldWd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldWd) })

	pt, err := DetectProjectTypeForLanguage(os.DirFS("."), LanguagePython)
	if err != nil {
		t.Fatalf("DetectProjectTypeForLanguage(python) failed: %v", err)
	}
	if pt != ProjectTypePythonUV {
		t.Fatalf("expected %q, got %q", ProjectTypePythonUV, pt)
	}

	settingsMap := map[string]string{
		"python-min-sdk-version": "1.0.0",
		"node-min-sdk-version":   "1.0.0",
	}
	dockerfile, dockerignore, err := GenerateDockerArtifacts(".", pt, settingsMap, true)
	if err != nil {
		t.Fatalf("GenerateDockerArtifacts failed: %v", err)
	}
	if len(dockerignore) == 0 {
		t.Fatalf("expected non-empty .dockerignore")
	}

	df := string(dockerfile)
	if !strings.Contains(df, "uv sync --locked") {
		t.Fatalf("expected Dockerfile to contain %q, got:\n%s", "uv sync --locked", df)
	}
	if !strings.Contains(df, `CMD ["uv", "run", "agent.py", "start"]`) {
		t.Fatalf("expected Dockerfile to contain %q, got:\n%s", `CMD ["uv", "run", "agent.py", "start"]`, df)
	}
}
