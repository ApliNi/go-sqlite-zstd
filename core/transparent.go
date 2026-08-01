package core

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// TransparentConfig mirrors the Rust TransparentCompressConfig.
type TransparentConfig struct {
	Table                           string  `json:"table"`
	Column                          string  `json:"column"`
	CompressionLevel                int     `json:"compression_level"`
	DictChooser                     string  `json:"dict_chooser"`
	MinDictSizeBytesForTraining     int64   `json:"min_dict_size_bytes_for_training"`
	DictSizeRatio                   float64 `json:"dict_size_ratio"`
	TrainDictSamplesRatio           float64 `json:"train_dict_samples_ratio"`
	IncrementalCompressionStepBytes int64   `json:"incremental_compression_step_bytes"`
}

// DefaultConfig returns a config with sensible defaults.
func DefaultConfig() TransparentConfig {
	return TransparentConfig{
		CompressionLevel:                3,
		DictSizeRatio:                   0.01,
		TrainDictSamplesRatio:           100,
		MinDictSizeBytesForTraining:     5000,
		IncrementalCompressionStepBytes: 1677721, // 1677721 bytes ≈ 1.6 MiB (16 MiB / 10)
	}
}

type tableInfo struct {
	columns []columnInfo
	pkCols  []string
}

type columnInfo struct {
	name     string
	dataType string
	isPK     bool
}

