package dbview

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"modernc.org/sqlite"
)

type SQLiteSuite struct {
	suite.Suite
	ctx context.Context
}

func TestSQLiteSuite(t *testing.T) {
	suite.Run(t, new(SQLiteSuite))
}

func (s *SQLiteSuite) SetupTest() {
	s.ctx = context.Background()
}

const fixtureSQL = `
CREATE TABLE authors (id INTEGER PRIMARY KEY, name TEXT NOT NULL DEFAULT 'anon');
CREATE TABLE "odd ""name""" (x);
CREATE TABLE books (
	id INTEGER PRIMARY KEY,
	author_id INTEGER REFERENCES authors(id),
	editor_id INTEGER REFERENCES authors,
	title TEXT,
	cover BLOB,
	words INTEGER GENERATED ALWAYS AS (length(title)) VIRTUAL
);
CREATE UNIQUE INDEX books_title ON books(title);
CREATE INDEX books_lower ON books(lower(title), author_id);
CREATE VIEW titles AS SELECT title FROM books;
CREATE TRIGGER books_touch AFTER INSERT ON books BEGIN SELECT 1; END;
INSERT INTO authors (id, name) VALUES (1, 'Ann'), (2, 'Bo');
INSERT INTO books (id, author_id, title, cover) VALUES
	(1, 1, 'alpha', x'0102'),
	(2, 2, 'beta', NULL),
	(3, 1, 'gamma', NULL);
`

// fixture writes a database made by statements to a new file in dir.
func (s *SQLiteSuite) fixture(dir, name, statements string) string {
	path := filepath.Join(dir, name)
	db, err := sql.Open("sqlite", path)
	require.NoError(s.T(), err)
	_, err = db.Exec(statements)
	require.NoError(s.T(), err)
	require.NoError(s.T(), db.Close())
	return path
}

func (s *SQLiteSuite) open(path string) Conn {
	c, err := NewSQLite().Open(s.ctx, Target{Path: path})
	require.NoError(s.T(), err)
	s.T().Cleanup(func() { _ = c.Close() })
	return c
}

func (s *SQLiteSuite) books() Conn {
	return s.open(s.fixture(s.T().TempDir(), "app.db", fixtureSQL))
}

func (s *SQLiteSuite) TestSchema() {
	schema, err := s.books().Schema(s.ctx)
	require.NoError(s.T(), err)

	var names []string
	byName := map[string]Object{}
	for _, o := range schema.Objects {
		names = append(names, o.Type+":"+o.Name)
		byName[o.Name] = o
	}
	require.Equal(s.T(), []string{
		"table:authors", "table:books", `table:odd "name"`,
		"view:titles",
		"index:books_lower", "index:books_title",
		"trigger:books_touch",
	}, names)

	def := "'anon'"
	authors := byName["authors"]
	require.Empty(s.T(), authors.Table)
	require.Contains(s.T(), authors.SQL, "CREATE TABLE authors")
	require.Equal(s.T(), []Column{
		{Name: "id", Type: "INTEGER", PK: 1},
		{Name: "name", Type: "TEXT", NotNull: true, Default: &def},
	}, authors.Columns)
	require.Nil(s.T(), authors.ForeignKeys)

	books := byName["books"]
	require.Equal(s.T(), []ForeignKey{
		{From: "author_id", Table: "authors", To: "id"},
		{From: "editor_id", Table: "authors"},
	}, books.ForeignKeys)
	require.Equal(s.T(), 2, books.Columns[5].Hidden)

	require.Equal(s.T(), []Column{{Name: "title", Type: "TEXT"}}, byName["titles"].Columns)
	require.Nil(s.T(), byName["titles"].ForeignKeys)

	require.Equal(s.T(), "books", byName["books_title"].Table)
	require.Equal(s.T(), []string{"title"}, byName["books_title"].IndexColumns)
	require.True(s.T(), byName["books_title"].Unique)
	require.Equal(s.T(), []string{"(expression)", "author_id"}, byName["books_lower"].IndexColumns)
	require.False(s.T(), byName["books_lower"].Unique)

	require.Equal(s.T(), "books", byName["books_touch"].Table)
	require.Empty(s.T(), byName["books_touch"].Error)
}

