package index

import (
	"database/sql"
	"fmt"
)

const schemaSQL = `
CREATE VIRTUAL TABLE IF NOT EXISTS docs USING fts5(
    body,
    source     UNINDEXED,
    project    UNINDEXED,
    session_id UNINDEXED,
    role       UNINDEXED,
    ts         UNINDEXED,
    path       UNINDEXED,
    line_no    UNINDEXED,
    tokenize = 'porter unicode61'
);

CREATE TABLE IF NOT EXISTS file_state (
    path  TEXT PRIMARY KEY,
    mtime INTEGER NOT NULL,
    rows  INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
`

func ensureSchema(db *sql.DB) error {
	if _, err := db.Exec(schemaSQL); err != nil {
		return fmt.Errorf("ensure schema: %w", err)
	}
	return nil
}