// registerTransparentFunctions registers transparent compression SQL functions.
func registerTransparentFunctions(db Conn) error {
	if err := createZstdConfigsTable(db); err != nil {
		return err
	}

	// zstd_enable_transparent(config_json)
	if err := db.CreateFunction("zstd_enable_transparent", 1, 0,
		func(ctx Context, args []Value) {
			configJSON := args[0].Text()
			conn := ctx.Conn()

			var cfg TransparentConfig
			if err := json.Unmarshal([]byte(configJSON), &cfg); err != nil {
				ctx.ResultError(fmt.Errorf("zstd_enable_transparent: invalid config JSON: %w", err))
				return
			}

			// Apply defaults for zero values
			if cfg.CompressionLevel == 0 {
				cfg.CompressionLevel = 3
			}
			if cfg.DictSizeRatio == 0 {
				cfg.DictSizeRatio = 0.01
			}
			if cfg.TrainDictSamplesRatio == 0 {
				cfg.TrainDictSamplesRatio = 100
			}
			if cfg.MinDictSizeBytesForTraining == 0 {
				cfg.MinDictSizeBytesForTraining = 5000
			}
			if cfg.IncrementalCompressionStepBytes == 0 {
				cfg.IncrementalCompressionStepBytes = 1677721
			}

			if cfg.Table == "" || cfg.Column == "" {
				ctx.ResultError(fmt.Errorf("zstd_enable_transparent: table and column are required"))
				return
			}

			// Validate table exists by reading schema.
			info, err := getTableInfo(conn, cfg.Table)
			if err != nil {
				ctx.ResultError(fmt.Errorf("zstd_enable_transparent: table %s: %w", cfg.Table, err))
				return
			}
			if len(info.pkCols) == 0 {
				ctx.ResultError(fmt.Errorf("zstd_enable_transparent: table %s does not have a primary key", cfg.Table))
				return
			}

			// Validate column exists and is TEXT or BLOB.
			var colInfo *columnInfo
			for i := range info.columns {
				if info.columns[i].name == cfg.Column {
					colInfo = &info.columns[i]
					break
				}
			}
			if colInfo == nil {
				ctx.ResultError(fmt.Errorf("zstd_enable_transparent: column %s not found in table %s", cfg.Column, cfg.Table))
				return
			}
			if colInfo.isPK {
				ctx.ResultError(fmt.Errorf("zstd_enable_transparent: cannot compress column %s (primary key)", cfg.Column))
				return
			}
			affinity := columnAffinity(colInfo.dataType)
			if affinity != "TEXT" && affinity != "BLOB" && affinity != "" {
				ctx.ResultError(fmt.Errorf("zstd_enable_transparent: column %s has type %s (affinity %s), need TEXT or BLOB",
					cfg.Column, colInfo.dataType, affinity))
				return
			}
			isText := affinity == "TEXT"

			// Check if column is already compressed.
			alreadyEnabled, err := isColumnEnabled(conn, cfg.Table, cfg.Column)
			if err != nil {
				ctx.ResultError(err)
				return
			}
			if alreadyEnabled {
				ctx.ResultError(fmt.Errorf("zstd_enable_transparent: column %s is already enabled for compression", cfg.Column))
				return
			}

			// Check if table is already enabled (has a _zstd suffix version).
			tableAlreadyEnabled, err := isTableEnabled(conn, cfg.Table)
			if err != nil {
				ctx.ResultError(err)
				return
			}

			// Validate dict_chooser expression.
			if err := validateDictChooser(conn, cfg.Table, cfg.DictChooser, tableAlreadyEnabled); err != nil {
				ctx.ResultError(fmt.Errorf("zstd_enable_transparent: invalid dict_chooser: %w", err))
				return
			}

			// Check if column is part of an index (not supported).
			indexed, err := isColumnIndexed(conn, cfg.Table, cfg.Column)
			if err != nil {
				ctx.ResultError(err)
				return
			}
			if indexed {
				ctx.ResultError(fmt.Errorf("zstd_enable_transparent: column %s is used in an index", cfg.Column))
				return
			}

			// Begin transaction.
			tx, err := conn.Begin()
			if err != nil {
				ctx.ResultError(err)
				return
			}
			rollback := true
			defer func() {
				if rollback {
					tx.Rollback()
				}
			}()

			internalTable := "_" + cfg.Table + "_zstd"
			dictCol := "_" + cfg.Column + "_dict"

			if !tableAlreadyEnabled {
				// Rename original table.
				renameSQL := fmt.Sprintf("ALTER TABLE %s RENAME TO %s",
					escapeIdentifier(cfg.Table), escapeIdentifier(internalTable))
				if err := conn.Exec(renameSQL); err != nil {
					ctx.ResultError(fmt.Errorf("zstd_enable_transparent: rename failed: %w", err))
					return
				}
			}

			// Add dict column.
			addColumnSQL := fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s INTEGER DEFAULT NULL REFERENCES _zstd_dicts(id)",
				escapeIdentifier(internalTable), escapeIdentifier(dictCol))
			if err := conn.Exec(addColumnSQL); err != nil {
				ctx.ResultError(fmt.Errorf("zstd_enable_transparent: add dict column failed: %w", err))
				return
			}

			// Create index on dict column.
			createIndexSQL := fmt.Sprintf("CREATE INDEX IF NOT EXISTS %s ON %s (%s)",
				escapeIdentifier(dictCol+"_idx"), escapeIdentifier(internalTable), escapeIdentifier(dictCol))
			if err := conn.Exec(createIndexSQL); err != nil {
				ctx.ResultError(fmt.Errorf("zstd_enable_transparent: create index failed: %w", err))
				return
			}

			// Get all existing compressed columns for this table.
			compressedCols, err := getCompressedColumns(conn, cfg.Table)
			if err != nil {
				ctx.ResultError(err)
				return
			}
			compressedCols = append(compressedCols, compressedColumn{name: cfg.Column, dictCol: dictCol, isText: isText})

			// Create or replace view.
			if err := createOrReplaceView(conn, cfg.Table, internalTable, compressedCols, info); err != nil {
				ctx.ResultError(err)
				return
			}

			// Create triggers (only if first time for this table).
			if !tableAlreadyEnabled {
				if err := createInsertTrigger(conn, cfg.Table, internalTable, info, compressedCols); err != nil {
					ctx.ResultError(err)
					return
				}
				if err := createDeleteTrigger(conn, cfg.Table, internalTable, info); err != nil {
					ctx.ResultError(err)
					return
				}
			}

			// Create update triggers for each column.
			if err := createUpdateTrigger(conn, cfg.Table, internalTable, info, cfg.Column, dictCol); err != nil {
				ctx.ResultError(err)
				return
			}

			// Save config.
			cfgJSON, _ := json.Marshal(cfg)
			insStmt, err := conn.Prepare(
				`INSERT INTO _zstd_configs (table_name, column_name, config_json) VALUES (?, ?, ?)`,
			)
			if err != nil {
				ctx.ResultError(err)
				return
			}
			insStmt.BindText(1, cfg.Table)
			insStmt.BindText(2, cfg.Column)
			insStmt.BindText(3, string(cfgJSON))
			_, _ = insStmt.Step()
			insStmt.Close()

			if err := tx.Commit(); err != nil {
				ctx.ResultError(err)
				return
			}
			rollback = false

			ctx.ResultText("OK")
		}); err != nil {
		return err
	}

	// zstd_incremental_maintenance(time_limit, db_load)
	if err := db.CreateFunction("zstd_incremental_maintenance", 2, 0,
		func(ctx Context, args []Value) {
			timeLimit := optionalInt64(args, 0, -1)
			dbLoad := 1.0
			if args[1].Type() != NULL {
				dbLoad = args[1].Float()
			}
			if dbLoad <= 0 {
				dbLoad = 1.0
			}
			if dbLoad > 1.0 {
				dbLoad = 1.0
			}

			conn := ctx.Conn()

			var endTime time.Time
			if timeLimit > 0 {
				endTime = time.Now().Add(time.Duration(timeLimit) * time.Second)
			}

			// Read all configs.
			configs, err := loadConfigs(conn)
			if err != nil {
				ctx.ResultError(err)
				return
			}

			hasMore := false
			for _, cfg := range configs {
				more, err := maintenanceForConfig(conn, cfg, endTime, timeLimit > 0, dbLoad)
				if err != nil {
					ctx.ResultError(err)
					return
				}
				if more {
					hasMore = true
				}
				if timeLimit > 0 && time.Now().After(endTime) {
					hasMore = true
					break
				}
			}

			if hasMore {
				ctx.ResultInt(1)
			} else {
				ctx.ResultInt(0)
			}
		}); err != nil {
		return err
	}

	return nil
}

