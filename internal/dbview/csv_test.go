package dbview

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/iotest"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

type CSVSuite struct {
	suite.Suite
	ctx context.Context
	dir string
	csv *CSV
	// reads counts the files the engine read.
	reads int
	// timers are the idle timers set, in order.
	timers []func()
}

func TestCSVSuite(t *testing.T) {
	suite.Run(t, new(CSVSuite))
}

func (s *CSVSuite) SetupTest() {
	s.ctx = context.Background()
	s.dir = s.T().TempDir()
	s.reads = 0
	s.timers = nil
	s.csv = NewCSV()
	open := s.csv.open
	s.csv.open = func(name string) (io.ReadCloser, error) {
		s.reads++
		return open(name)
	}
	s.csv.afterFunc = func(_ time.Duration, f func()) func() bool {
		s.timers = append(s.timers, f)
		return func() bool { return true }
	}
}

// write writes content to name in the test's folder, with a modification
// time of at, so a rewrite is seen as a change.
func (s *CSVSuite) write(name, content string, at time.Time) string {
	path := filepath.Join(s.dir, name)
	require.NoError(s.T(), os.WriteFile(path, []byte(content), 0o600))
	require.NoError(s.T(), os.Chtimes(path, at, at))
	return path
}

var t0 = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func (s *CSVSuite) open(path string) Conn {
	c, err := s.csv.Open(s.ctx, Target{Path: path})
	require.NoError(s.T(), err)
	return c
}

func (s *CSVSuite) count(c Conn, table string) any {
	res, err := c.Query(s.ctx, "SELECT count(*) FROM "+quoteIdent(table), 1)
	require.NoError(s.T(), err)
	return res.Rows[0][0]
}

func (s *CSVSuite) TestReadsATable() {
	path := s.write("sales 2026.csv", "\xef\xbb\xbfid,name,price,zip,,name\n"+
		"1,\"Ann, Jr\",9.5,01234,x,dup\n"+
		"2,Bo,,02000\n"+
		"3,Cy,10,12345,y,z,extra\n", t0)
	c := s.open(path)
	defer func() { require.NoError(s.T(), c.Close()) }()

	schema, err := c.Schema(s.ctx)
	require.NoError(s.T(), err)
	require.Len(s.T(), schema.Objects, 1)
	table := schema.Objects[0]
	require.Equal(s.T(), "sales_2026", table.Name)
	var cols []string
	for _, col := range table.Columns {
		cols = append(cols, col.Name+" "+col.Type)
	}
	require.Equal(s.T(), []string{"id INTEGER", "name TEXT", "price REAL", "zip TEXT", "column 5 TEXT", "name_2 TEXT", "column 7 TEXT"}, cols)

	page, err := c.Rows(s.ctx, TableQuery{Table: "sales_2026", Where: "price IS NULL", Limit: 10})
	require.NoError(s.T(), err)
	require.Equal(s.T(), int64(1), page.Total)
	require.Equal(s.T(), []any{int64(2), "Bo", nil, "02000", nil, nil, nil}, page.Rows[0])

	res, err := c.Query(s.ctx, "SELECT name, zip, \"column 7\" FROM sales_2026 ORDER BY id", 10)
	require.NoError(s.T(), err)
	require.Equal(s.T(), [][]any{{"Ann, Jr", "01234", nil}, {"Bo", "02000", nil}, {"Cy", "12345", "extra"}}, res.Rows)

	var out bytes.Buffer
	require.NoError(s.T(), c.Export(s.ctx, ExportQuery{SQL: "SELECT id, price FROM sales_2026"}, &out))
	require.Equal(s.T(), "id,price\n1,9.5\n2,\n3,10\n", out.String())
}

