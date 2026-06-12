package index

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

type DB struct {
	sql *sql.DB
}

// Doc is one indexable unit.
type Doc struct {
	Source    string // conversation | memory | plan | task | session | shell | project
	Project   string
	SessionID string
	Role      string // user | assistant | thinking | ""
	TS        int64  // unix seconds; 0 if unknown
	Path      string
	LineNo    int
	Body      string
}

// DefaultPath returns ~/.local/share/claude-search/index.db.
func DefaultPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, ".local", "share", "claude-search")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return filepath.Join(dir, "index.db"), nil
}

// Open opens (and creates if missing) the index DB at path. File mode 0600.
func Open(path string) (*DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)", path)
	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	if err := sqlDB.Ping(); err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	if err := ensureSchema(sqlDB); err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	// 0600 on the DB file itself.
	_ = os.Chmod(path, 0o600)
	return &DB{sql: sqlDB}, nil
}

func (d *DB) Close() error {
	return d.sql.Close()
}

// SQL exposes the underlying *sql.DB for advanced use.
func (d *DB) SQL() *sql.DB {
	return d.sql
}
