package corpus

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"claude-search/internal/index"
)

// wholeFileBatch reads a whole file and indexes it as one doc.
func wholeFileBatch(path, source, project, sessionID string) (index.FileBatch, error) {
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
	batch.Docs = []index.Doc{{
		Source:    source,
		Project:   project,
		SessionID: sessionID,
		TS:        info.ModTime().Unix(),
		Path:      path,
		LineNo:    1,
		Body:      body,
	}}
	return batch, nil
}

// MemoryFiles walks ~/.claude/projects/*/memory/*.md.
func MemoryFiles(claudeRoot string) ([]string, error) {
	root := filepath.Join(claudeRoot, "projects")
	var out []string
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if d.IsDir() || !strings.HasSuffix(p, ".md") {
			return nil
		}
		if !strings.Contains(p, string(os.PathSeparator)+"memory"+string(os.PathSeparator)) {
			return nil
		}
		out = append(out, p)
		return nil
	})
	return out, err
}

func ParseMemoryFile(path string) (index.FileBatch, error) {
	// Project comes from the encoded project dir two levels up: <root>/projects/<encoded>/memory/file.md
	encoded := filepath.Base(filepath.Dir(filepath.Dir(path)))
	project := decodeProjectDir(encoded)
	return wholeFileBatch(path, "memory", project, "")
}

// PlanFiles walks ~/.claude/plans/*.md.
func PlanFiles(claudeRoot string) ([]string, error) {
	return listFilesWithSuffix(filepath.Join(claudeRoot, "plans"), ".md")
}

func ParsePlanFile(path string) (index.FileBatch, error) {
	return wholeFileBatch(path, "plan", "", "")
}

// SessionFiles walks ~/.claude/sessions/*.json.
func SessionFiles(claudeRoot string) ([]string, error) {
	return listFilesWithSuffix(filepath.Join(claudeRoot, "sessions"), ".json")
}

type sessionRec struct {
	SessionID string `json:"sessionId"`
	CWD       string `json:"cwd"`
}

func ParseSessionFile(path string) (index.FileBatch, error) {
	info, err := os.Stat(path)
	if err != nil {
		return index.FileBatch{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return index.FileBatch{}, err
	}
	batch := index.FileBatch{Path: path, Mtime: info.ModTime().Unix()}
	var rec sessionRec
	_ = json.Unmarshal(data, &rec) // best-effort
	body := strings.TrimSpace(string(data))
	if body == "" {
		return batch, nil
	}
	batch.Docs = []index.Doc{{
		Source:    "session",
		Project:   rec.CWD,
		SessionID: rec.SessionID,
		TS:        info.ModTime().Unix(),
		Path:      path,
		LineNo:    1,
		Body:      body,
	}}
	return batch, nil
}

// TaskFiles walks ~/.claude/tasks/*/*.json (excludes .lock).
func TaskFiles(claudeRoot string) ([]string, error) {
	root := filepath.Join(claudeRoot, "tasks")
	var out []string
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if d.IsDir() || !strings.HasSuffix(p, ".json") {
			return nil
		}
		out = append(out, p)
		return nil
	})
	return out, err
}

type taskRec struct {
	ID          string `json:"id"`
	Subject     string `json:"subject"`
	Description string `json:"description"`
	Status      string `json:"status"`
}

func ParseTaskFile(path string) (index.FileBatch, error) {
	info, err := os.Stat(path)
	if err != nil {
		return index.FileBatch{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return index.FileBatch{}, err
	}
	batch := index.FileBatch{Path: path, Mtime: info.ModTime().Unix()}
	var rec taskRec
	if err := json.Unmarshal(data, &rec); err != nil {
		return batch, nil
	}
	body := strings.TrimSpace(rec.Subject + "\n" + rec.Description)
	if body == "" {
		return batch, nil
	}
	// Task set id is the parent directory.
	sessionID := filepath.Base(filepath.Dir(path))
	batch.Docs = []index.Doc{{
		Source:    "task",
		SessionID: sessionID,
		TS:        info.ModTime().Unix(),
		Path:      path,
		LineNo:    1,
		Body:      body,
	}}
	return batch, nil
}

// HistoryFile returns the singular ~/.claude/history.jsonl if it exists.
func HistoryFile(claudeRoot string) (string, bool) {
	p := filepath.Join(claudeRoot, "history.jsonl")
	if _, err := os.Stat(p); err == nil {
		return p, true
	}
	return "", false
}

type historyEntry struct {
	Display   string `json:"display"`
	Project   string `json:"project"`
	SessionID string `json:"sessionId"`
	Timestamp int64  `json:"timestamp"` // millis
}

func ParseHistoryFile(path string) (index.FileBatch, error) {
	info, err := os.Stat(path)
	if err != nil {
		return index.FileBatch{}, err
	}
	f, err := os.Open(path)
	if err != nil {
		return index.FileBatch{}, err
	}
	defer f.Close()

	batch := index.FileBatch{Path: path, Mtime: info.ModTime().Unix()}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64<<10), 4<<20)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		var rec historyEntry
		if err := json.Unmarshal(scanner.Bytes(), &rec); err != nil {
			continue
		}
		body := strings.TrimSpace(rec.Display)
		if body == "" {
			continue
		}
		batch.Docs = append(batch.Docs, index.Doc{
			Source:    "shell",
			Project:   rec.Project,
			SessionID: rec.SessionID,
			TS:        rec.Timestamp / 1000,
			Path:      path,
			LineNo:    lineNo,
			Body:      body,
		})
	}
	return batch, scanner.Err()
}

func listFilesWithSuffix(dir, suffix string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if strings.HasSuffix(e.Name(), suffix) {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out, nil
}