func (s *CSVSuite) TestRefusesWrites() {
	c := s.open(s.write("t.csv", "a\n1\n", t0))
	defer func() { _ = c.Close() }()
	for _, stmt := range []string{"DELETE FROM t", "INSERT INTO t VALUES (2)", "DROP TABLE t", "ATTACH 'x.db' AS x"} {
		_, err := c.Query(s.ctx, stmt, 1)
		require.ErrorContains(s.T(), err, "only reads", stmt)
	}
	require.Equal(s.T(), int64(1), s.count(c, "t"))
}

func (s *CSVSuite) TestSeparators() {
	cases := []struct {
		name, file, content string
		want                []string
	}{
		{"comma", "a.csv", "x,y\n1,2\n", []string{"x", "y"}},
		{"semicolon", "a.csv", "x;y\n1;2\n", []string{"x", "y"}},
		{"tab in a csv", "a.csv", "x\ty\n1\t2\n", []string{"x", "y"}},
		{"pipe", "a.csv", "x|y\n1|2\n", []string{"x", "y"}},
		{"quoted separators don't count", "a.csv", "\"a;b;c\",d\n1,2\n", []string{"a;b;c", "d"}},
		{"a quoted newline in the header", "a.csv", "\"a\nb;c\",d\n1,2\n", []string{"a\nb;c", "d"}},
		{"tsv is always tabs", "a.TSV", "x,1\ty;2\n1\t2\n", []string{"x,1", "y;2"}},
		{"no separator is one column", "a.csv", "only\n1\n", []string{"only"}},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			header, _, err := parseCSV(strings.NewReader(tc.content), strings.HasSuffix(strings.ToLower(tc.file), ".tsv"))
			require.NoError(s.T(), err)
			require.Equal(s.T(), tc.want, header)
		})
	}
}

func (s *CSVSuite) TestValueKinds() {
	cases := []struct {
		v    string
		want csvKind
	}{
		{"42", kindInteger},
		{"-7", kindInteger},
		{"0", kindInteger},
		{"-0", kindInteger},
		{"1.5", kindReal},
		{"1e3", kindReal},
		{"0.25", kindReal},
		{"99999999999999999999", kindReal},
		{"007", kindText},
		{"-01", kindText},
		{"NaN", kindText},
		{"inf", kindText},
		{"0x1p-2", kindText},
		{"1,5", kindText},
		{" 5", kindText},
		{"abc", kindText},
	}
	for _, tc := range cases {
		require.Equal(s.T(), tc.want, valueKind(tc.v), tc.v)
	}
	require.Equal(s.T(), []csvKind{kindReal, kindText, kindText, kindInteger}, columnKinds([][]string{{"1", "a", "", "3"}, {"2.5", "1", ""}}, 4))
}

func (s *CSVSuite) TestTableName() {
	for path, want := range map[string]string{
		"/w/sales.csv":                "sales",
		"/w/sales 2026.csv":           "sales_2026",
		"/w/2026-q1.tsv":              "t_2026_q1",
		"/w/_9.csv":                   "_9",
		"/w/Ventes été.CSV":           "Ventes_été",
		`/w/x"; DROP TABLE y; --.csv`: "x___DROP_TABLE_y____",
		"/w/.csv":                     "data",
		"/w/a.b.csv":                  "a_b",
	} {
		require.Equal(s.T(), want, tableName(path), path)
	}
}

func (s *CSVSuite) TestHeaderNames() {
	require.Equal(s.T(), []string{"a", "column 2", "A_2", "a_3", "column 5"}, headerNames([]string{" a ", "", "A", "a"}, 5))
}

