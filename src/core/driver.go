// Package core contains the driver-independent compression logic.
package core

import "iter"

// ValueType is a fundamental datatype of SQLite.
type ValueType int

const (
	NULL    ValueType = 0
	INTEGER ValueType = 1
	FLOAT   ValueType = 2
	TEXT    ValueType = 3
	BLOB    ValueType = 4
)

// FunctionFlag is a flag that can be passed to Conn.CreateFunction.
type FunctionFlag int

const (
	DETERMINISTIC FunctionFlag = 0x800
	INNOCUOUS     FunctionFlag = 0x200000
)

// Conn is the abstraction of a SQLite database connection.
type Conn interface {
	Exec(sql string) error
	Prepare(sql string) (Stmt, error)
	Begin() (Txn, error)
	CreateFunction(name string, nArg int, flag FunctionFlag, fn ScalarFunc) error
	CreateAggregateFunction(name string, nArg int, flag FunctionFlag, fn AggregateFunc) error
	Changes() int64
	ConnPtr() uintptr // used as the dictionary cache key
}

// Stmt is the abstraction of a prepared statement.
type Stmt interface {
	BindInt(pos int, val int)
	BindInt64(pos int, val int64)
	BindText(pos int, val string)
	BindBlob(pos int, val []byte)
	BindFloat(pos int, val float64)
	Step() (bool, error)
	ColumnInt(col int) int
	ColumnInt64(col int) int64
	ColumnFloat(col int) float64
	ColumnText(col int) string
	ColumnBlob(col int, buf []byte) []byte
	ColumnType(col int) ValueType
	Close() error
	Err() error
}

// Value is the abstraction of an SQL function argument.
type Value interface {
	Type() ValueType
	Int() int
	Int64() int64
	Float() float64
	Text() string
	Blob(buf []byte) []byte
	Bool() bool
}

// Context is the execution context of an SQL function.
type Context interface {
	ResultInt(val int)
	ResultInt64(val int64)
	ResultFloat(val float64)
	ResultText(val string)
	ResultBlob(val []byte)
	ResultNull()
	ResultError(err error)
	Conn() Conn
	SetAuxData(n int, data any)
	GetAuxData(n int) any
}

// Txn is the abstraction of a transaction.
type Txn interface {
	Commit() error
	Rollback() error
}

// ScalarFunc is the type of a scalar SQL function.
type ScalarFunc func(ctx Context, args []Value)

// AggregateFunc is the type of an aggregate SQL function.
type AggregateFunc func(ctx Context, seq iter.Seq[[]Value])
