// Package dbview reads databases for the app's Database panel: their schema,
// a page of a table's rows, and the result of a statement typed in its
// console. Everything it opens is read-only.
//
// An Engine opens one kind of database. SQLite files are the only kind so
// far; the result scanning and CSV writing here are plain database/sql, so
// another engine adds only how it connects and reads its schema.
package dbview

import (
	"context"
	"errors"
	"io"
	"time"
)

const (
	// QueryTimeout caps one request's work on a database.
	QueryTimeout = 30 * time.Second
	// PageSize is how many rows a table page holds unless asked for fewer.
	PageSize = 500
	// MaxQueryRows caps the rows one console statement returns.
	MaxQueryRows = 5000
	// maxText is the longest text value sent whole; longer ones are cut.
	maxText = 16 << 10
	// blobPreview is how many leading bytes of a blob are sent, as hex.
	blobPreview = 64
)

// ErrNotFound reports a database file that does not exist.
var ErrNotFound = errors.New("database not found")

// ErrNotDatabase reports a file that is not a database of the engine's kind.
var ErrNotDatabase = errors.New("not a SQLite database")

// InputError is a request the database can't run as given: an unknown
// table or column, a bad filter, an empty statement.
type InputError struct{ Msg string }

func (e *InputError) Error() string { return e.Msg }

// Target names the database to open.
type Target struct {
	// Path is the database file's absolute path.
	Path string
}

// Engine opens databases of one kind.
type Engine interface {
	Open(ctx context.Context, t Target) (Conn, error)
}

// Conn is one open, read-only database.
type Conn interface {
	Schema(ctx context.Context) (*Schema, error)
	Rows(ctx context.Context, q TableQuery) (*Page, error)
	Query(ctx context.Context, sql string, limit int) (*Result, error)
	// Export writes a table's rows, or a statement's, to w as CSV.
	Export(ctx context.Context, q ExportQuery, w io.Writer) error
	Close() error
}

// Schema lists a database's objects.
type Schema struct {
	Objects []Object `json:"objects"`
}

// Object is a table, view, index or trigger.
type Object struct {
	Type string `json:"type"`
	Name string `json:"name"`
	// Table is the table an index or trigger belongs to.
	Table       string       `json:"table,omitempty"`
	SQL         string       `json:"sql,omitempty"`
	Columns     []Column     `json:"columns,omitempty"`
	ForeignKeys []ForeignKey `json:"foreign_keys,omitempty"`
	// IndexColumns are an index's columns, in order.
	IndexColumns []string `json:"index_columns,omitempty"`
	Unique       bool     `json:"unique,omitempty"`
	// Error says why the object's details couldn't be read.
	Error string `json:"error,omitempty"`
}

// Column is a table's or a result's column.
type Column struct {
	Name    string  `json:"name"`
	Type    string  `json:"type,omitempty"`
	NotNull bool    `json:"not_null,omitempty"`
	Default *string `json:"default,omitempty"`
	// PK is the column's position in the primary key, from 1; 0 if not in it.
	PK int `json:"pk,omitempty"`
	// Hidden marks a generated (2, 3) or virtual table's hidden (1) column.
	Hidden int `json:"hidden,omitempty"`
}

// ForeignKey is a column referring to another table's column.
type ForeignKey struct {
	From  string `json:"from"`
	Table string `json:"table"`
	To    string `json:"to"`
}

// TableQuery asks for a page of a table's rows.
type TableQuery struct {
	Table string
	// Where is a SQL condition, typed by the user, that rows must meet.
	Where string
	// Order is the column to sort on; empty keeps the table's order.
	Order  string
	Desc   bool
	Offset int
	Limit  int
}

// ExportQuery names what to export: a table, like TableQuery but without
// paging, or a statement when SQL is set.
type ExportQuery struct {
	SQL   string
	Table string
	Where string
	Order string
	Desc  bool
}

// Result is a statement's columns and rows.
type Result struct {
	Columns []Column `json:"columns"`
	Rows    [][]any  `json:"rows"`
	// More is set when rows past the limit were left out.
	More      bool  `json:"more"`
	ElapsedMS int64 `json:"elapsed_ms"`
}

// Page is a page of a table's rows and how many rows match in all.
type Page struct {
	Result
	Total int64 `json:"total"`
}

// BlobValue stands for a blob: its size and its first bytes as hex.
type BlobValue struct {
	Size int    `json:"$blob"`
	Hex  string `json:"hex"`
}

// TextValue stands for a text too long to send whole.
type TextValue struct {
	Text string `json:"$text"`
	Size int    `json:"size"`
}