func (s *CSVSuite) TestOpenFailures() {
	plain := s.write("plain.csv", "a\n", t0)
	cases := []struct {
		name  string
		path  string
		setup func()
		err   string
		is    error
	}{
		{"missing", filepath.Join(s.dir, "gone.csv"), nil, "", ErrNotFound},
		{"under a file", filepath.Join(plain, "x.csv"), nil, "", syscall.ENOTDIR},
		{"too large", s.write("big.csv", "a\n1\n2\n", t0), func() { s.csv.maxBytes = 3 }, "CSV files over 0 MB don't open", nil},
		{"empty", s.write("empty.csv", "", t0), nil, "the file is empty", nil},
		{"unreadable", s.write("x.csv", "a\n", t0), func() {
			s.csv.open = func(string) (io.ReadCloser, error) { return nil, errBoom }
		}, "boom", nil},
		{"header fails", s.write("x.csv", "a\n", t0), func() {
			s.csv.open = func(string) (io.ReadCloser, error) { return io.NopCloser(iotest.ErrReader(errBoom)), nil }
		}, "boom", nil},
		{"row fails", s.write("x.csv", "a\n", t0), func() {
			s.csv.open = func(string) (io.ReadCloser, error) {
				return io.NopCloser(io.MultiReader(strings.NewReader("a\n1\n"), iotest.ErrReader(errBoom))), nil
			}
		}, "boom", nil},
		{"no driver", s.write("x.csv", "a\n", t0), func() { s.csv.driver = "none" }, "unknown driver", nil},
		{"too many columns", s.write("wide.csv", strings.Repeat("c,", 2100)+"c\n", t0), nil, "too many columns", nil},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			s.SetupTest()
			if tc.setup != nil {
				tc.setup()
			}
			_, err := s.csv.Open(s.ctx, Target{Path: tc.path})
			if tc.is != nil {
				require.ErrorIs(s.T(), err, tc.is)
			} else {
				require.ErrorContains(s.T(), err, tc.err)
			}
			// A failed read leaves nothing held.
			require.Empty(s.T(), s.csv.entries)
			require.Zero(s.T(), s.csv.held)
		})
	}
}

func (s *CSVSuite) TestAConnectionTheGuardRefuses() {
	path := s.write("t.csv", "a\n", t0)
	s.csv.guard = func(any) error { return errBoom }
	_, err := s.csv.Open(s.ctx, Target{Path: path})
	require.ErrorIs(s.T(), err, errBoom)
	// The file was read fine, so its copy stays for the next request.
	require.Len(s.T(), s.csv.entries, 1)
	require.Zero(s.T(), s.csv.entries[path].users)
}

func (s *CSVSuite) TestKeepsTheCopyUntilTheFileChanges() {
	path := s.write("t.csv", "a\n1\n", t0)
	c1 := s.open(path)
	c2 := s.open(path)
	require.Equal(s.T(), 1, s.reads)
	require.NoError(s.T(), c1.Close())
	require.NoError(s.T(), c2.Close())
	require.Len(s.T(), s.timers, 1)

	// The same size, a newer time: read again.
	s.write("t.csv", "a\n2\n", t0.Add(time.Second))
	c3 := s.open(path)
	require.Equal(s.T(), 2, s.reads)
	res, err := c3.Query(s.ctx, "SELECT a FROM t", 1)
	require.NoError(s.T(), err)
	require.Equal(s.T(), int64(2), res.Rows[0][0])
	require.NoError(s.T(), c3.Close())
	require.Equal(s.T(), int64(4), s.csv.held)

	// The replaced copy's timer finds it gone.
	s.timers[0]()
	require.Len(s.T(), s.csv.entries, 1)
}

func (s *CSVSuite) TestAChangedFileKeepsItsReadersOnTheOldCopy() {
	path := s.write("t.csv", "a\n1\n", t0)
	old := s.open(path)
	s.write("t.csv", "a\n1\n2\n", t0.Add(time.Second))
	fresh := s.open(path)
	require.Equal(s.T(), int64(1), s.count(old, "t"))
	require.Equal(s.T(), int64(2), s.count(fresh, "t"))
	require.Equal(s.T(), int64(4+6), s.csv.held)
	require.NoError(s.T(), old.Close())
	require.Equal(s.T(), int64(6), s.csv.held)
	require.NoError(s.T(), fresh.Close())
}

