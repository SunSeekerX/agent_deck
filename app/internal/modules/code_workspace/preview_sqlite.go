package codews

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

const (
	DefaultSQLitePageSize       = 150
	MaxSQLiteCountProbeRows     = 10000
	MaxSQLiteSchemaCountedTable = 64
	defaultSQLiteQueryTimeout   = 2500 * time.Millisecond
)

var (
	ErrNotSQLiteFile = errors.New("file does not have a SQLite 3 header")
	sqliteMagicBytes = []byte("SQLite format 3\x00")
)

var sqlitePreviewExts = map[string]bool{
	".db":      true,
	".sqlite":  true,
	".sqlite3": true,
	".db3":     true,
	".s3db":    true,
}

// IsSQLitePreviewExt reports whether path has a SQLite database extension.
func IsSQLitePreviewExt(p string) bool {
	return sqlitePreviewExts[strings.ToLower(filepath.Ext(p))]
}

// HasSQLiteMagic reports whether header starts with the 16-byte SQLite 3 magic string.
func HasSQLiteMagic(header []byte) bool {
	return bytes.HasPrefix(header, sqliteMagicBytes)
}

// SQLiteTableInfo describes one table or view in a SQLite database.
type SQLiteTableInfo struct {
	Name           string
	Type           string // "table" | "view"
	SQL            string
	RowCount       int64 // -1 if uncounted (e.g. view or timeout)
	RowCountCapped bool  // true when RowCount hit MaxSQLiteCountProbeRows+
}

// SQLiteColumnInfo describes one column returned by PRAGMA table_xinfo.
type SQLiteColumnInfo struct {
	CID        int
	Name       string
	Type       string
	NotNull    bool
	DefaultVal string
	PK         bool
}

// SQLiteTablePage holds a single read-only page of table rows.
type SQLiteTablePage struct {
	TableName string
	Columns   []string
	Rows      [][]string
	Page      int
	PageSize  int
	HasMore   bool
	TotalRows int64
}

func withSQLiteTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); hasDeadline {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, defaultSQLiteQueryTimeout)
}