// --- Table info helpers ---

func getTableInfo(db Conn, tableName string) (*tableInfo, error) {
	// Get column info.
	stmt, err := db.Prepare(fmt.Sprintf("PRAGMA table_info(%s)", escapeIdentifier(tableName)))
	if err != nil {
		return nil, err
	}
	defer stmt.Close()

	info := &tableInfo{}
	for {
		ok, err := stmt.Step()
		if err != nil {
			return nil, err
		}
		if !ok {
			break
		}
		col := columnInfo{
			name:     stmt.ColumnText(1),
			dataType: stmt.ColumnText(2),
			isPK:     stmt.ColumnInt(5) > 0,
		}
		info.columns = append(info.columns, col)
		if col.isPK {
			info.pkCols = append(info.pkCols, col.name)
		}
	}
	if len(info.columns) == 0 {
		return nil, fmt.Errorf("table does not exist or has no columns")
	}
	return info, nil
}

func columnAffinity(dataType string) string {
	upper := strings.ToUpper(dataType)
	if strings.Contains(upper, "INT") {
		return "INTEGER"
	}
	if strings.Contains(upper, "CHAR") || strings.Contains(upper, "CLOB") || strings.Contains(upper, "TEXT") {
		return "TEXT"
	}
	if strings.Contains(upper, "BLOB") || dataType == "" {
		return "BLOB"
	}
	if strings.Contains(upper, "REAL") || strings.Contains(upper, "FLOA") || strings.Contains(upper, "DOUB") {
		return "REAL"
	}
	return "NUMERIC"
}

func isColumnEnabled(db Conn, table, column string) (bool, error) {
	stmt, err := db.Prepare(
		`SELECT 1 FROM _zstd_configs WHERE table_name = ? AND column_name = ?`,
	)
	if err != nil {
		// Table might not exist yet.
		if strings.Contains(err.Error(), "no such table") {
			return false, nil
		}
		return false, err
	}
	defer stmt.Close()
	stmt.BindText(1, table)
	stmt.BindText(2, column)
	return stmt.Step()
}

func isTableEnabled(db Conn, table string) (bool, error) {
	stmt, err := db.Prepare(
		`SELECT 1 FROM _zstd_configs WHERE table_name = ? LIMIT 1`,
	)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return false, nil
		}
		return false, err
	}
	defer stmt.Close()
	stmt.BindText(1, table)
	return stmt.Step()
}