func (s *SQLiteSuite) TestSchemaEmptyFile() {
	path := filepath.Join(s.T().TempDir(), "empty.db")
	require.NoError(s.T(), os.WriteFile(path, nil, 0o644))
	schema, err := s.open(path).Schema(s.ctx)
	require.NoError(s.T(), err)
	require.Empty(s.T(), schema.Objects)
}

func (s *SQLiteSuite) TestSchemaUnknownModule() {
	// A virtual table whose module this build lacks can't be described,
	// but the rest of the schema still is.
	path := s.fixture(s.T().TempDir(), "vt.db", `CREATE TABLE plain (a);
		PRAGMA writable_schema = ON;
		INSERT INTO sqlite_schema (type, name, tbl_name, rootpage, sql)
			VALUES ('table', 'vt', 'vt', 0, 'CREATE VIRTUAL TABLE vt USING nosuchmodule(a)');`)
	schema, err := s.open(path).Schema(s.ctx)
	require.NoError(s.T(), err)
	require.Len(s.T(), schema.Objects, 2)
	require.Equal(s.T(), "plain", schema.Objects[0].Name)
	require.Len(s.T(), schema.Objects[0].Columns, 1)
	require.Equal(s.T(), "vt", schema.Objects[1].Name)
	require.Contains(s.T(), schema.Objects[1].Error, "nosuchmodule")
}

func (s *SQLiteSuite) TestSchemaCanceled() {
	c := s.books()
	ctx, cancel := context.WithCancel(s.ctx)
	cancel()
	_, err := c.Schema(ctx)
	require.ErrorIs(s.T(), err, context.Canceled)
}

func (s *SQLiteSuite) TestRows() {
	c := s.books()
	cases := []struct {
		name  string
		q     TableQuery
		total int64
		ids   []any
	}{
		{"all", TableQuery{Table: "books"}, 3, []any{int64(1), int64(2), int64(3)}},
		{"sorted descending", TableQuery{Table: "books", Order: "title", Desc: true}, 3, []any{int64(3), int64(2), int64(1)}},
		{"sorted ascending", TableQuery{Table: "books", Order: "author_id"}, 3, []any{int64(1), int64(3), int64(2)}},
		{"filtered", TableQuery{Table: "books", Where: "author_id = 1"}, 2, []any{int64(1), int64(3)}},
		{"filter ending in a comment", TableQuery{Table: "books", Where: "author_id = 2 -- just Bo"}, 1, []any{int64(2)}},
		{"blank filter", TableQuery{Table: "books", Where: "  "}, 3, []any{int64(1), int64(2), int64(3)}},
		{"paged", TableQuery{Table: "books", Offset: 1, Limit: 1}, 3, []any{int64(2)}},
		{"negative offset", TableQuery{Table: "books", Offset: -5, Limit: 1}, 3, []any{int64(1)}},
		{"view", TableQuery{Table: "titles", Order: "title"}, 3, []any{"alpha", "beta", "gamma"}},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			page, err := c.Rows(s.ctx, tc.q)
			require.NoError(s.T(), err)
			require.Equal(s.T(), tc.total, page.Total)
			var ids []any
			for _, r := range page.Rows {
				ids = append(ids, r[0])
			}
			require.Equal(s.T(), tc.ids, ids)
		})
	}
}

func (s *SQLiteSuite) TestRowsValuesAndPaging() {
	c := s.books()
	page, err := c.Rows(s.ctx, TableQuery{Table: "books", Limit: 2})
	require.NoError(s.T(), err)
	require.True(s.T(), page.More)
	require.Equal(s.T(), []string{"id", "author_id", "editor_id", "title", "cover", "words"}, columnNames(page.Columns))
	require.Equal(s.T(), []any{int64(1), int64(1), nil, "alpha", BlobValue{Size: 2, Hex: "0102"}, int64(5)}, page.Rows[0])

	// A page as large as it may be.
	page, err = c.Rows(s.ctx, TableQuery{Table: "books", Limit: PageSize + 1})
	require.NoError(s.T(), err)
	require.False(s.T(), page.More)
	require.Len(s.T(), page.Rows, 3)
}

