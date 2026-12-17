package dbview

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/url"
	"os"
	"strings"
	"time"

	"modernc.org/sqlite"
)

// sqliteHeader starts every SQLite database file.
const sqliteHeader = "SQLite format 3\x00"

// readPragmas are the pragmas that take an argument yet only read: a table,
// an index, or how many problems to report. Any other pragma given a value
// would change a setting, and is refused.
var readPragmas = map[string]bool{
	"table_info":        true,
	"table_xinfo":       true,
	"table_list":        true,
	"index_list":        true,
	"index_info":        true,
	"index_xinfo":       true,
	"foreign_key_list":  true,
	"foreign_key_check": true,
	"integrity_check":   true,
	"quick_check":       true,
}

// SQLite opens SQLite database files, read-only.
type SQLite struct {
	// driver is the database/sql driver name; tests swap in another.
	driver string
}

// NewSQLite returns the SQLite engine.
func NewSQLite() SQLite { return SQLite{driver: "sqlite"} }

// sqliteDSN opens path read-only: the file is opened read-only, the
// connection refuses writes, and it waits a moment for a writer's lock.
func sqliteDSN(path string) string {
	return "file:" + (&url.URL{Path: path}).EscapedPath() + "?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(2000)"
}

// Open opens the SQLite file at t.Path. Statements on it may only read: an
// authorizer refuses every other kind as SQLite compiles it, so neither a
// write, nor ATTACH, VACUUM INTO or a pragma setting a value gets to run.
func (e SQLite) Open(ctx context.Context, t Target) (Conn, error) {
	if err := checkSQLiteFile(t.Path); err != nil {
		return nil, err
	}
	db, err := sql.Open(e.driver, sqliteDSN(t.Path))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	conn, err := db.Conn(ctx)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := conn.Raw(allowOnlyReads); err != nil {
		_ = conn.Close()
		_ = db.Close()
		return nil, err
	}
	return &sqliteConn{conn: conn, now: time.Now, release: db.Close}, nil
}

// checkSQLiteFile reports whether path is a SQLite file: it starts with the
// SQLite header, or is empty, which SQLite opens as an empty database.
func checkSQLiteFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrNotFound
		}
		return err
	}
	defer func() { _ = f.Close() }()
	head := make([]byte, len(sqliteHeader))
	n, err := io.ReadFull(f, head)
	if n == 0 && errors.Is(err, io.EOF) {
		return nil
	}
	if err != nil || string(head) != sqliteHeader {
		return ErrNotDatabase
	}
	return nil
}

// allowOnlyReads installs readOnlyAuthorizer on a driver connection.
func allowOnlyReads(driverConn any) error {
	r, ok := driverConn.(sqlite.AuthorizerRegisterer)
	if !ok {
		return errors.New("the database driver can't refuse writes")
	}
	return r.RegisterAuthorizer(readOnlyAuthorizer)
}

// readOnlyAuthorizer lets a statement read and nothing else.
func readOnlyAuthorizer(action sqlite.AuthorizerActionCode, arg1, arg2, _, _ string) sqlite.AuthorizerReturnCode {
	switch action {
	case sqlite.AuthRead, sqlite.AuthSelect, sqlite.AuthFunction, sqlite.AuthRecursive:
		return sqlite.AuthorizerOK
	case sqlite.AuthPragma:
		if arg2 == "" || readPragmas[strings.ToLower(arg1)] {
			return sqlite.AuthorizerOK
		}
	}
	return sqlite.AuthorizerDeny
}

// sqliteConn is an open SQLite database. Every statement runs on its one
// connection, which carries the read-only authorizer. release runs on Close,
// after the connection closes: it closes a file's database, or hands a CSV's
// copy back to the cache.
type sqliteConn struct {
	conn    *sql.Conn
	now     func() time.Time
	release func() error
}

// quoteIdent quotes name as a SQL identifier.
func quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func (c *sqliteConn) Close() error {
	return errors.Join(c.conn.Close(), c.release())
}

