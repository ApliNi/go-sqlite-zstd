// Package sqlitezstd adapts zombiezen.com/go/sqlite to the core interface.
package sqlitezstd

import (
	"fmt"
	"strconv"
	"strings"
	"unsafe"

	"github.com/ApliNi/go-sqlite-zstd/core"
	"zombiezen.com/go/sqlite"
)

// Conn adapts *sqlite.Conn to core.Conn.
type Conn struct {
	Conn *sqlite.Conn
}

// Exec runs one or more SQL statements. zombiezen has no Conn.Exec method,
// so statements are prepared transiently and stepped to completion.
func (c *Conn) Exec(sql string) error {
	for {
		sql = strings.TrimSpace(sql)
		if sql == "" {
			return nil
		}
		stmt, trailingBytes, err := c.Conn.PrepareTransient(sql)
		if err != nil {
			return err
		}
		// trailingBytes is the number of bytes at the end of sql that were
		// not consumed by the prepared statement. Consume them so the loop
		// makes progress on multi-statement strings.
		consumed := len(sql) - trailingBytes
		if consumed <= 0 {
			stmt.Finalize()
			return fmt.Errorf("sqlite: no statement consumed from %q", sql)
		}
		sql = sql[consumed:]
		for {
			hasRow, err := stmt.Step()
			if err != nil {
				stmt.Finalize()
				return err
			}
			if !hasRow {
				break
			}
		}
		if err := stmt.Finalize(); err != nil {
			return err
		}
	}
}

func (c *Conn) Prepare(sql string) (core.Stmt, error) {
	stmt, err := c.Conn.Prepare(sql)
	if err != nil {
		return nil, err
	}
	return &zzStmt{stmt: stmt}, nil
}

func (c *Conn) Begin() (core.Txn, error) {
	if err := c.Exec(`BEGIN`); err != nil {
		return nil, err
	}
	return &zzTxn{c: c}, nil
}

func (c *Conn) CreateFunction(name string, nArg int, flag core.FunctionFlag, fn core.ScalarFunc) error {
	return c.Conn.CreateFunction(name, &sqlite.FunctionImpl{
		NArgs:         nArg,
		Deterministic: flag&core.DETERMINISTIC != 0,
		AllowIndirect: flag&core.INNOCUOUS != 0,
		Scalar: func(ctx sqlite.Context, args []sqlite.Value) (sqlite.Value, error) {
			zctx := &zzContext{conn: c, ctx: ctx}
			zargs := make([]core.Value, len(args))
			for i := range args {
				zargs[i] = newZZValue(args[i])
			}
			fn(zctx, zargs)
			return zctx.result.toValue(), zctx.result.err
		},
	})
}

func (c *Conn) CreateAggregateFunction(name string, nArg int, flag core.FunctionFlag, fn core.AggregateFunc) error {
	return c.Conn.CreateFunction(name, &sqlite.FunctionImpl{
		NArgs:         nArg,
		Deterministic: flag&core.DETERMINISTIC != 0,
		AllowIndirect: flag&core.INNOCUOUS != 0,
		MakeAggregate: func(ctx sqlite.Context) (sqlite.AggregateFunction, error) {
			return &zzAggregate{conn: c, fn: fn}, nil
		},
	})
}

func (c *Conn) Changes() int64 {
	return int64(c.Conn.Changes())
}

func (c *Conn) ConnPtr() uintptr {
	return uintptr(unsafe.Pointer(c.Conn))
}

// zzStmt adapts *sqlite.Stmt to core.Stmt.
type zzStmt struct {
	stmt *sqlite.Stmt
	err  error
}

func (s *zzStmt) BindInt(pos int, val int) {
	s.stmt.BindInt64(pos, int64(val))
}

func (s *zzStmt) BindInt64(pos int, val int64) {
	s.stmt.BindInt64(pos, val)
}

func (s *zzStmt) BindText(pos int, val string) {
	s.stmt.BindText(pos, val)
}

func (s *zzStmt) BindBlob(pos int, val []byte) {
	s.stmt.BindBytes(pos, val)
}

func (s *zzStmt) BindFloat(pos int, val float64) {
	s.stmt.BindFloat(pos, val)
}