func (s *SQLiteSuite) TestRowsQuotedName() {
	page, err := s.books().Rows(s.ctx, TableQuery{Table: `odd "name"`, Order: "x"})
	require.NoError(s.T(), err)
	require.Zero(s.T(), page.Total)
	require.Empty(s.T(), page.Rows)
}

func (s *SQLiteSuite) TestRowsRefused() {
	c := s.books()
	cases := []struct {
		name string
		q    TableQuery
		err  string
	}{
		{"unknown table", TableQuery{Table: "nope"}, "no such table: nope"},
		{"index is not a table", TableQuery{Table: "books_title"}, "no such table: books_title"},
		{"unknown column", TableQuery{Table: "books", Order: "nope"}, "no such column: nope"},
		{"bad filter", TableQuery{Table: "books", Where: "nope ="}, "syntax error"},
		{"filter that writes", TableQuery{Table: "books", Where: "1) ; DELETE FROM books; SELECT (1"}, "not authorized"},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			_, err := c.Rows(s.ctx, tc.q)
			require.ErrorContains(s.T(), err, tc.err)
		})
	}
	page, err := c.Rows(s.ctx, TableQuery{Table: "books"})
	require.NoError(s.T(), err)
	require.EqualValues(s.T(), 3, page.Total)
}

func (s *SQLiteSuite) TestQuery() {
	c := s.books()
	res, err := c.Query(s.ctx, "SELECT b.title, a.name FROM books b JOIN authors a ON a.id = b.author_id ORDER BY b.id", 0)
	require.NoError(s.T(), err)
	require.Equal(s.T(), []string{"title", "name"}, columnNames(res.Columns))
	require.Equal(s.T(), [][]any{{"alpha", "Ann"}, {"beta", "Bo"}, {"gamma", "Ann"}}, res.Rows)
	require.False(s.T(), res.More)

	res, err = c.Query(s.ctx, "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n) SELECT i FROM n", MaxQueryRows+10)
	require.NoError(s.T(), err)
	require.Len(s.T(), res.Rows, MaxQueryRows)
	require.True(s.T(), res.More)

	res, err = c.Query(s.ctx, "SELECT 9007199254740993 AS big, 1e999 AS inf", 1)
	require.NoError(s.T(), err)
	require.Equal(s.T(), []any{"9007199254740993", "+Inf"}, res.Rows[0])
}

func (s *SQLiteSuite) TestQueryReadingPragmas() {
	c := s.books()
	for _, stmt := range []string{
		"PRAGMA table_info(books)",
		"PRAGMA user_version",
		"PRAGMA integrity_check(5)",
		"SELECT * FROM pragma_table_list",
	} {
		_, err := c.Query(s.ctx, stmt, 0)
		require.NoError(s.T(), err, stmt)
	}
}

func (s *SQLiteSuite) TestQueryRefused() {
	dir := s.T().TempDir()
	c := s.open(s.fixture(dir, "app.db", fixtureSQL))
	cases := []struct {
		name string
		sql  string
		err  string
	}{
		{"empty", "  ", "no statement to run"},
		{"syntax", "SELEC 1", "syntax error"},
		{"insert", "INSERT INTO authors (name) VALUES ('x')", "only reads"},
		{"update", "UPDATE authors SET name = 'x'", "only reads"},
		{"delete", "DELETE FROM authors", "only reads"},
		{"drop", "DROP TABLE authors", "only reads"},
		{"create", "CREATE TABLE t (a)", "only reads"},
		{"temp table", "CREATE TEMP TABLE t (a)", "only reads"},
		{"setting pragma", "PRAGMA query_only = 0", "only reads"},
		{"setting pragma on a table", "PRAGMA user_version = 3", "only reads"},
		{"attach", "ATTACH '" + filepath.Join(dir, "other.db") + "' AS other", "only reads"},
		{"vacuum into", "VACUUM INTO '" + filepath.Join(dir, "copy.db") + "'", "only reads"},
		{"begin", "BEGIN", "only reads"},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			_, err := c.Query(s.ctx, tc.sql, 0)
			require.ErrorContains(s.T(), err, tc.err)
		})
	}
	_, err := os.Stat(filepath.Join(dir, "copy.db"))
	require.ErrorIs(s.T(), err, os.ErrNotExist)
	_, err = os.Stat(filepath.Join(dir, "other.db"))
	require.ErrorIs(s.T(), err, os.ErrNotExist)

	res, err := c.Query(s.ctx, "SELECT count(*) FROM authors", 0)
	require.NoError(s.T(), err)
	require.Equal(s.T(), int64(2), res.Rows[0][0])
}