func isColumnIndexed(db Conn, table, column string) (bool, error) {
	// Check if column appears in any index.
	idxStmt, err := db.Prepare(
		`SELECT sql FROM sqlite_master WHERE type='index' AND tbl_name = ? AND sql IS NOT NULL`,
	)
	if err != nil {
		return false, err
	}
	defer idxStmt.Close()
	idxStmt.BindText(1, table)

	colPattern := column
	for {
		ok, err := idxStmt.Step()
		if err != nil {
			return false, err
		}
		if !ok {
			break
		}
		sql := strings.ToUpper(idxStmt.ColumnText(0))
		// Simple check: column name appears in CREATE INDEX statement.
		if strings.Contains(sql, strings.ToUpper(colPattern)) {
			// Exclude auto-created indexes and our own dict indexes.
			if strings.Contains(sql, "_DICT") {
				continue
			}
			return true, nil
		}
	}
	return false, nil
}

func validateDictChooser(db Conn, table, expr string, tableEnabled bool) error {
	if expr == "" {
		return fmt.Errorf("dict_chooser must not be empty")
	}

	// Try to evaluate the expression with a dummy query.
	internalTable := "_" + table + "_zstd"
	queryTable := table
	if tableEnabled {
		queryTable = internalTable
	}

	// Try EXPLAIN to check syntax.
	testSQL := fmt.Sprintf("EXPLAIN SELECT %s FROM %s", expr, escapeIdentifier(queryTable))
	if err := db.Exec(testSQL); err != nil {
		return fmt.Errorf("dict_chooser expression is not valid: %w", err)
	}
	return nil
}

// --- Compressed column tracking ---

type compressedColumn struct {
	name    string
	dictCol string
	isText  bool
}

func getCompressedColumns(db Conn, table string) ([]compressedColumn, error) {
	stmt, err := db.Prepare(
		`SELECT column_name, config_json FROM _zstd_configs WHERE table_name = ?`,
	)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return nil, nil
		}
		return nil, err
	}
	defer stmt.Close()
	stmt.BindText(1, table)

	var cols []compressedColumn
	for {
		ok, err := stmt.Step()
		if err != nil {
			return nil, err
		}
		if !ok {
			break
		}
		colName := stmt.ColumnText(0)
		var cfg TransparentConfig
		json.Unmarshal([]byte(stmt.ColumnText(1)), &cfg)
		isText := columnAffinity("") == "TEXT"
		// We need to know the original type - check the internal table.
		info, _ := getTableInfo(db, "_"+table+"_zstd")
		if info != nil {
			for _, c := range info.columns {
				if c.name == colName {
					isText = columnAffinity(c.dataType) == "TEXT"
					break
				}
			}
		}
		cols = append(cols, compressedColumn{
			name:    colName,
			dictCol: "_" + colName + "_dict",
			isText:  isText,
		})
	}
	return cols, nil
}

// --- View / Trigger SQL generators ---

func createOrReplaceView(db Conn, table, internalTable string, compressedCols []compressedColumn, info *tableInfo) error {
	// Drop existing view if any.
	_ = db.Exec(fmt.Sprintf("DROP VIEW IF EXISTS %s", escapeIdentifier(table)))

	// Build SELECT columns.
	compressedSet := make(map[string]bool)
	for _, cc := range compressedCols {
		compressedSet[cc.name] = true
	}

	var selectParts []string
	for _, col := range info.columns {
		if compressedSet[col.name] {
			// Find the compressed column info.
			for _, cc := range compressedCols {
				if cc.name == col.name {
					isText := 0
					if cc.isText {
						isText = 1
					}
					selectParts = append(selectParts, fmt.Sprintf(
						"zstd_decompress_col(%s, %d, %s, 1) AS %s",
						escapeIdentifier(col.name), isText,
						escapeIdentifier(cc.dictCol), escapeIdentifier(col.name),
					))
					break
				}
			}
		} else {
			// Also skip dict columns from view.
			isDictCol := false
			for _, cc := range compressedCols {
				if col.name == cc.dictCol {
					isDictCol = true
					break
				}
			}
			if !isDictCol {
				selectParts = append(selectParts, escapeIdentifier(col.name))
			}
		}
	}

	viewSQL := fmt.Sprintf("CREATE VIEW %s AS SELECT %s FROM %s",
		escapeIdentifier(table),
		strings.Join(selectParts, ", "),
		escapeIdentifier(internalTable),
	)

	return db.Exec(viewSQL)
}