func (s *CSVSuite) TestAFileChangedWhileReadIsReadAgainNextTime() {
	path := s.write("t.csv", "a\n1\n", t0)
	open := s.csv.open
	s.csv.open = func(name string) (io.ReadCloser, error) {
		if s.reads == 0 {
			// The agent writes as the panel reads.
			s.write("t.csv", "a\n1\n2\n", t0.Add(time.Second))
		}
		return open(name)
	}
	c := s.open(path)
	require.NoError(s.T(), c.Close())
	c = s.open(path)
	require.Equal(s.T(), 2, s.reads)
	require.Equal(s.T(), int64(2), s.count(c, "t"))
	require.NoError(s.T(), c.Close())
}

func (s *CSVSuite) TestDropsAnIdleCopy() {
	path := s.write("t.csv", "a\n1\n", t0)
	require.NoError(s.T(), s.open(path).Close())
	s.timers[0]()
	require.Empty(s.T(), s.csv.entries)
	require.Zero(s.T(), s.csv.held)
	require.NoError(s.T(), s.open(path).Close())
	require.Equal(s.T(), 2, s.reads)
}

func (s *CSVSuite) TestKeepsACopyTakenUpAsItsTimerFires() {
	path := s.write("t.csv", "a\n1\n", t0)
	require.NoError(s.T(), s.open(path).Close())
	c := s.open(path)
	s.timers[0]()
	require.Len(s.T(), s.csv.entries, 1)
	require.Equal(s.T(), int64(1), s.count(c, "t"))
	require.NoError(s.T(), c.Close())
	require.Equal(s.T(), 1, s.reads)
}

func (s *CSVSuite) TestDropsTheCopyReadLongestAgoPastTheCap() {
	a := s.write("a.csv", "a\n1\n", t0)
	b := s.write("b.csv", "b\n1\n", t0)
	c := s.write("c.csv", "c\n1\n", t0)
	s.csv.maxBytes = 8
	require.NoError(s.T(), s.open(a).Close())
	require.NoError(s.T(), s.open(b).Close())
	// a was asked for again, so b is the one read longest ago.
	require.NoError(s.T(), s.open(a).Close())
	require.NoError(s.T(), s.open(c).Close())
	require.ElementsMatch(s.T(), []string{a, c}, keys(s.csv.entries))
	require.Equal(s.T(), int64(8), s.csv.held)

	// Copies in use stay, over the cap if need be.
	inUse := []Conn{s.open(a), s.open(c)}
	d := s.write("d.csv", "d\n1\n", t0)
	cd := s.open(d)
	require.ElementsMatch(s.T(), []string{a, c, d}, keys(s.csv.entries))
	require.Equal(s.T(), int64(12), s.csv.held)
	for _, conn := range append(inUse, cd) {
		require.NoError(s.T(), conn.Close())
	}
}

func keys(m map[string]*csvCopy) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func (s *CSVSuite) TestWaitsForARead() {
	path := s.write("t.csv", "a\n1\n", t0)
	open := s.csv.open
	reading := make(chan struct{})
	proceed := make(chan struct{})
	s.csv.open = func(name string) (io.ReadCloser, error) {
		close(reading)
		<-proceed
		return open(name)
	}
	var wg sync.WaitGroup
	var first Conn
	var firstErr error
	wg.Go(func() { first, firstErr = s.csv.Open(s.ctx, Target{Path: path}) })
	<-reading

	// A request given up while it waits leaves the read to the others.
	gone, cancel := context.WithCancel(s.ctx)
	cancel()
	_, err := s.csv.Open(gone, Target{Path: path})
	require.ErrorIs(s.T(), err, context.Canceled)

	var second Conn
	var secondErr error
	wg.Go(func() { second, secondErr = s.csv.Open(s.ctx, Target{Path: path}) })
	close(proceed)
	wg.Wait()
	require.NoError(s.T(), firstErr)
	require.NoError(s.T(), secondErr)
	require.Equal(s.T(), int64(1), s.count(second, "t"))
	require.NoError(s.T(), first.Close())
	require.NoError(s.T(), second.Close())
	require.Len(s.T(), s.timers, 1)
}