func (s *SQLiteSuite) TestQueryCanceled() {
	c := s.books()
	ctx, cancel := context.WithTimeout(s.ctx, 50*time.Millisecond)
	defer cancel()
	_, err := c.Query(ctx, "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n) SELECT count(*) FROM n", 0)
	require.Error(s.T(), err)
	require.Error(s.T(), ctx.Err())
}

func (s *SQLiteSuite) TestOpenSeesOtherWriters() {
	path := s.fixture(s.T().TempDir(), "wal.db", "PRAGMA journal_mode = WAL; CREATE TABLE t (a); INSERT INTO t VALUES (1);")
	writer, err := sql.Open("sqlite", path)
	require.NoError(s.T(), err)
	defer func() { _ = writer.Close() }()
	_, err = writer.Exec("INSERT INTO t VALUES (2)")
	require.NoError(s.T(), err)

	res, err := s.open(path).Query(s.ctx, "SELECT count(*) FROM t", 0)
	require.NoError(s.T(), err)
	require.Equal(s.T(), int64(2), res.Rows[0][0])
}

func (s *SQLiteSuite) TestOpenPathWithURIChars() {
	tmp := s.T().TempDir()
	dir := filepath.Join(tmp, "a dir?#%")
	require.NoError(s.T(), os.Mkdir(dir, 0o755))
	path := filepath.Join(dir, "x?.db")
	require.NoError(s.T(), os.Rename(s.fixture(tmp, "plain.db", "CREATE TABLE t (a)"), path))
	schema, err := s.open(path).Schema(s.ctx)
	require.NoError(s.T(), err)
	require.Len(s.T(), schema.Objects, 1)
}

// A file name can't add DSN parameters: each of these opens the named file,
// still read-only.
func (s *SQLiteSuite) TestOpenPathCannotAddDSNParameters() {
	for _, name := range []string{
		"x?mode=rw&_pragma=query_only(0)#.db",
		"c&vfs=memdb.db",
		"d%3Fmode=rwc.db",
		"a%20b.db",
	} {
		dir := s.T().TempDir()
		path := filepath.Join(dir, name)
		require.NoError(s.T(), os.Rename(s.fixture(dir, "plain.db", "CREATE TABLE t (a); INSERT INTO t VALUES (1)"), path))
		c := s.open(path)
		res, err := c.Query(s.ctx, "SELECT a FROM t", 10)
		require.NoError(s.T(), err, name)
		require.Equal(s.T(), [][]any{{int64(1)}}, res.Rows, name)
		_, err = c.Query(s.ctx, "INSERT INTO t VALUES (2)", 10)
		require.ErrorContains(s.T(), err, "only reads", name)
	}
}

func (s *SQLiteSuite) TestOpenRefused() {
	dir := s.T().TempDir()
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		require.NoError(s.T(), os.WriteFile(p, []byte(content), 0o644))
		return p
	}
	cases := []struct {
		name string
		path string
		err  error
	}{
		{"missing", filepath.Join(dir, "nope.db"), ErrNotFound},
		{"text file", write("notes.db", "hello, this is not a database"), ErrNotDatabase},
		{"short file", write("short.db", "SQLite"), ErrNotDatabase},
		{"directory", dir, ErrNotDatabase},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			_, err := NewSQLite().Open(s.ctx, Target{Path: tc.path})
			require.ErrorIs(s.T(), err, tc.err)
		})
	}
}

func (s *SQLiteSuite) TestOpenUnreadable() {
	// A path through a regular file fails to open for root too, and is not
	// a missing file.
	file := s.fixture(s.T().TempDir(), "plain.db", "CREATE TABLE t (a)")
	_, err := NewSQLite().Open(s.ctx, Target{Path: filepath.Join(file, "inner.db")})
	require.ErrorIs(s.T(), err, syscall.ENOTDIR)
	require.NotErrorIs(s.T(), err, ErrNotFound)
}

