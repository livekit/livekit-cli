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
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
)

// WorkspaceSource exposes the workspace as the build context, with the agent's
// Dockerfile at its root. Ignore patterns are relative to the build context,
// using Dockerfile.dockerignore, the agent's .dockerignore, then the root's.
// The underlying files are never changed.
func WorkspaceSource(workspace *Workspace) (fs.FS, error) {
	source := &workspaceSource{FS: workspaceRootFS(workspace.Root), files: map[string]string{
		"Dockerfile": path.Join(workspace.AgentRel, "Dockerfile"),
	}}
	info, err := fs.Stat(source.FS, source.files["Dockerfile"])
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, &fs.PathError{Op: "read", Path: source.files["Dockerfile"], Err: fs.ErrInvalid}
	}
	for _, name := range []string{path.Join(workspace.AgentRel, "Dockerfile.dockerignore"), path.Join(workspace.AgentRel, ".dockerignore"), ".dockerignore"} {
		info, err := fs.Stat(source.FS, name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if info.IsDir() {
			return nil, &fs.PathError{Op: "read", Path: name, Err: fs.ErrInvalid}
		}
		source.files[".dockerignore"] = name
		break
	}
	return source, nil
}

type workspaceSource struct {
	fs.FS
	files map[string]string
}

func (s *workspaceSource) Open(name string) (fs.File, error) {
	if target, ok := s.files[name]; ok {
		file, err := s.FS.Open(target)
		if err != nil {
			return nil, err
		}
		return &sourceFile{File: file, name: name}, nil
	}
	file, err := s.FS.Open(name)
	if err != nil || name != "." {
		return file, err
	}
	entries, err := fs.ReadDir(s.FS, ".")
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	byName := make(map[string]fs.DirEntry, len(entries)+len(s.files))
	for _, entry := range entries {
		byName[entry.Name()] = entry
	}
	for name, target := range s.files {
		info, err := fs.Stat(s.FS, target)
		if err != nil {
			_ = file.Close()
			return nil, err
		}
		byName[name] = fs.FileInfoToDirEntry(sourceFileInfo{FileInfo: info, name: name})
	}
	entries = entries[:0]
	for _, entry := range byName {
		entries = append(entries, entry)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	return &sourceDirectory{File: file, entries: entries}, nil
}

type sourceFileInfo struct {
	fs.FileInfo
	name string
}

func (i sourceFileInfo) Name() string { return i.name }

type sourceDirectory struct {
	fs.File
	entries []fs.DirEntry
}

func (d *sourceDirectory) ReadDir(n int) ([]fs.DirEntry, error) {
	if n > 0 && len(d.entries) == 0 {
		return nil, io.EOF
	}
	if n <= 0 || n > len(d.entries) {
		n = len(d.entries)
	}
	entries := d.entries[:n]
	d.entries = d.entries[n:]
	return entries, nil
}

type sourceFile struct {
	fs.File
	name string
}

func (f *sourceFile) Stat() (fs.FileInfo, error) {
	info, err := f.File.Stat()
	if err != nil {
		return nil, err
	}
	return sourceFileInfo{FileInfo: info, name: f.name}, nil
}

// OpenInRoot prevents symlinks (including overlay files) escaping the context.
type workspaceRootFS string

func (root workspaceRootFS) Open(name string) (fs.File, error) {
	local, err := filepath.Localize(name)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	file, err := os.OpenInRoot(string(root), local)
	if err != nil {
		// OpenInRoot rejects absolute symlinks, even within the context. Resolve
		// them to a local path, then confine the actual open against further escapes.
		resolvedRoot, rootErr := filepath.EvalSymlinks(string(root))
		resolved, resolveErr := filepath.EvalSymlinks(filepath.Join(string(root), local))
		if rootErr == nil && resolveErr == nil {
			relative, relErr := filepath.Rel(resolvedRoot, resolved)
			if relErr == nil && filepath.IsLocal(relative) {
				file, err = os.OpenInRoot(resolvedRoot, relative)
			}
		}
	}
	if err != nil {
		return nil, err
	}
	return &workspaceRootFile{File: file, root: root, name: name}, nil
}

type workspaceRootFile struct {
	*os.File
	root workspaceRootFS
	name string
}

func (f *workspaceRootFile) ReadDir(n int) ([]fs.DirEntry, error) {
	entries, err := f.File.ReadDir(n)
	for i, entry := range entries {
		if entry.IsDir() {
			entries[i] = workspaceDirectoryEntry{DirEntry: entry, root: f.root, name: path.Join(f.name, entry.Name())}
		}
	}
	return entries, err
}

type workspaceDirectoryEntry struct {
	fs.DirEntry
	root workspaceRootFS
	name string
}

func (e workspaceDirectoryEntry) Info() (fs.FileInfo, error) {
	// Windows directory listings can cache stale sizes and modification times.
	// Use the same confined, handle-based stat as Open().Stat() so both views
	// of a directory agree. Leave symlink entries' metadata unchanged.
	return fs.Stat(e.root, e.name)
}
