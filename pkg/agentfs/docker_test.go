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

// The Dockerfile runs the entrypoint from the container's working directory,
// which is the agent's directory, so the path in CMD is relative to it
// however the directory was named: from the repository root, by an absolute
// path, or from inside it.
func TestGeneratedEntrypointIsRelativeToTheAgentDirectory(t *testing.T) {
	root := t.TempDir()
	agentDir := filepath.Join(root, "apps", "agent")
	for name, content := range map[string]string{
		"src/agent.py":            "",
		"src/__init__.py":         "",
		".venv/lib/site/thing.py": "",
	} {
		file := filepath.Join(agentDir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	settings := map[string]string{"any": "setting"}
	const want = `CMD ["uv", "run", "src/agent.py", "start"]`

	t.Chdir(root)
	for _, dir := range []string{filepath.Join("apps", "agent"), agentDir, "./apps/agent/"} {
		dockerfile, _, err := GenerateDockerArtifacts(dir, ProjectTypePythonUV, settings, true)
		if err != nil {
			t.Fatalf("%s: %v", dir, err)
		}
		if !strings.Contains(string(dockerfile), want) {
			t.Errorf("from %s: Dockerfile has no %s:\n%s", dir, want, lastLines(string(dockerfile), 3))
		}
	}
	t.Chdir(agentDir)
	dockerfile, _, err := GenerateDockerArtifacts(".", ProjectTypePythonUV, settings, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(dockerfile), want) {
		t.Errorf("from inside: Dockerfile has no %s:\n%s", want, lastLines(string(dockerfile), 3))
	}
}

// All three templates download the turn detector's model as root in the
// build stage, before the production stage copies only /app; each sets the
// env var below in its base stage so those files land inside /app instead.
func TestTemplatesKeepModelCacheUnderApp(t *testing.T) {
	t.Parallel()
	tests := []struct {
		projectType ProjectType
		want        string
	}{
		{ProjectTypePythonUV, "ENV HF_HOME=/app/.cache/huggingface"},
		{ProjectTypePythonPip, "ENV HF_HOME=/app/.cache/huggingface"},
		{ProjectTypeNode, `ENV HOME="/app"`},
	}
	for _, tt := range tests {
		t.Run(string(tt.projectType), func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			settings := map[string]string{"any": "setting"}
			dockerfile, _, err := GenerateDockerArtifacts(dir, tt.projectType, settings, true)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(dockerfile), tt.want) {
				t.Errorf("%s Dockerfile does not contain %q:\n%s", tt.projectType, tt.want, dockerfile)
			}
		})
	}
}

// node.Dockerfile's base stage must set HOME after the global pnpm install,
// not before: that RUN command, run as root, would otherwise create /app
// pointed at by the earlier HOME, so the production stage's adduser later
// finds /app already exists and leaves it root-owned instead of appuser's.
func TestNodeTemplateSetsHomeAfterGlobalInstall(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	settings := map[string]string{"any": "setting"}
	dockerfile, _, err := GenerateDockerArtifacts(dir, ProjectTypeNode, settings, true)
	if err != nil {
		t.Fatal(err)
	}
	content := string(dockerfile)
	homeIdx := strings.Index(content, `ENV HOME="/app"`)
	installIdx := strings.Index(content, "RUN npm install -g pnpm")
	if homeIdx == -1 || installIdx == -1 {
		t.Fatalf("expected both ENV HOME and the pnpm install line, got:\n%s", content)
	}
	if homeIdx < installIdx {
		t.Errorf("ENV HOME=\"/app\" must come after \"RUN npm install -g pnpm\", not before:\n%s", content)
	}
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
