// Package sqlitezstd adapts github.com/ncruces/go-sqlite3 to the core interface.
package sqlitezstd

import (
	"iter"
	"unsafe"

	"github.com/ApliNi/go-sqlite-zstd/core"
	"github.com/ncruces/go-sqlite3"
)

// Conn adapts *sqlite3.Conn to core.Conn.
type Conn struct {
	Conn *sqlite3.Conn
}

func (c *Conn) Exec(sql string) error {
	return c.Conn.Exec(sql)
}

func (c *Conn) Prepare(sql string) (core.Stmt, error) {
	stmt, _, err := c.Conn.Prepare(sql)
	if err != nil {
		return nil, err
	}
	if stmt == nil {
		return nil, nil
	}
	return &ncStmt{stmt: stmt}, nil
}

func (c *Conn) Begin() (core.Txn, error) {
	return &ncTxn{tx: c.Conn.Begin()}, nil
}

func (c *Conn) CreateFunction(name string, nArg int, flag core.FunctionFlag, fn core.ScalarFunc) error {
	return c.Conn.CreateFunction(name, nArg, sqlite3.FunctionFlag(flag),
		func(ctx sqlite3.Context, arg ...sqlite3.Value) {
			zctx := ncContext{conn: c, ctx: ctx}
			zargs := make([]core.Value, len(arg))
			for i := range arg {
				zargs[i] = ncValue{v: arg[i]}
			}
			fn(zctx, zargs)
		})
}

func (c *Conn) CreateAggregateFunction(name string, nArg int, flag core.FunctionFlag, fn core.AggregateFunc) error {
	return c.Conn.CreateAggregateFunction(name, nArg, sqlite3.FunctionFlag(flag),
		func(ctx *sqlite3.Context, seq iter.Seq[[]sqlite3.Value]) {
			zctx := ncContext{conn: c, ctx: *ctx}
			zseq := func(yield func([]core.Value) bool) {
				for rows := range seq {
					zrows := make([]core.Value, len(rows))
					for i := range rows {
						zrows[i] = ncValue{v: rows[i]}
					}
					if !yield(zrows) {
						break
					}
				}
			}
			fn(zctx, zseq)
		})
}

func (c *Conn) Changes() int64 {
	return c.Conn.Changes()
}

func (c *Conn) ConnPtr() uintptr {
	return uintptr(unsafe.Pointer(c.Conn))
}

// ncStmt adapts *sqlite3.Stmt to core.Stmt.
type ncStmt struct {
	stmt *sqlite3.Stmt
}

func (s *ncStmt) BindInt(pos int, val int) {
	_ = s.stmt.BindInt(pos, val)
}

func (s *ncStmt) BindInt64(pos int, val int64) {
	_ = s.stmt.BindInt64(pos, val)
}

func (s *ncStmt) BindText(pos int, val string) {
	_ = s.stmt.BindText(pos, val)
}

func (s *ncStmt) BindBlob(pos int, val []byte) {
	_ = s.stmt.BindBlob(pos, val)
}

func (s *ncStmt) BindFloat(pos int, val float64) {
	_ = s.stmt.BindFloat(pos, val)
}

func (s *ncStmt) Step() (bool, error) {
	return s.stmt.Step(), s.stmt.Err()
}

func (s *ncStmt) ColumnInt(col int) int {
	return s.stmt.ColumnInt(col)
}

func (s *ncStmt) ColumnInt64(col int) int64 {
	return s.stmt.ColumnInt64(col)
}

func (s *ncStmt) ColumnFloat(col int) float64 {
	return s.stmt.ColumnFloat(col)
}

func (s *ncStmt) ColumnText(col int) string {
	return s.stmt.ColumnText(col)
}

func (s *ncStmt) ColumnBlob(col int, buf []byte) []byte {
	return s.stmt.ColumnBlob(col, buf)
}

func (s *ncStmt) ColumnType(col int) core.ValueType {
	return ncType(s.stmt.ColumnType(col))
}

func (s *ncStmt) Close() error {
	return s.stmt.Close()
}

func (s *ncStmt) Err() error {
	return s.stmt.Err()
}

// ncValue adapts sqlite3.Value to core.Value.
type ncValue struct {
	v sqlite3.Value
}

func (v ncValue) Type() core.ValueType {
	return ncType(v.v.Type())
}

func (v ncValue) Int() int {
	return v.v.Int()
}

func (v ncValue) Int64() int64 {
	return v.v.Int64()
}

func (v ncValue) Float() float64 {
	return v.v.Float()
}

func (v ncValue) Text() string {
	return v.v.Text()
}

func (v ncValue) Blob(buf []byte) []byte {
	return v.v.Blob(buf)
}

func (v ncValue) Bool() bool {
	return v.v.Bool()
}

// ncContext adapts sqlite3.Context to core.Context.
type ncContext struct {
	conn *Conn
	ctx  sqlite3.Context
}

func (c ncContext) Conn() core.Conn {
	return c.conn
}

func (c ncContext) ResultInt(val int) {
	c.ctx.ResultInt(val)
}

func (c ncContext) ResultInt64(val int64) {
	c.ctx.ResultInt64(val)
}

func (c ncContext) ResultFloat(val float64) {
	c.ctx.ResultFloat(val)
}

func (c ncContext) ResultText(val string) {
	c.ctx.ResultText(val)
}

func (c ncContext) ResultBlob(val []byte) {
	c.ctx.ResultBlob(val)
}

func (c ncContext) ResultNull() {
	c.ctx.ResultNull()
}

func (c ncContext) ResultError(err error) {
	c.ctx.ResultError(err)
}

func (c ncContext) SetAuxData(n int, data any) {
	c.ctx.SetAuxData(n, data)
}

func (c ncContext) GetAuxData(n int) any {
	return c.ctx.GetAuxData(n)
}

// ncTxn adapts sqlite3.Txn to core.Txn.
type ncTxn struct {
	tx sqlite3.Txn
}

func (t *ncTxn) Commit() error {
	return t.tx.Commit()
}

func (t *ncTxn) Rollback() error {
	return t.tx.Rollback()
}

// ncType maps an ncruces datatype to a core.ValueType.
func ncType(t sqlite3.Datatype) core.ValueType {
	switch t {
	case sqlite3.INTEGER:
		return core.INTEGER
	case sqlite3.FLOAT:
		return core.FLOAT
	case sqlite3.TEXT:
		return core.TEXT
	case sqlite3.BLOB:
		return core.BLOB
	default:
		return core.NULL
	}
}