func (s *SQLiteSuite) TestOpenCanceled() {
	path := s.fixture(s.T().TempDir(), "app.db", "CREATE TABLE t (a)")
	ctx, cancel := context.WithCancel(s.ctx)
	cancel()
	_, err := NewSQLite().Open(ctx, Target{Path: path})
	require.ErrorIs(s.T(), err, context.Canceled)
}

func (s *SQLiteSuite) TestOpenUnknownDriver() {
	path := s.fixture(s.T().TempDir(), "app.db", "CREATE TABLE t (a)")
	_, err := SQLite{driver: "nosuchdriver"}.Open(s.ctx, Target{Path: path})
	require.ErrorContains(s.T(), err, "unknown driver")
}

func (s *SQLiteSuite) TestOpenDriverWithoutAuthorizer() {
	path := s.fixture(s.T().TempDir(), "app.db", "CREATE TABLE t (a)")
	db, mock, err := sqlmock.NewWithDSN(sqliteDSN(path))
	require.NoError(s.T(), err)
	defer func() { _ = db.Close() }()
	mock.ExpectClose()
	_, err = SQLite{driver: "sqlmock"}.Open(s.ctx, Target{Path: path})
	require.ErrorContains(s.T(), err, "can't refuse writes")
}

func (s *SQLiteSuite) TestReadOnlyAuthorizer() {
	cases := []struct {
		action     sqlite.AuthorizerActionCode
		arg1, arg2 string
		want       sqlite.AuthorizerReturnCode
	}{
		{sqlite.AuthRead, "t", "a", sqlite.AuthorizerOK},
		{sqlite.AuthSelect, "", "", sqlite.AuthorizerOK},
		{sqlite.AuthFunction, "", "lower", sqlite.AuthorizerOK},
		{sqlite.AuthRecursive, "", "", sqlite.AuthorizerOK},
		{sqlite.AuthPragma, "user_version", "", sqlite.AuthorizerOK},
		{sqlite.AuthPragma, "TABLE_INFO", "t", sqlite.AuthorizerOK},
		{sqlite.AuthPragma, "user_version", "3", sqlite.AuthorizerDeny},
		{sqlite.AuthInsert, "t", "", sqlite.AuthorizerDeny},
		{sqlite.AuthAttach, "x.db", "", sqlite.AuthorizerDeny},
	}
	for _, tc := range cases {
		require.Equal(s.T(), tc.want, readOnlyAuthorizer(tc.action, tc.arg1, tc.arg2, "", ""), "%d %s %s", tc.action, tc.arg1, tc.arg2)
	}
}

func (s *SQLiteSuite) TestExport() {
	c := s.books()
	cases := []struct {
		name string
		q    ExportQuery
		want string
	}{
		{"table", ExportQuery{Table: "authors"}, "id,name\n1,Ann\n2,Bo\n"},
		{"filtered and sorted", ExportQuery{Table: "books", Where: "author_id = 1", Order: "title", Desc: true},
			"id,author_id,editor_id,title,cover,words\n3,1,,gamma,,5\n1,1,,alpha,0102,5\n"},
		{"statement", ExportQuery{SQL: "SELECT name, 'a,b' AS quoted FROM authors ORDER BY id DESC", Table: "ignored"},
			"name,quoted\nBo,\"a,b\"\nAnn,\"a,b\"\n"},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			var out bytes.Buffer
			require.NoError(s.T(), c.Export(s.ctx, tc.q, &out))
			require.Equal(s.T(), tc.want, out.String())
		})
	}
}

func (s *SQLiteSuite) TestExportRefused() {
	c := s.books()
	cases := []struct {
		name string
		q    ExportQuery
		err  string
	}{
		{"unknown table", ExportQuery{Table: "nope"}, "no such table"},
		{"unknown column", ExportQuery{Table: "books", Order: "nope"}, "no such column"},
		{"write", ExportQuery{SQL: "DELETE FROM books"}, "only reads"},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			var out bytes.Buffer
			require.ErrorContains(s.T(), c.Export(s.ctx, tc.q, &out), tc.err)
			require.Empty(s.T(), out.String())
		})
	}
}

