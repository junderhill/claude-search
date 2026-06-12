package index

import (
	"fmt"
	"strings"
	"time"
)

// sanitizeFTSQuery makes a user-typed query safe for FTS5's MATCH grammar.
// Tokens that look like plain words pass through (so implicit AND still works
// and trailing * still acts as a prefix). Anything else — `claude-search`,
// file paths, punctuation — gets wrapped in double quotes as a phrase.
func sanitizeFTSQuery(q string) string {
	tokens := strings.Fields(q)
	for i, t := range tokens {
		if isSafeFTSToken(t) {
			continue
		}
		tokens[i] = `"` + strings.ReplaceAll(t, `"`, `""`) + `"`
	}
	return strings.Join(tokens, " ")
}

func isSafeFTSToken(t string) bool {
	if t == "" {
		return true
	}
	// Reserved bareword keywords in FTS5.
	switch t {
	case "AND", "OR", "NOT", "NEAR":
		return true
	}
	for i, r := range t {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
		case r == '_':
		case r == '*' && i == len(t)-1: // prefix match
		default:
			return false
		}
	}
	return true
}

// Filters narrow a query.
type Filters struct {
	Project string // substring match against project column
	Source  string // exact match
	Role    string // exact match
	Since   time.Time
	Session string // exact match
}

// Hit is one result row.
type Hit struct {
	Body      string
	Snippet   string
	Source    string
	Project   string
	SessionID string
	Role      string
	TS        int64
	Path      string
	LineNo    int
	Rank      float64
}

// Search runs an FTS5 MATCH query with filters and BM25 ordering.
func (d *DB) Search(query string, f Filters, limit int) ([]Hit, error) {
	if limit <= 0 {
		limit = 10
	}
	var (
		args   []any
		wheres []string
	)
	wheres = append(wheres, "docs MATCH ?")
	args = append(args, sanitizeFTSQuery(query))

	if f.Source != "" {
		wheres = append(wheres, "source = ?")
		args = append(args, f.Source)
	}
	if f.Role != "" {
		wheres = append(wheres, "role = ?")
		args = append(args, f.Role)
	}
	if f.Session != "" {
		wheres = append(wheres, "session_id = ?")
		args = append(args, f.Session)
	}
	if f.Project != "" {
		wheres = append(wheres, "project LIKE ?")
		args = append(args, "%"+f.Project+"%")
	}
	if !f.Since.IsZero() {
		wheres = append(wheres, "ts >= ?")
		args = append(args, f.Since.Unix())
	}

	sqlStr := fmt.Sprintf(`
        SELECT body,
               snippet(docs, 0, '[', ']', '...', 20),
               source, project, session_id, role, ts, path, line_no, rank
        FROM docs
        WHERE %s
        ORDER BY rank
        LIMIT ?`, strings.Join(wheres, " AND "))
	args = append(args, limit)

	rows, err := d.sql.Query(sqlStr, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var hits []Hit
	for rows.Next() {
		var h Hit
		if err := rows.Scan(&h.Body, &h.Snippet, &h.Source, &h.Project, &h.SessionID, &h.Role, &h.TS, &h.Path, &h.LineNo, &h.Rank); err != nil {
			return nil, err
		}
		hits = append(hits, h)
	}
	return hits, rows.Err()
}

// Stats summarises index contents.
type Stats struct {
	TotalDocs    int
	TotalFiles   int
	BySource     map[string]int
	LastIndexed  int64 // most recent mtime in file_state
	DBSizeBytes  int64
}

func (d *DB) Stats() (Stats, error) {
	var s Stats
	if err := d.sql.QueryRow(`SELECT COUNT(*) FROM docs`).Scan(&s.TotalDocs); err != nil {
		return s, err
	}
	if err := d.sql.QueryRow(`SELECT COUNT(*), COALESCE(MAX(mtime), 0) FROM file_state`).Scan(&s.TotalFiles, &s.LastIndexed); err != nil {
		return s, err
	}
	rows, err := d.sql.Query(`SELECT source, COUNT(*) FROM docs GROUP BY source ORDER BY source`)
	if err != nil {
		return s, err
	}
	defer rows.Close()
	s.BySource = make(map[string]int)
	for rows.Next() {
		var src string
		var n int
		if err := rows.Scan(&src, &n); err != nil {
			return s, err
		}
		s.BySource[src] = n
	}
	return s, rows.Err()
}

// ShowMessage returns the full body for a path+line_no pair.
func (d *DB) ShowMessage(path string, lineNo int) (*Hit, error) {
	row := d.sql.QueryRow(`SELECT body, '', source, project, session_id, role, ts, path, line_no, 0
                            FROM docs WHERE path = ? AND line_no = ? LIMIT 1`, path, lineNo)
	var h Hit
	if err := row.Scan(&h.Body, &h.Snippet, &h.Source, &h.Project, &h.SessionID, &h.Role, &h.TS, &h.Path, &h.LineNo, &h.Rank); err != nil {
		return nil, err
	}
	return &h, nil
}
