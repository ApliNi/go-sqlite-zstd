package main

import (
	"encoding/json"
	"fmt"
	"log"

	"github.com/ApliNi/go-sqlite-zstd/core"
	"github.com/ApliNi/go-sqlite-zstd/ncruces/sqlitezstd"
	"github.com/ncruces/go-sqlite3"
)

func main() {
	db, err := sqlite3.Open(":memory:")
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	// Register zstd extension.
	if err := core.Register(&sqlitezstd.Conn{Conn: db}); err != nil {
		log.Fatal(err)
	}
	// Create a table.
	db.Exec(`CREATE TABLE events (id INTEGER PRIMARY KEY, created TEXT NOT NULL, data TEXT NOT NULL)`)
	// Insert 10 sample rows; repeated text helps zstd compress.
	for i := 1; i <= 10; i++ {
		stmt, _, _ := db.Prepare(`INSERT INTO events (id, created, data) VALUES (?, ?, ?)`)
		stmt.BindInt64(1, int64(i))
		stmt.BindText(2, fmt.Sprintf("2024-%02d-%02d", (i-1)%6+1, (i-1)%28+1))
		stmt.BindText(3, fmt.Sprintf("user%d repeated detail text for zstd", i%5))
		stmt.Step()
		stmt.Close()
	}
	fmt.Println("inserted 10 rows")
	// Enable transparent compression.
	cfgJSON, _ := json.Marshal(core.TransparentConfig{
		Table: "events", Column: "data",
		CompressionLevel: 3, DictChooser: "strftime('%Y-%m', created)",
	})
	stmt, _, _ := db.Prepare(`SELECT zstd_enable_transparent(?)`)
	stmt.BindText(1, string(cfgJSON))
	stmt.Step()
	stmt.Close()
	// Run incremental maintenance.
	stmt, _, _ = db.Prepare(`SELECT zstd_incremental_maintenance(NULL, 1)`)
	stmt.Step()
	fmt.Printf("maintenance: %s\n", map[int]string{0: "complete", 1: "partial"}[stmt.ColumnInt(0)])
	stmt.Close()
	// Verify compression.
	stmt, _, _ = db.Prepare(`SELECT COUNT(*), SUM(LENGTH(data)) FROM _events_zstd`)
	stmt.Step()
	fmt.Printf("rows: %d, compressed bytes: %d\n", stmt.ColumnInt64(0), stmt.ColumnInt64(1))
	stmt.Close()
}