func createInsertTrigger(db Conn, table, internalTable string, info *tableInfo, compressedCols []compressedColumn) error {
	triggerName := table + "_insert_trigger"
	_ = db.Exec(fmt.Sprintf("DROP TRIGGER IF EXISTS %s", escapeIdentifier(triggerName)))

	compressedSet := make(map[string]bool)
	for _, cc := range compressedCols {
		compressedSet[cc.name] = true
	}

	// Build column lists for INSERT.
	var allCols []string
	var insertCols []string
	var selectCols []string

	for _, col := range info.columns {
		allCols = append(allCols, escapeIdentifier(col.name))
		if compressedSet[col.name] {
			insertCols = append(insertCols, escapeIdentifier(col.name))
			selectCols = append(selectCols, fmt.Sprintf("new.%s AS %s", escapeIdentifier(col.name), escapeIdentifier(col.name)))
		} else {
			insertCols = append(insertCols, escapeIdentifier(col.name))
			selectCols = append(selectCols, fmt.Sprintf("new.%s", escapeIdentifier(col.name)))
		}
	}
	// Add dict columns.
	for _, cc := range compressedCols {
		insertCols = append(insertCols, escapeIdentifier(cc.dictCol))
		selectCols = append(selectCols, fmt.Sprintf("NULL AS %s", escapeIdentifier(cc.dictCol)))
	}

	triggerSQL := fmt.Sprintf(
		`CREATE TRIGGER %s INSTEAD OF INSERT ON %s FOR EACH ROW BEGIN INSERT INTO %s(%s) SELECT %s; END;`,
		escapeIdentifier(triggerName),
		escapeIdentifier(table),
		escapeIdentifier(internalTable),
		strings.Join(insertCols, ", "),
		strings.Join(selectCols, ", "),
	)

	return db.Exec(triggerSQL)
}

func createDeleteTrigger(db Conn, table, internalTable string, info *tableInfo) error {
	triggerName := table + "_delete_trigger"
	_ = db.Exec(fmt.Sprintf("DROP TRIGGER IF EXISTS %s", escapeIdentifier(triggerName)))

	var whereParts []string
	for _, pk := range info.pkCols {
		whereParts = append(whereParts, fmt.Sprintf("old.%s = %s", escapeIdentifier(pk), escapeIdentifier(pk)))
	}

	triggerSQL := fmt.Sprintf(
		`CREATE TRIGGER %s INSTEAD OF DELETE ON %s FOR EACH ROW BEGIN DELETE FROM %s WHERE %s; END;`,
		escapeIdentifier(triggerName),
		escapeIdentifier(table),
		escapeIdentifier(internalTable),
		strings.Join(whereParts, " AND "),
	)

	return db.Exec(triggerSQL)
}

func createUpdateTrigger(db Conn, table, internalTable string, info *tableInfo, column, dictCol string) error {
	triggerName := fmt.Sprintf("%s_update_%s_trigger", table, column)
	_ = db.Exec(fmt.Sprintf("DROP TRIGGER IF EXISTS %s", escapeIdentifier(triggerName)))

	var setParts []string
	setParts = append(setParts, fmt.Sprintf("%s = new.%s", escapeIdentifier(column), escapeIdentifier(column)))
	setParts = append(setParts, fmt.Sprintf("%s = NULL", escapeIdentifier(dictCol)))

	var whereParts []string
	for _, pk := range info.pkCols {
		whereParts = append(whereParts, fmt.Sprintf("old.%s = %s", escapeIdentifier(pk), escapeIdentifier(pk)))
	}

	triggerSQL := fmt.Sprintf(
		`CREATE TRIGGER %s INSTEAD OF UPDATE OF %s ON %s FOR EACH ROW BEGIN UPDATE %s SET %s WHERE %s; END;`,
		escapeIdentifier(triggerName),
		escapeIdentifier(column),
		escapeIdentifier(table),
		escapeIdentifier(internalTable),
		strings.Join(setParts, ", "),
		strings.Join(whereParts, " AND "),
	)

	return db.Exec(triggerSQL)
}