func openSQLitePreviewRO(absPath string) (*sql.DB, error) {
	f, err := os.Open(absPath)
	if err != nil {
		return nil, err
	}
	var hdr [16]byte
	n, rerr := f.Read(hdr[:])
	_ = f.Close()
	if rerr != nil || n < 16 || !HasSQLiteMagic(hdr[:n]) {
		return nil, ErrNotSQLiteFile
	}
	slash := filepath.ToSlash(absPath)
	esc := strings.NewReplacer("%", "%25", "?", "%3F", "#", "%23").Replace(slash)

	db, err := sql.Open("sqlite3", "file:"+esc+"?mode=ro&_busy_timeout=1500&_query_only=1")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

func quoteSQLiteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// InspectSQLiteSchema opens absPath strictly read-only and lists tables, views, DDL, and bounded row counts.
func InspectSQLiteSchema(absPath string) ([]SQLiteTableInfo, error) {
	return InspectSQLiteSchemaContext(context.Background(), absPath)
}

// InspectSQLiteSchemaContext lists tables, views, DDL, and fast bounded row counts with cancellation/timeout control.
func InspectSQLiteSchemaContext(ctx context.Context, absPath string) ([]SQLiteTableInfo, error) {
	qctx, cancel := withSQLiteTimeout(ctx)
	defer cancel()

	db, err := openSQLitePreviewRO(absPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()

	rows, err := db.QueryContext(qctx, `SELECT name, type, COALESCE(sql, '') FROM sqlite_master WHERE type IN ('table', 'view') AND name NOT GLOB 'sqlite_*' ORDER BY type, name`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var tables []SQLiteTableInfo
	for rows.Next() {
		var ti SQLiteTableInfo
		if err := rows.Scan(&ti.Name, &ti.Type, &ti.SQL); err != nil {
			return nil, err
		}
		ti.RowCount = -1
		tables = append(tables, ti)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Bounded count probe (at most MaxSQLiteCountProbeRows+1 rows per table, views skipped, budget-capped)
	// so multi-GB tables never trigger full B-tree scans on open.
	countDeadline := time.Now().Add(400 * time.Millisecond)
	counted := 0
	for i := range tables {
		if tables[i].Type != "table" || counted >= MaxSQLiteSchemaCountedTable || time.Now().After(countDeadline) || qctx.Err() != nil {
			continue
		}
		counted++
		var cnt int64
		probeSQL := fmt.Sprintf("SELECT COUNT(*) FROM (SELECT 1 FROM %s LIMIT %d)", quoteSQLiteIdent(tables[i].Name), MaxSQLiteCountProbeRows+1)
		if err := db.QueryRowContext(qctx, probeSQL).Scan(&cnt); err == nil {
			if cnt > MaxSQLiteCountProbeRows {
				tables[i].RowCount = MaxSQLiteCountProbeRows
				tables[i].RowCountCapped = true
			} else {
				tables[i].RowCount = cnt
			}
		}
	}
	return tables, nil
}

// ReadSQLiteTableDetails reads column metadata and one paginated slice of rows from tableName.
func ReadSQLiteTableDetails(absPath, tableName string, page, pageSize int) ([]SQLiteColumnInfo, SQLiteTablePage, error) {
	return ReadSQLiteTableDetailsContext(context.Background(), absPath, tableName, page, pageSize)
}

// ReadSQLiteTableDetailsContext reads column metadata and one bounded page of rows from tableName with SQL-level BLOB/TEXT truncation.
func ReadSQLiteTableDetailsContext(ctx context.Context, absPath, tableName string, page, pageSize int) ([]SQLiteColumnInfo, SQLiteTablePage, error) {
	if page < 0 {
		page = 0
	}
	if pageSize <= 0 {
		pageSize = DefaultSQLitePageSize
	}
	qctx, cancel := withSQLiteTimeout(ctx)
	defer cancel()

	db, err := openSQLitePreviewRO(absPath)
	if err != nil {
		return nil, SQLiteTablePage{}, err
	}
	defer func() { _ = db.Close() }()

	// Validate table/view exists in sqlite_master before quoting (distinguish sql.ErrNoRows from timeouts/corruption).
	var exists int
	if err := db.QueryRowContext(qctx, `SELECT 1 FROM sqlite_master WHERE type IN ('table', 'view') AND name = ?`, tableName).Scan(&exists); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, SQLiteTablePage{}, fmt.Errorf("table not found: %s", tableName)
		}
		return nil, SQLiteTablePage{}, err
	}

	cols, perr := querySQLiteVisibleColumns(qctx, db, tableName)
	if perr != nil {
		return nil, SQLiteTablePage{}, perr
	}

	offset := page * pageSize
	if len(cols) == 0 {
		return nil, SQLiteTablePage{}, fmt.Errorf("no visible columns in %s", tableName)
	}
	exprs := make([]string, len(cols))
	for i, c := range cols {
		qc := quoteSQLiteIdent(c.Name)
		exprs[i] = fmt.Sprintf(
			"CASE WHEN typeof(%s)='null' THEN NULL WHEN typeof(%s)='blob' THEN printf('<BLOB %%d B>', length(%s)) WHEN typeof(%s)='text' AND length(%s)>512 THEN substr(%s,1,512)||'…' ELSE CAST(%s AS TEXT) END AS %s",
			qc, qc, qc, qc, qc, qc, qc, qc,
		)
	}
	selectList := strings.Join(exprs, ", ")
	q := fmt.Sprintf("SELECT %s FROM %s LIMIT %d OFFSET %d", selectList, quoteSQLiteIdent(tableName), pageSize+1, offset)
	dataRows, err := db.QueryContext(qctx, q)
	if err != nil {
		return cols, SQLiteTablePage{TableName: tableName, Page: page, PageSize: pageSize, TotalRows: -1}, err
	}
	defer func() { _ = dataRows.Close() }()

	colNames, err := dataRows.Columns()
	if err != nil {
		return cols, SQLiteTablePage{}, err
	}
	res := SQLiteTablePage{
		TableName: tableName,
		Columns:   colNames,
		Page:      page,
		PageSize:  pageSize,
		TotalRows: -1,
	}

	nullStrs := make([]sql.NullString, len(colNames))
	scanPtrs := make([]any, len(colNames))
	for i := range nullStrs {
		scanPtrs[i] = &nullStrs[i]
	}
	for dataRows.Next() {
		if len(res.Rows) >= pageSize {
			res.HasMore = true
			break
		}
		if err := dataRows.Scan(scanPtrs...); err != nil {
			return cols, res, err
		}
		row := make([]string, len(colNames))
		for i, ns := range nullStrs {
			if !ns.Valid {
				row[i] = "NULL"
			} else {
				row[i] = ns.String
			}
		}
		res.Rows = append(res.Rows, row)
	}
	if err := dataRows.Err(); err != nil {
		return cols, res, err
	}
	return cols, res, nil
}

// querySQLiteVisibleColumns uses PRAGMA table_xinfo so VIRTUAL (hidden=2) and STORED (hidden=3)
// GENERATED ALWAYS AS columns are preserved alongside normal columns (hidden=0), while skipping internal shadow columns (hidden=1).
func querySQLiteVisibleColumns(ctx context.Context, db *sql.DB, tableName string) ([]SQLiteColumnInfo, error) {
	qIdent := quoteSQLiteIdent(tableName)
	rows, err := db.QueryContext(ctx, "PRAGMA table_xinfo("+qIdent+")")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var cols []SQLiteColumnInfo
	for rows.Next() {
		var col SQLiteColumnInfo
		var notNull, pk, hidden int
		var dflt sql.NullString
		if err := rows.Scan(&col.CID, &col.Name, &col.Type, &notNull, &dflt, &pk, &hidden); err != nil {
			return nil, err
		}
		if hidden != 1 {
			col.NotNull, col.DefaultVal, col.PK = notNull != 0, dflt.String, pk != 0
			cols = append(cols, col)
		}
	}
	return cols, rows.Err()
}