func (s *zzStmt) Step() (bool, error) {
	hasRow, err := s.stmt.Step()
	s.err = err
	return hasRow, err
}

func (s *zzStmt) ColumnInt(col int) int {
	return s.stmt.ColumnInt(col)
}

func (s *zzStmt) ColumnInt64(col int) int64 {
	return s.stmt.ColumnInt64(col)
}

func (s *zzStmt) ColumnFloat(col int) float64 {
	return s.stmt.ColumnFloat(col)
}

func (s *zzStmt) ColumnText(col int) string {
	return s.stmt.ColumnText(col)
}

// ColumnBlob appends the column value to buf. zombiezen has no
// ColumnBlob(col, buf) method; use ColumnLen + ColumnBytes instead.
func (s *zzStmt) ColumnBlob(col int, buf []byte) []byte {
	n := s.stmt.ColumnLen(col)
	start := len(buf)
	buf = append(buf, make([]byte, n)...)
	s.stmt.ColumnBytes(col, buf[start:])
	return buf
}

func (s *zzStmt) ColumnType(col int) core.ValueType {
	return zzType(s.stmt.ColumnType(col))
}

// Close finalizes the statement. zombiezen calls this Finalize.
func (s *zzStmt) Close() error {
	if s.stmt == nil {
		return nil
	}
	err := s.stmt.Finalize()
	s.stmt = nil
	return err
}

func (s *zzStmt) Err() error {
	return s.err
}

// zzTxn adapts a raw transaction started via BEGIN to core.Txn.
type zzTxn struct {
	c *Conn
}

func (t *zzTxn) Commit() error {
	return t.c.Exec(`COMMIT`)
}

func (t *zzTxn) Rollback() error {
	return t.c.Exec(`ROLLBACK`)
}

// zzValue is a snapshot of a zombiezen sqlite.Value that is safe to
// retain beyond the duration of the callback it was received from.
type zzValue struct {
	typ core.ValueType
	i   int64
	f   float64
	s   string
	b   []byte
}

func newZZValue(v sqlite.Value) core.Value {
	switch v.Type() {
	case sqlite.TypeNull:
		return zzValue{typ: core.NULL}
	case sqlite.TypeInteger:
		return zzValue{typ: core.INTEGER, i: v.Int64()}
	case sqlite.TypeFloat:
		return zzValue{typ: core.FLOAT, f: v.Float()}
	case sqlite.TypeText:
		return zzValue{typ: core.TEXT, s: v.Text()}
	case sqlite.TypeBlob:
		return zzValue{typ: core.BLOB, b: v.Blob()}
	default:
		return zzValue{typ: core.TEXT, s: v.Text()}
	}
}

func (v zzValue) Type() core.ValueType {
	return v.typ
}

func (v zzValue) Int() int {
	return int(v.Int64())
}

func (v zzValue) Int64() int64 {
	switch v.typ {
	case core.FLOAT:
		return int64(v.f)
	case core.TEXT:
		n, _ := strconv.ParseInt(strings.TrimSpace(v.s), 10, 64)
		return n
	case core.BLOB:
		n, _ := strconv.ParseInt(strings.TrimSpace(string(v.b)), 10, 64)
		return n
	default:
		return v.i
	}
}

func (v zzValue) Float() float64 {
	switch v.typ {
	case core.INTEGER:
		return float64(v.i)
	case core.TEXT:
		f, _ := strconv.ParseFloat(strings.TrimSpace(v.s), 64)
		return f
	case core.BLOB:
		f, _ := strconv.ParseFloat(strings.TrimSpace(string(v.b)), 64)
		return f
	default:
		return v.f
	}
}

func (v zzValue) Text() string {
	switch v.typ {
	case core.BLOB:
		return string(v.b)
	case core.INTEGER:
		return strconv.FormatInt(v.i, 10)
	case core.FLOAT:
		return strconv.FormatFloat(v.f, 'g', -1, 64)
	default:
		return v.s
	}
}

func (v zzValue) Blob(buf []byte) []byte {
	switch v.typ {
	case core.TEXT:
		return append(buf, v.s...)
	case core.INTEGER:
		return append(buf, strconv.FormatInt(v.i, 10)...)
	case core.FLOAT:
		return append(buf, strconv.FormatFloat(v.f, 'g', -1, 64)...)
	default:
		return append(buf, v.b...)
	}
}