// --- Config loading ---

func loadConfigs(db Conn) ([]TransparentConfig, error) {
	stmt, err := db.Prepare(`SELECT config_json FROM _zstd_configs`)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return nil, nil
		}
		return nil, err
	}
	defer stmt.Close()

	var configs []TransparentConfig
	for {
		ok, err := stmt.Step()
		if err != nil {
			return nil, err
		}
		if !ok {
			break
		}
		var cfg TransparentConfig
		if err := json.Unmarshal([]byte(stmt.ColumnText(0)), &cfg); err != nil {
			continue
		}
		// Apply defaults
		if cfg.CompressionLevel == 0 {
			cfg.CompressionLevel = 3
		}
		if cfg.DictSizeRatio == 0 {
			cfg.DictSizeRatio = 0.01
		}
		if cfg.TrainDictSamplesRatio == 0 {
			cfg.TrainDictSamplesRatio = 100
		}
		if cfg.MinDictSizeBytesForTraining == 0 {
			cfg.MinDictSizeBytesForTraining = 5000
		}
		if cfg.IncrementalCompressionStepBytes == 0 {
			cfg.IncrementalCompressionStepBytes = 1677721
		}
		configs = append(configs, cfg)
	}
	return configs, nil
}

// --- Maintenance logic ---

func maintenanceForConfig(db Conn, cfg TransparentConfig, endTime time.Time, hasTimeLimit bool, dbLoad float64) (bool, error) {
	internalTable := "_" + cfg.Table + "_zstd"
	dictCol := "_" + cfg.Column + "_dict"

	// Query un-compressed rows grouped by dict_chooser.
	groupSQL := fmt.Sprintf(
		`SELECT (%s) AS dict_choice, COUNT(*) AS cnt, SUM(LENGTH(%s)) AS total_bytes
		 FROM %s
		 WHERE %s IS NULL
		 GROUP BY dict_choice`,
		cfg.DictChooser,
		escapeIdentifier(cfg.Column),
		escapeIdentifier(internalTable),
		escapeIdentifier(dictCol),
	)

	stmt, err := db.Prepare(groupSQL)
	if err != nil {
		return false, err
	}
	defer stmt.Close()

	type group struct {
		dictChoice string
		count      int64
		totalBytes int64
	}
	var groups []group
	for {
		ok, err := stmt.Step()
		if err != nil {
			return false, err
		}
		if !ok {
			break
		}
		if stmt.ColumnType(0) == NULL {
			continue // Skip NULL dict_choice
		}
		groups = append(groups, group{
			dictChoice: stmt.ColumnText(0),
			count:      stmt.ColumnInt64(1),
			totalBytes: stmt.ColumnInt64(2),
		})
	}

	for _, g := range groups {
		if hasTimeLimit && time.Now().After(endTime) {
			return true, nil
		}

		dictID := int64(-1) // Default: no-dict compression
		if g.dictChoice != "[nodict]" {
			// Try to get or train dict.
			var err error
			dictID, err = getOrTrainDict(db, cfg, internalTable, g)
			if err != nil {
				return false, err
			}
			// dictID == 0 means not enough data for training — fall back to no-dict.
			if dictID == 0 {
				dictID = -1
			}
		}

		// Chunk compress.
		avgSampleBytes := int64(1)
		if g.count > 0 {
			avgSampleBytes = g.totalBytes / g.count
		}
		if avgSampleBytes == 0 {
			avgSampleBytes = 1
		}
		chunkSize := cfg.IncrementalCompressionStepBytes / avgSampleBytes
		if chunkSize < 1 {
			chunkSize = 1
		}

		for {
			if hasTimeLimit && time.Now().After(endTime) {
				return true, nil
			}

			chunkStart := time.Now()

			updateSQL := fmt.Sprintf(
				`UPDATE %s SET %s = zstd_compress_col(%s, ?, ?, 1), %s = ?
				 WHERE rowid IN (
					 SELECT rowid FROM %s WHERE %s IS NULL AND (%s) = ? LIMIT ?
				 )`,
				escapeIdentifier(internalTable),
				escapeIdentifier(cfg.Column),
				escapeIdentifier(cfg.Column),
				escapeIdentifier(dictCol),
				escapeIdentifier(internalTable),
				escapeIdentifier(dictCol),
				cfg.DictChooser,
			)

			upStmt, err := db.Prepare(updateSQL)
			if err != nil {
				return false, err
			}
			upStmt.BindInt(1, cfg.CompressionLevel)
			upStmt.BindInt64(2, dictID)
			upStmt.BindInt64(3, dictID)
			upStmt.BindText(4, g.dictChoice)
			upStmt.BindInt64(5, chunkSize)
			_, err = upStmt.Step()
			upStmt.Close()
			if err != nil {
				return false, err
			}
			if err := upStmt.Err(); err != nil {
				return false, err
			}

			// Check how many were updated.
			changes := db.Changes()
			if changes == 0 {
				break
			}

			// db_load duty cycle.
			if dbLoad < 1.0 {
				elapsed := time.Since(chunkStart)
				if dbLoad > 0 {
					targetTotal := time.Duration(float64(elapsed) / dbLoad)
					sleepDuration := targetTotal - elapsed
					if sleepDuration > time.Millisecond {
						time.Sleep(sleepDuration)
					}
				}
			}
		}
	}

	return false, nil
}

