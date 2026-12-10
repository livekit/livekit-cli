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
		path.Join("examples", "node.pnpm-workspace.Dockerfile"),
		path.Join("examples", "node.pnpm-workspace.dockerignore"),
		path.Join("examples", "python.uv-workspace.Dockerfile"),
		path.Join("examples", "python.uv-workspace.dockerignore"),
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
		dockerfile, _, err := GenerateDockerArtifacts(dir, ProjectTypePythonUV, settings, true, nil)
		if err != nil {
			t.Fatalf("%s: %v", dir, err)
		}
		if !strings.Contains(string(dockerfile), want) {
			t.Errorf("from %s: Dockerfile has no %s:\n%s", dir, want, lastLines(string(dockerfile), 3))
		}
	}
	t.Chdir(agentDir)
	dockerfile, _, err := GenerateDockerArtifacts(".", ProjectTypePythonUV, settings, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(dockerfile), want) {
		t.Errorf("from inside: Dockerfile has no %s:\n%s", want, lastLines(string(dockerfile), 3))
	}
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// The golden files use minimal lockfiles for generation and upload tests. See testdata/docker-workspaces/README.md.
func TestWorkspaceDockerArtifacts(t *testing.T) {
	for _, tc := range []struct {
		kind        string
		projectType ProjectType
	}{
		{"pnpm", ProjectTypeNode},
		// A uv member may have no local lockfile or [tool.uv] section.
		{"uv", ProjectTypePythonPip},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			root, err := filepath.Abs(filepath.Join("testdata", "docker-workspaces", tc.kind))
			if err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(root, "apps", "agent")
			workspace, err := DetectWorkspace(dir)
			if err != nil {
				t.Fatal(err)
			}
			dockerfile, ignore, err := GenerateDockerArtifacts(dir, tc.projectType, map[string]string{"any": "setting"}, true, workspace)
			if err != nil {
				t.Fatal(err)
			}
			for name, got := range map[string][]byte{"Dockerfile": dockerfile, ".dockerignore": ignore} {
				want, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil {
					t.Fatal(err)
				}
				if string(got) != string(want) {
					t.Errorf("%s differs from golden file:\n%s", name, got)
				}
			}
			// Creating the ignore separately must not replace workspace patterns with
			// single-folder patterns when create requires both artifacts.
			temp := t.TempDir()
			if err := CreateDockerIgnoreFile(temp, tc.projectType, workspace); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(filepath.Join(temp, ".dockerignore"))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != string(ignore) {
				t.Error("CreateDockerIgnoreFile disagrees with generated ignore")
			}
		})
	}
}

func TestWorkspaceDockerGenerationErrors(t *testing.T) {
	for _, tc := range []struct {
		name, rootManifest, memberManifest, want string
		kind                                     WorkspaceKind
	}{
		{"missing name", `{}`, `{}`, "must declare a package name", WorkspaceKindPnpm},
		{"invalid manifest", `{}`, `{`, "unexpected end", WorkspaceKindPnpm},
		{"old pnpm", `{"packageManager":"pnpm@8.15.0"}`, `{"name":"agent"}`, "pnpm 9 or later", WorkspaceKindPnpm},
		{"invalid manager", `{"packageManager":"pnpm@latest"}`, `{"name":"agent"}`, "unsupported packageManager", WorkspaceKindPnpm},
		{"npm", `{}`, `{"name":"agent"}`, "provide a Dockerfile", WorkspaceKindNpm},
		{"yarn", `{}`, `{"name":"agent"}`, "provide a Dockerfile", WorkspaceKindYarn},
		{"custom root", `{}`, `{"name":"agent"}`, "provide a Dockerfile", WorkspaceKindExplicit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "apps", "agent")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			for file, content := range map[string]string{
				filepath.Join(root, "package.json"): tc.rootManifest,
				filepath.Join(dir, "package.json"):  tc.memberManifest,
			} {
				if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			workspace := &Workspace{Root: root, AgentRel: "apps/agent", Kind: tc.kind}
			_, _, err := GenerateDockerArtifacts(dir, ProjectTypeNode, map[string]string{"any": "setting"}, true, workspace)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
			if exists, err := HasDockerfile(dir); err != nil || exists {
				t.Fatalf("generation wrote Dockerfile: %v", err)
			}
		})
	}
}

func TestWorkspaceEntrypointAndTemplateQuoting(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "apps", "agent with space")
	for file, content := range map[string]string{
		"pyproject.toml":                           "[tool.uv.workspace]\nmembers = ['apps/*']\n",
		"agent.py":                                 "# root must not be selected",
		"packages/shared/agent.py":                 "# shared must not be selected",
		"apps/agent with space/pyproject.toml":     "[project]\nname = \"agent's-package\"\n",
		"apps/agent with space/src/worker.py":      "",
		"apps/agent with space/.venv/lib/agent.py": "",
	} {
		file = filepath.Join(root, filepath.FromSlash(file))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	workspace, err := DetectWorkspace(dir)
	if err != nil {
		t.Fatal(err)
	}
	dockerfile, _, err := GenerateDockerArtifacts(dir, ProjectTypePythonUV, map[string]string{"any": "setting"}, true, workspace)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`WORKDIR "/app/apps/agent with space"`,
		`"src/worker.py", "start"]`,
		`--package 'agent'"'"'s-package'`,
	} {
		if !strings.Contains(string(dockerfile), want) {
			t.Errorf("Dockerfile has no %s:\n%s", want, dockerfile)
		}
	}
}

func TestPnpmWorkspacePackageManager(t *testing.T) {
	for _, tc := range []struct {
		manager, version string
		legacy           bool
	}{
		{"", "10", true},
		{"pnpm@9.15.9", "9.15.9", false},
		{"pnpm@10.34.4+sha224.abcdef", "10.34.4", true},
	} {
		t.Run(tc.manager, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "agent")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			for file, content := range map[string]string{
				"pnpm-workspace.yaml": "packages: [agent]\n",
				"package.json":        `{"packageManager":"` + tc.manager + `"}`,
				"agent/package.json":  `{"name":"voice-agent"}`,
				// Nonmembers and dependency directories must not become COPY instructions.
				"other/package.json":                   `{}`,
				"node_modules/dependency/package.json": `{}`,
			} {
				file = filepath.Join(root, filepath.FromSlash(file))
				if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			workspace, err := DetectWorkspace(dir)
			if err != nil {
				t.Fatal(err)
			}
			got, _, err := GenerateDockerArtifacts(dir, ProjectTypeNode, map[string]string{"any": "setting"}, true, workspace)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(got), "npm install -g pnpm@"+tc.version+"\n") {
				t.Errorf("wrong pnpm version:\n%s", got)
			}
			if strings.Contains(string(got), "--legacy") != tc.legacy {
				t.Errorf("wrong deploy mode:\n%s", got)
			}
			if strings.Contains(string(got), "other/package.json") || strings.Contains(string(got), "node_modules/dependency") {
				t.Errorf("copied a nonmember manifest:\n%s", got)
			}
		})
	}
}