func (v zzValue) Bool() bool {
	switch v.typ {
	case core.TEXT:
		return len(v.s) > 0
	case core.BLOB:
		return len(v.b) > 0
	default:
		return v.f != 0 || v.i != 0
	}
}

// zzResult captures the result produced through a zzContext.
type zzResult struct {
	set  bool
	kind core.ValueType
	i    int64
	f    float64
	s    string
	b    []byte
	err  error
}

func (r zzResult) toValue() sqlite.Value {
	if r.err != nil {
		return sqlite.Value{}
	}
	switch r.kind {
	case core.INTEGER:
		return sqlite.IntegerValue(r.i)
	case core.FLOAT:
		return sqlite.FloatValue(r.f)
	case core.TEXT:
		return sqlite.TextValue(r.s)
	case core.BLOB:
		return sqlite.BlobValue(r.b)
	default:
		return sqlite.Value{} // NULL
	}
}

// zzContext adapts a zombiezen sqlite.Context to core.Context.
// zombiezen functions return (Value, error) instead of writing results
// through the context, so results are captured here and converted.
type zzContext struct {
	conn   *Conn
	ctx    sqlite.Context
	result zzResult
}

func (c *zzContext) Conn() core.Conn {
	return c.conn
}

func (c *zzContext) ResultInt(val int) {
	c.result = zzResult{set: true, kind: core.INTEGER, i: int64(val)}
}

func (c *zzContext) ResultInt64(val int64) {
	c.result = zzResult{set: true, kind: core.INTEGER, i: val}
}

func (c *zzContext) ResultFloat(val float64) {
	c.result = zzResult{set: true, kind: core.FLOAT, f: val}
}

func (c *zzContext) ResultText(val string) {
	c.result = zzResult{set: true, kind: core.TEXT, s: val}
}

func (c *zzContext) ResultBlob(val []byte) {
	c.result = zzResult{set: true, kind: core.BLOB, b: val}
}

func (c *zzContext) ResultNull() {
	c.result = zzResult{set: true, kind: core.NULL}
}

func (c *zzContext) ResultError(err error) {
	c.result = zzResult{set: true, err: err}
}

func (c *zzContext) SetAuxData(n int, data any) {
	c.ctx.SetAuxData(n, data)
}

func (c *zzContext) GetAuxData(n int) any {
	return c.ctx.AuxData(n)
}

// zzAggregate adapts the core iter.Seq-based aggregate to the zombiezen
// MakeAggregate/Step/WindowValue/Finalize pattern. Rows are accumulated in
// Step (as snapshots) and replayed through the core aggregate function in
// WindowValue.
type zzAggregate struct {
	conn *Conn
	rows [][]core.Value
	fn   core.AggregateFunc
}

func (a *zzAggregate) Step(ctx sqlite.Context, rowArgs []sqlite.Value) error {
	zargs := make([]core.Value, len(rowArgs))
	for i := range rowArgs {
		zargs[i] = newZZValue(rowArgs[i])
	}
	a.rows = append(a.rows, zargs)
	return nil
}

func (a *zzAggregate) WindowValue(ctx sqlite.Context) (sqlite.Value, error) {
	zctx := &zzContext{conn: a.conn, ctx: ctx}
	a.fn(zctx, func(yield func([]core.Value) bool) {
		for _, row := range a.rows {
			if !yield(row) {
				break
			}
		}
	})
	return zctx.result.toValue(), zctx.result.err
}

func (a *zzAggregate) WindowInverse(ctx sqlite.Context, rowArgs []sqlite.Value) error {
	return nil
}

func (a *zzAggregate) Finalize(ctx sqlite.Context) {}

// zzType maps a zombiezen ColumnType to a core.ValueType.
func zzType(t sqlite.ColumnType) core.ValueType {
	switch t {
	case sqlite.TypeInteger:
		return core.INTEGER
	case sqlite.TypeFloat:
		return core.FLOAT
	case sqlite.TypeText:
		return core.TEXT
	case sqlite.TypeBlob:
		return core.BLOB
	default:
		return core.NULL
	}
}