func columnNames(cols []Column) []string {
	names := make([]string, len(cols))
	for i, c := range cols {
		names[i] = c.Name
	}
	return names
}

// errBoom is the failure the mocked database returns.
var errBoom = errors.New("boom")

// mockConn is a sqliteConn on a sqlmock database, for the failures a real
// SQLite file can't be made to produce.
func (s *SQLiteSuite) mockConn() (*sqliteConn, sqlmock.Sqlmock) {
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherFunc(func(expected, actual string) error {
		if !strings.Contains(actual, expected) {
			return errors.New("unexpected query: " + actual)
		}
		return nil
	})))
	require.NoError(s.T(), err)
	conn, err := db.Conn(s.ctx)
	require.NoError(s.T(), err)
	s.T().Cleanup(func() {
		_ = conn.Close()
		_ = db.Close()
	})
	return &sqliteConn{conn: conn, now: time.Now, release: db.Close}, mock
}

func (s *SQLiteSuite) TestSchemaFailures() {
	objects := func() *sqlmock.Rows {
		return sqlmock.NewRows([]string{"type", "name", "tbl_name", "sql"})
	}
	cases := []struct {
		name   string
		expect func(m sqlmock.Sqlmock)
		err    string
		objErr string
	}{
		{"listing fails", func(m sqlmock.Sqlmock) {
			m.ExpectQuery("FROM sqlite_schema").WillReturnError(errBoom)
		}, "boom", ""},
		{"listing scan fails", func(m sqlmock.Sqlmock) {
			m.ExpectQuery("FROM sqlite_schema").WillReturnRows(objects().AddRow("table", nil, "t", nil))
		}, "converting NULL", ""},
		{"listing row fails", func(m sqlmock.Sqlmock) {
			m.ExpectQuery("FROM sqlite_schema").WillReturnRows(objects().AddRow("table", "t", "t", nil).RowError(0, errBoom))
		}, "boom", ""},
		{"columns fail", func(m sqlmock.Sqlmock) {
			m.ExpectQuery("FROM sqlite_schema").WillReturnRows(objects().AddRow("table", "t", "t", nil))
			m.ExpectQuery("pragma_table_xinfo").WillReturnError(errBoom)
		}, "", "boom"},
		{"column scan fails", func(m sqlmock.Sqlmock) {
			m.ExpectQuery("FROM sqlite_schema").WillReturnRows(objects().AddRow("table", "t", "t", nil))
			m.ExpectQuery("pragma_table_xinfo").WillReturnRows(sqlmock.NewRows([]string{"name", "type", "notnull", "dflt_value", "pk", "hidden"}).
				AddRow("a", "", "x", nil, 0, 0))
		}, "", "Scan error"},
		{"foreign keys fail", func(m sqlmock.Sqlmock) {
			m.ExpectQuery("FROM sqlite_schema").WillReturnRows(objects().AddRow("table", "t", "t", nil))
			m.ExpectQuery("pragma_table_xinfo").WillReturnRows(sqlmock.NewRows([]string{"name"}))
			m.ExpectQuery("pragma_foreign_key_list").WillReturnError(errBoom)
		}, "", "boom"},
		{"foreign key scan fails", func(m sqlmock.Sqlmock) {
			m.ExpectQuery("FROM sqlite_schema").WillReturnRows(objects().AddRow("table", "t", "t", nil))
			m.ExpectQuery("pragma_table_xinfo").WillReturnRows(sqlmock.NewRows([]string{"name"}))
			m.ExpectQuery("pragma_foreign_key_list").WillReturnRows(sqlmock.NewRows([]string{"from", "table", "to"}).AddRow(nil, "u", "id"))
		}, "", "converting NULL"},
		{"index columns fail", func(m sqlmock.Sqlmock) {
			m.ExpectQuery("FROM sqlite_schema").WillReturnRows(objects().AddRow("index", "i", "t", nil))
			m.ExpectQuery("pragma_index_info").WillReturnError(errBoom)
		}, "", "boom"},
		{"index column scan fails", func(m sqlmock.Sqlmock) {
			m.ExpectQuery("FROM sqlite_schema").WillReturnRows(objects().AddRow("index", "i", "t", nil))
			m.ExpectQuery("pragma_index_info").WillReturnRows(sqlmock.NewRows([]string{"name", "extra"}).AddRow("a", 1))
		}, "", "expected 2 destination arguments"},
		{"index unique fails", func(m sqlmock.Sqlmock) {
			m.ExpectQuery("FROM sqlite_schema").WillReturnRows(objects().AddRow("index", "i", "t", nil))
			m.ExpectQuery("pragma_index_info").WillReturnRows(sqlmock.NewRows([]string{"name"}).AddRow("a"))
			m.ExpectQuery("pragma_index_list").WillReturnError(errBoom)
		}, "", "boom"},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			c, m := s.mockConn()
			tc.expect(m)
			schema, err := c.Schema(s.ctx)
			if tc.err != "" {
				require.ErrorContains(s.T(), err, tc.err)
				return
			}
			require.NoError(s.T(), err)
			require.Contains(s.T(), schema.Objects[0].Error, tc.objErr)
		})
	}
}

