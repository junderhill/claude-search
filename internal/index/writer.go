package index

import (
	"database/sql"
	"fmt"
)

// FileBatch represents docs from a single file ready to be upserted.
type FileBatch struct {
	Path  string
	Mtime int64
	Docs  []Doc
}

// FileNeedsIndex reports whether the file at path with the given mtime
// has changed since it was last indexed.
func (d *DB) FileNeedsIndex(path string, mtime int64) (bool, error) {
	row := d.sql.QueryRow(`SELECT mtime FROM file_state WHERE path = ?`, path)
	var got int64
	if err := row.Scan(&got); err != nil {
		if err == sql.ErrNoRows {
			return true, nil
		}
		return false, err
	}
	return got != mtime, nil
}

// WriteBatch atomically replaces the docs for one file path.
func (d *DB) WriteBatch(b FileBatch) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`DELETE FROM docs WHERE path = ?`, b.Path); err != nil {
		return fmt.Errorf("delete existing for %s: %w", b.Path, err)
	}

	stmt, err := tx.Prepare(`INSERT INTO docs (body, source, project, session_id, role, ts, path, line_no)
                              VALUES (?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, doc := range b.Docs {
		if doc.Body == "" {
			continue
		}
		if _, err := stmt.Exec(doc.Body, doc.Source, doc.Project, doc.SessionID, doc.Role, doc.TS, doc.Path, doc.LineNo); err != nil {
			return fmt.Errorf("insert doc: %w", err)
		}
	}

	if _, err := tx.Exec(`INSERT INTO file_state (path, mtime, rows) VALUES (?, ?, ?)
                          ON CONFLICT(path) DO UPDATE SET mtime = excluded.mtime, rows = excluded.rows`,
		b.Path, b.Mtime, len(b.Docs)); err != nil {
		return fmt.Errorf("file_state upsert: %w", err)
	}

	return tx.Commit()
}

// ForgetFile removes docs and state for a path (e.g. when the source file was deleted).
func (d *DB) ForgetFile(path string) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM docs WHERE path = ?`, path); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM file_state WHERE path = ?`, path); err != nil {
		return err
	}
	return tx.Commit()
}

// KnownPaths returns every path currently recorded in file_state.
func (d *DB) KnownPaths() (map[string]struct{}, error) {
	rows, err := d.sql.Query(`SELECT path FROM file_state`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]struct{})
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out[p] = struct{}{}
	}
	return out, rows.Err()
}