func getOrTrainDict(db Conn, cfg TransparentConfig, internalTable string, g struct {
	dictChoice string
	count      int64
	totalBytes int64
}) (int64, error) {
	// Check if dict already exists.
	dictStmt, err := db.Prepare(`SELECT id FROM _zstd_dicts WHERE chooser_key = ?`)
	if err != nil {
		return 0, err
	}
	dictStmt.BindText(1, g.dictChoice)
	hasDict, err := dictStmt.Step()
	if err != nil {
		dictStmt.Close()
		return 0, err
	}
	if hasDict {
		dictID := dictStmt.ColumnInt64(0)
		dictStmt.Close()
		if err := dictStmt.Err(); err != nil {
			return 0, err
		}
		return dictID, nil
	}
	dictStmt.Close()

	// Calculate dict size.
	dictTargetSize := int64(float64(g.totalBytes) * cfg.DictSizeRatio)
	if dictTargetSize < cfg.MinDictSizeBytesForTraining {
		return 0, nil // Not enough data.
	}

	avgSampleBytes := int64(1)
	if g.count > 0 {
		avgSampleBytes = g.totalBytes / g.count
	}
	sampleCount := int64(float64(dictTargetSize) * cfg.TrainDictSamplesRatio / float64(avgSampleBytes))
	if sampleCount < 100 {
		sampleCount = 100
	}
	if sampleCount > g.count {
		sampleCount = g.count
	}

	// Train dict via aggregate function.
	trainSQL := fmt.Sprintf(
		`SELECT zstd_train_dict_and_save(%s, %d, %d, '%s')
		 FROM %s
		 WHERE _%s_dict IS NULL AND (%s) = '%s'`,
		escapeIdentifier(cfg.Column),
		dictTargetSize, sampleCount,
		escapeSQLString(g.dictChoice),
		escapeIdentifier(internalTable),
		cfg.Column,
		cfg.DictChooser,
		escapeSQLString(g.dictChoice),
	)

	// Use Exec; the aggregate function will save to _zstd_dicts.
	if err := db.Exec(trainSQL); err != nil {
		return 0, fmt.Errorf("dict training failed: %w", err)
	}

	// Get the new dict ID.
	dictStmt2, err := db.Prepare(`SELECT id FROM _zstd_dicts WHERE chooser_key = ?`)
	if err != nil {
		return 0, err
	}
	defer dictStmt2.Close()
	dictStmt2.BindText(1, g.dictChoice)
	ok, err := dictStmt2.Step()
	if err != nil {
		return 0, err
	}
	if ok {
		return dictStmt2.ColumnInt64(0), dictStmt2.Err()
	}
	return 0, fmt.Errorf("dict training failed: no dict created for %s", g.dictChoice)
}

func escapeSQLString(s string) string {
	return strings.ReplaceAll(s, "'", "''")
}