func (s *SQLiteSuite) TestRowsFailures() {
	count := func(n int) *sqlmock.Rows { return sqlmock.NewRows([]string{"n"}).AddRow(n) }
	cases := []struct {
		name   string
		q      TableQuery
		expect func(m sqlmock.Sqlmock)
	}{
		{"table check fails", TableQuery{Table: "t"}, func(m sqlmock.Sqlmock) {
			m.ExpectQuery("FROM sqlite_schema").WillReturnError(errBoom)
		}},
		{"column check fails", TableQuery{Table: "t", Order: "a"}, func(m sqlmock.Sqlmock) {
			m.ExpectQuery("FROM sqlite_schema").WillReturnRows(count(1))
			m.ExpectQuery("pragma_table_xinfo").WillReturnError(errBoom)
		}},
		{"count fails", TableQuery{Table: "t"}, func(m sqlmock.Sqlmock) {
			m.ExpectQuery("FROM sqlite_schema").WillReturnRows(count(1))
			m.ExpectQuery("SELECT count(*) FROM").WillReturnError(errBoom)
		}},
		{"select fails", TableQuery{Table: "t"}, func(m sqlmock.Sqlmock) {
			m.ExpectQuery("FROM sqlite_schema").WillReturnRows(count(1))
			m.ExpectQuery("SELECT count(*) FROM").WillReturnRows(count(1))
			m.ExpectQuery("SELECT * FROM").WillReturnError(errBoom)
		}},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			c, m := s.mockConn()
			tc.expect(m)
			_, err := c.Rows(s.ctx, tc.q)
			require.ErrorIs(s.T(), err, errBoom)
		})
	}
}

func (s *SQLiteSuite) TestExportFailures() {
	cases := []struct {
		name   string
		q      ExportQuery
		expect func(m sqlmock.Sqlmock)
	}{
		{"column check fails", ExportQuery{Table: "t", Order: "a"}, func(m sqlmock.Sqlmock) {
			m.ExpectQuery("FROM sqlite_schema").WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(1))
			m.ExpectQuery("pragma_table_xinfo").WillReturnError(errBoom)
		}},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			c, m := s.mockConn()
			tc.expect(m)
			require.ErrorIs(s.T(), c.Export(s.ctx, tc.q, &bytes.Buffer{}), errBoom)
		})
	}
}

func (s *SQLiteSuite) TestSchemaCanceledWhileDescribing() {
	c, m := s.mockConn()
	ctx, cancel := context.WithTimeout(s.ctx, 50*time.Millisecond)
	defer cancel()
	m.ExpectQuery("FROM sqlite_schema").WillReturnRows(sqlmock.NewRows([]string{"type", "name", "tbl_name", "sql"}).AddRow("table", "t", "t", nil))
	m.ExpectQuery("pragma_table_xinfo").WillDelayFor(time.Second).WillReturnRows(sqlmock.NewRows([]string{"name"}))
	_, err := c.Schema(ctx)
	require.ErrorIs(s.T(), err, context.DeadlineExceeded)
}
