package corpus

import (
	"os"
	"path/filepath"
	"strings"

	"claude-search/internal/index"
)

// AutoDiscoverProjects scans ~/.claude/projects/ and decodes each entry into a
// candidate filesystem path. Only entries that resolve to an existing directory
// are returned.
func AutoDiscoverProjects(claudeRoot string) ([]string, error) {
	root := filepath.Join(claudeRoot, "projects")
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		candidate := decodeProjectDir(e.Name())
		if candidate == "" || candidate == "/" {
			continue
		}
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			out = append(out, candidate)
		}
	}
	return out, nil
}

// ProjectContextFiles returns the indexable context files inside one project root:
//
//	<root>/CLAUDE.md
//	<root>/.claude/CLAUDE.md
//	<root>/.claude/commands/*.md   (recursive)
//	<root>/.claude/agents/*.md     (recursive)
//
// Symlinks are followed. Anything that doesn't exist is silently skipped.
func ProjectContextFiles(projectRoot string) ([]string, error) {
	var out []string

	for _, candidate := range []string{
		filepath.Join(projectRoot, "CLAUDE.md"),
		filepath.Join(projectRoot, ".claude", "CLAUDE.md"),
	} {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			out = append(out, candidate)
		}
	}

	for _, sub := range []string{"commands", "agents"} {
		dir := filepath.Join(projectRoot, ".claude", sub)
		_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return nil // ignore — directory may not exist
			}
			if d.IsDir() {
				return nil
			}
			if strings.HasSuffix(strings.ToLower(p), ".md") {
				out = append(out, p)
			}
			return nil
		})
	}

	return out, nil
}

// ParseProjectContextFile indexes a single project-context file as one doc.
// The project column is the project root path; session_id holds the relative
// path inside the project for easier filtering.
func ParseProjectContextFile(path, projectRoot string) (index.FileBatch, error) {
	info, err := os.Stat(path)
	if err != nil {
		return index.FileBatch{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return index.FileBatch{}, err
	}
	body := strings.TrimSpace(string(data))
	batch := index.FileBatch{Path: path, Mtime: info.ModTime().Unix()}
	if body == "" {
		return batch, nil
	}
	rel, err := filepath.Rel(projectRoot, path)
	if err != nil {
		rel = path
	}
	batch.Docs = []index.Doc{{
		Source:    "project",
		Project:   projectRoot,
		SessionID: rel,
		TS:        info.ModTime().Unix(),
		Path:      path,
		LineNo:    1,
		Body:      body,
	}}
	return batch, nil
}