func (c *sqliteConn) Schema(ctx context.Context) (*Schema, error) {
	objects, err := c.objects(ctx)
	if err != nil {
		return nil, err
	}
	for i := range objects {
		if err := c.describe(ctx, &objects[i]); err != nil {
			objects[i].Error = err.Error()
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &Schema{Objects: objects}, nil
}

// objects lists the database's tables, views, indexes and triggers.
func (c *sqliteConn) objects(ctx context.Context) ([]Object, error) {
	rows, err := c.conn.QueryContext(ctx, `SELECT type, name, tbl_name, sql FROM sqlite_schema
		WHERE type IN ('table', 'view', 'index', 'trigger')
		ORDER BY CASE type WHEN 'table' THEN 0 WHEN 'view' THEN 1 WHEN 'index' THEN 2 ELSE 3 END, name`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	objects := []Object{}
	for rows.Next() {
		var o Object
		var text sql.NullString
		if err := rows.Scan(&o.Type, &o.Name, &o.Table, &text); err != nil {
			return nil, err
		}
		o.SQL = text.String
		if o.Type == "table" || o.Type == "view" {
			o.Table = ""
		}
		objects = append(objects, o)
	}
	return objects, rows.Err()
}

// describe adds o's columns, foreign keys or indexed columns.
func (c *sqliteConn) describe(ctx context.Context, o *Object) error {
	var err error
	switch o.Type {
	case "table", "view":
		if o.Columns, err = c.columns(ctx, o.Name); err != nil || o.Type == "view" {
			return err
		}
		o.ForeignKeys, err = c.foreignKeys(ctx, o.Name)
	case "index":
		if o.IndexColumns, err = c.indexColumns(ctx, o.Name); err != nil {
			return err
		}
		err = c.conn.QueryRowContext(ctx, `SELECT "unique" FROM pragma_index_list(?) WHERE name = ?`, o.Table, o.Name).Scan(&o.Unique)
	}
	return err
}

func (c *sqliteConn) columns(ctx context.Context, table string) ([]Column, error) {
	rows, err := c.conn.QueryContext(ctx, `SELECT name, type, "notnull", dflt_value, pk, hidden FROM pragma_table_xinfo(?) ORDER BY cid`, table)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	cols := []Column{}
	for rows.Next() {
		var col Column
		var def sql.NullString
		if err := rows.Scan(&col.Name, &col.Type, &col.NotNull, &def, &col.PK, &col.Hidden); err != nil {
			return nil, err
		}
		if def.Valid {
			col.Default = &def.String
		}
		cols = append(cols, col)
	}
	return cols, rows.Err()
}

func (c *sqliteConn) foreignKeys(ctx context.Context, table string) ([]ForeignKey, error) {
	rows, err := c.conn.QueryContext(ctx,
		// SQLite numbers a table's keys from the last one declared.
		`SELECT "from", "table", "to" FROM pragma_foreign_key_list(?) ORDER BY id DESC, seq`, table)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var fks []ForeignKey
	for rows.Next() {
		var fk ForeignKey
		// "to" is NULL when the key refers to the other table's primary key.
		var to sql.NullString
		if err := rows.Scan(&fk.From, &fk.Table, &to); err != nil {
			return nil, err
		}
		fk.To = to.String
		fks = append(fks, fk)
	}
	return fks, rows.Err()
}

func (c *sqliteConn) indexColumns(ctx context.Context, index string) ([]string, error) {
	rows, err := c.conn.QueryContext(ctx, `SELECT name FROM pragma_index_info(?) ORDER BY seqno`, index)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var cols []string
	for rows.Next() {
		// The name is NULL for an expression.
		var name sql.NullString
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		if !name.Valid {
			name.String = "(expression)"
		}
		cols = append(cols, name.String)
	}
	return cols, rows.Err()
}

func (c *sqliteConn) Rows(ctx context.Context, q TableQuery) (*Page, error) {
	from, err := c.tableFrom(ctx, q.Table, q.Where)
	if err != nil {
		return nil, err
	}
	order, err := c.orderBy(ctx, q.Table, q.Order, q.Desc)
	if err != nil {
		return nil, err
	}
	limit := q.Limit
	if limit <= 0 || limit > PageSize {
		limit = PageSize
	}
	offset := max(q.Offset, 0)
	page := &Page{}
	if err := c.conn.QueryRowContext(ctx, "SELECT count(*)"+from).Scan(&page.Total); err != nil {
		return nil, err
	}
	// One row past the page tells whether there are more.
	res, err := runQuery(ctx, c.conn, c.now, limit, "SELECT *"+from+order+" LIMIT ? OFFSET ?", limit+1, offset)
	if err != nil {
		return nil, err
	}
	page.Result = *res
	return page, nil
}

// tableFrom is " FROM table [WHERE (where)]", once table is known to exist.
// where is the user's own SQL; the connection lets it only read. It ends
// on a line of its own, so a trailing -- comment can't swallow the ")".
func (c *sqliteConn) tableFrom(ctx context.Context, table, where string) (string, error) {
	var n int
	if err := c.conn.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type IN ('table', 'view') AND name = ?`, table).Scan(&n); err != nil {
		return "", err
	}
	if n == 0 {
		return "", &InputError{Msg: "no such table: " + table}
	}
	from := " FROM " + quoteIdent(table)
	if strings.TrimSpace(where) != "" {
		from += " WHERE (" + where + "\n)"
	}
	return from, nil
}

// orderBy is " ORDER BY column [DESC]", once column is known to be one of
// table's: SQLite would read an unknown quoted name as a string, and sort
// by nothing.
func (c *sqliteConn) orderBy(ctx context.Context, table, column string, desc bool) (string, error) {
	if column == "" {
		return "", nil
	}
	var n int
	if err := c.conn.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_xinfo(?) WHERE name = ?`, table, column).Scan(&n); err != nil {
		return "", err
	}
	if n == 0 {
		return "", &InputError{Msg: "no such column: " + column}
	}
	order := " ORDER BY " + quoteIdent(column)
	if desc {
		order += " DESC"
	}
	return order, nil
}

func (c *sqliteConn) Query(ctx context.Context, statement string, limit int) (*Result, error) {
	if strings.TrimSpace(statement) == "" {
		return nil, &InputError{Msg: "no statement to run"}
	}
	if limit <= 0 {
		limit = PageSize
	}
	res, err := runQuery(ctx, c.conn, c.now, min(limit, MaxQueryRows), statement)
	if err != nil {
		return nil, readOnlyError(err)
	}
	return res, nil
}

// sqliteAuth is SQLITE_AUTH, the code of a statement the authorizer refused.
const sqliteAuth = 23

// readOnlyError says why the authorizer refused a statement.
func readOnlyError(err error) error {
	var se *sqlite.Error
	if errors.As(err, &se) && se.Code() == sqliteAuth {
		return &InputError{Msg: "the Database panel only reads: " + err.Error()}
	}
	return err
}

func (c *sqliteConn) Export(ctx context.Context, q ExportQuery, w io.Writer) error {
	if strings.TrimSpace(q.SQL) != "" {
		if err := writeCSV(ctx, c.conn, w, q.SQL); err != nil {
			return readOnlyError(err)
		}
		return nil
	}
	from, err := c.tableFrom(ctx, q.Table, q.Where)
	if err != nil {
		return err
	}
	order, err := c.orderBy(ctx, q.Table, q.Order, q.Desc)
	if err != nil {
		return err
	}
	return writeCSV(ctx, c.conn, w, "SELECT *"+from+order)
}