func (s *CSVSuite) TestACancelledRequestOnAReadyCopy() {
	path := s.write("t.csv", "a\n1\n", t0)
	require.NoError(s.T(), s.open(path).Close())
	gone, cancel := context.WithCancel(s.ctx)
	cancel()
	_, err := s.csv.Open(gone, Target{Path: path})
	require.ErrorIs(s.T(), err, context.Canceled)
	require.Len(s.T(), s.csv.entries, 1)
	require.Equal(s.T(), 0, s.csv.entries[path].users)
}

func (s *CSVSuite) TestFillFailures() {
	cases := []struct {
		name   string
		expect func(m sqlmock.Sqlmock)
	}{
		{"begin", func(m sqlmock.Sqlmock) { m.ExpectBegin().WillReturnError(errBoom) }},
		{"create", func(m sqlmock.Sqlmock) {
			m.ExpectBegin()
			m.ExpectExec("CREATE TABLE").WillReturnError(errBoom)
			m.ExpectRollback()
		}},
		{"prepare", func(m sqlmock.Sqlmock) {
			m.ExpectBegin()
			m.ExpectExec("CREATE TABLE").WillReturnResult(sqlmock.NewResult(0, 0))
			m.ExpectPrepare("INSERT INTO").WillReturnError(errBoom)
			m.ExpectRollback()
		}},
		{"insert", func(m sqlmock.Sqlmock) {
			m.ExpectBegin()
			m.ExpectExec("CREATE TABLE").WillReturnResult(sqlmock.NewResult(0, 0))
			m.ExpectPrepare("INSERT INTO").ExpectExec().WillReturnError(errBoom)
			m.ExpectRollback()
		}},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
			require.NoError(s.T(), err)
			defer func() { _ = db.Close() }()
			conn, err := db.Conn(s.ctx)
			require.NoError(s.T(), err)
			defer func() { _ = conn.Close() }()
			tc.expect(mock)
			require.ErrorIs(s.T(), fill(s.ctx, conn, "t", []string{"a"}, [][]string{{"1"}}), errBoom)
			require.NoError(s.T(), mock.ExpectationsWereMet())
		})
	}
}

func (s *CSVSuite) TestFilesOpensByKind() {
	files := Files{SQLite: NewSQLite(), CSV: s.csv}
	c, err := files.Open(s.ctx, Target{Path: s.write("t.tsv", "a\tb\n1\t2\n", t0)})
	require.NoError(s.T(), err)
	require.Equal(s.T(), int64(1), s.count(c, "t"))
	require.NoError(s.T(), c.Close())

	_, err = files.Open(s.ctx, Target{Path: s.write("t.db", "a,b\n", t0)})
	require.ErrorIs(s.T(), err, ErrNotDatabase)

	require.Equal(s.T(), Files{SQLite: NewSQLite(), CSV: NewFiles().CSV}.SQLite, NewFiles().SQLite)
}

func (s *CSVSuite) TestIsCSV() {
	for path, want := range map[string]bool{"a.csv": true, "b/C.TSV": true, "a.db": false, "csv": false, "a.csv.gz": false} {
		require.Equal(s.T(), want, IsCSV(path), path)
	}
}

func (s *CSVSuite) TestRealTimers() {
	c := NewCSV()
	c.idle = time.Millisecond
	path := s.write("t.csv", "a\n1\n", t0)
	conn, err := c.Open(s.ctx, Target{Path: path})
	require.NoError(s.T(), err)
	require.NoError(s.T(), conn.Close())
	require.Eventually(s.T(), func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return len(c.entries) == 0
	}, time.Second, time.Millisecond)
}
