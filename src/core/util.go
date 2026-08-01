package core

import "strings"

// createZstdDictsTable creates the dictionary storage table if it doesn't exist.
func createZstdDictsTable(db Conn) error {
	return db.Exec(`
		CREATE TABLE IF NOT EXISTS _zstd_dicts (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			chooser_key TEXT UNIQUE,
			dict        BLOB NOT NULL
		);
		INSERT OR IGNORE INTO _zstd_dicts VALUES (-1, '[nodict]', '');
	`)
}

// createZstdConfigsTable creates the compression config table if it doesn't exist.
func createZstdConfigsTable(db Conn) error {
	return db.Exec(`
		CREATE TABLE IF NOT EXISTS _zstd_configs (
			id    INTEGER PRIMARY KEY AUTOINCREMENT,
			table_name TEXT NOT NULL,
			column_name TEXT NOT NULL,
			config_json TEXT NOT NULL
		);
	`)
}

// escapeIdentifier escapes a SQL identifier by wrapping in double quotes.
// For SQLite compatibility, we use backticks which are always supported.
func escapeIdentifier(name string) string {
	return "`" + strings.ReplaceAll(name, "`", "``") + "`"
}

// optionalInt returns args[idx].Int() if idx < len(args) and args[idx].Type() != NULL, else def.
func optionalInt(args []Value, idx int, def int) int {
	if idx >= len(args) {
		return def
	}
	if args[idx].Type() == NULL {
		return def
	}
	return args[idx].Int()
}

// optionalInt64 returns args[idx].Int64() or def.
func optionalInt64(args []Value, idx int, def int64) int64 {
	if idx >= len(args) {
		return def
	}
	if args[idx].Type() == NULL {
		return def
	}
	return args[idx].Int64()
}

// optionalBool returns true if args[idx] is non-zero, false otherwise.
func optionalBool(args []Value, idx int, def bool) bool {
	if idx >= len(args) {
		return def
	}
	if args[idx].Type() == NULL {
		return def
	}
	return args[idx].Int() != 0
}

// optionalText returns args[idx].Text() or def.
func optionalText(args []Value, idx int, def string) string {
	if idx >= len(args) {
		return def
	}
	if args[idx].Type() == NULL {
		return def
	}
	return args[idx].Text()
}
