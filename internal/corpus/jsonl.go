package corpus

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"claude-search/internal/index"
)

// jsonlRecord is a partial view of the union types in a conversation jsonl.
type jsonlRecord struct {
	Type      string          `json:"type"`
	Timestamp string          `json:"timestamp"`
	CWD       string          `json:"cwd"`
	SessionID string          `json:"sessionId"`
	Message   *jsonlMessage   `json:"message"`
}

type jsonlMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type contentBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	Thinking string `json:"thinking"`
}

// ParseConversationFile reads one ~/.claude/projects/*/<uuid>.jsonl and
// returns docs for user text, assistant text, and assistant thinking.
// Tool calls and tool results are skipped (see plan).
func ParseConversationFile(path string) (index.FileBatch, error) {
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

	// Project fallback: decode the encoded dir name.
	encodedProject := filepath.Base(filepath.Dir(path))
	fallbackProject := decodeProjectDir(encodedProject)
	fallbackSession := strings.TrimSuffix(filepath.Base(path), ".jsonl")

	scanner := bufio.NewScanner(f)
	// jsonl lines can be very long (full tool results, file dumps).
	scanner.Buffer(make([]byte, 0, 1<<20), 64<<20) // up to 64 MiB per line

	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var rec jsonlRecord
		if err := json.Unmarshal(line, &rec); err != nil {
			// Skip malformed lines silently — partial writes during active sessions can happen.
			continue
		}
		if rec.Type != "user" && rec.Type != "assistant" {
			continue
		}
		if rec.Message == nil {
			continue
		}
		ts := parseTS(rec.Timestamp)
		project := rec.CWD
		if project == "" {
			project = fallbackProject
		}
		session := rec.SessionID
		if session == "" {
			session = fallbackSession
		}

		switch rec.Type {
		case "user":
			texts := extractUserText(rec.Message.Content)
			for _, t := range texts {
				if t = strings.TrimSpace(t); t == "" {
					continue
				}
				batch.Docs = append(batch.Docs, index.Doc{
					Source:    "conversation",
					Project:   project,
					SessionID: session,
					Role:      "user",
					TS:        ts,
					Path:      path,
					LineNo:    lineNo,
					Body:      t,
				})
			}
		case "assistant":
			blocks := extractAssistantBlocks(rec.Message.Content)
			for _, b := range blocks {
				body := strings.TrimSpace(b.body)
				if body == "" {
					continue
				}
				batch.Docs = append(batch.Docs, index.Doc{
					Source:    "conversation",
					Project:   project,
					SessionID: session,
					Role:      b.role,
					TS:        ts,
					Path:      path,
					LineNo:    lineNo,
					Body:      body,
				})
			}
		}
	}
	if err := scanner.Err(); err != nil && err != io.EOF {
		return batch, fmt.Errorf("scan %s: %w", path, err)
	}
	return batch, nil
}

type assistantBlock struct {
	role string
	body string
}

func extractAssistantBlocks(raw json.RawMessage) []assistantBlock {
	var blocks []contentBlock
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return nil
	}
	var out []assistantBlock
	for _, b := range blocks {
		switch b.Type {
		case "text":
			out = append(out, assistantBlock{role: "assistant", body: b.Text})
		case "thinking":
			out = append(out, assistantBlock{role: "thinking", body: b.Thinking})
		}
	}
	return out
}

func extractUserText(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	// String form: "hello"
	if raw[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err == nil {
			return []string{s}
		}
		return nil
	}
	// Array form: [{type:"text",text:"..."}, {type:"tool_result", ...}]
	var blocks []contentBlock
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return nil
	}
	var out []string
	for _, b := range blocks {
		if b.Type == "text" && b.Text != "" {
			out = append(out, b.Text)
		}
	}
	return out
}

func parseTS(s string) int64 {
	if s == "" {
		return 0
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return 0
	}
	return t.Unix()
}

// decodeProjectDir turns "-home-junderhill-code-go-fetch" into "/home/junderhill/code/go-fetch".
func decodeProjectDir(name string) string {
	if name == "" {
		return ""
	}
	return strings.ReplaceAll(name, "-", "/")
}

// ConversationFiles lists every *.jsonl under ~/.claude/projects/.
func ConversationFiles(claudeRoot string) ([]string, error) {
	root := filepath.Join(claudeRoot, "projects")
	var paths []string
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			return nil
		}
		if strings.HasSuffix(p, ".jsonl") {
			paths = append(paths, p)
		}
		return nil
	})
	return paths, err
}
