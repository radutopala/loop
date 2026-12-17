package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/radutopala/loop/internal/db"
	"github.com/radutopala/loop/internal/dbview"
)

// MockDBEngine opens MockDBConn databases.
type MockDBEngine struct{ mock.Mock }

func (m *MockDBEngine) Open(ctx context.Context, t dbview.Target) (dbview.Conn, error) {
	args := m.Called(ctx, t)
	return args.Get(0).(dbview.Conn), args.Error(1)
}

// MockDBConn is an open database whose answers the test sets.
type MockDBConn struct{ mock.Mock }

func (m *MockDBConn) Schema(ctx context.Context) (*dbview.Schema, error) {
	args := m.Called(ctx)
	return args.Get(0).(*dbview.Schema), args.Error(1)
}

func (m *MockDBConn) Rows(ctx context.Context, q dbview.TableQuery) (*dbview.Page, error) {
	args := m.Called(ctx, q)
	return args.Get(0).(*dbview.Page), args.Error(1)
}

func (m *MockDBConn) Query(ctx context.Context, statement string, limit int) (*dbview.Result, error) {
	args := m.Called(ctx, statement, limit)
	return args.Get(0).(*dbview.Result), args.Error(1)
}

func (m *MockDBConn) Export(ctx context.Context, q dbview.ExportQuery, w io.Writer) error {
	return m.Called(ctx, q, w).Error(0)
}

func (m *MockDBConn) Close() error { return m.Called().Error(0) }

// dbChannel makes channel ch-1 whose folder holds app.db, a small database.
func (s *ServerSuite) dbChannel() string {
	dir := s.realTempDir()
	conn, err := sql.Open("sqlite", filepath.Join(dir, "app.db"))
	require.NoError(s.T(), err)
	_, err = conn.Exec(`CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT);
		INSERT INTO notes (body) VALUES ('one'), ('two'), ('three');`)
	require.NoError(s.T(), err)
	require.NoError(s.T(), conn.Close())
	s.store.On("GetChannel", mock.Anything, "ch-1").Return(&db.Channel{ChannelID: "ch-1", DirPath: dir}, nil)
	return dir
}

// dbRequest sends a request through the server's own routes.
func (s *ServerSuite) dbRequest(method, target, body string) *httptest.ResponseRecorder {
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	rec := httptest.NewRecorder()
	s.srv.buildMux().ServeHTTP(rec, httptest.NewRequest(method, target, reader))
	return rec
}

func (s *ServerSuite) TestDBSchema() {
	s.dbChannel()
	rec := s.dbRequest("GET", "/api/channels/ch-1/db/schema?path=app.db", "")
	require.Equal(s.T(), http.StatusOK, rec.Code, rec.Body.String())
	var schema dbview.Schema
	require.NoError(s.T(), json.Unmarshal(rec.Body.Bytes(), &schema))
	require.Len(s.T(), schema.Objects, 1)
	require.Equal(s.T(), "notes", schema.Objects[0].Name)
	require.Len(s.T(), schema.Objects[0].Columns, 2)
}

func (s *ServerSuite) TestDBRows() {
	s.dbChannel()
	rec := s.dbRequest("GET", "/api/channels/ch-1/db/rows?path=app.db&table=notes&order=body&dir=desc&where="+
		"id+%3E+1&offset=1&limit=5", "")
	require.Equal(s.T(), http.StatusOK, rec.Code, rec.Body.String())
	// The time taken is the real clock's (dbview's tests pin it): present, but
	// not compared, or a slow runner fails the test.
	var page map[string]any
	require.NoError(s.T(), json.Unmarshal(rec.Body.Bytes(), &page))
	require.Contains(s.T(), page, "elapsed_ms")
	delete(page, "elapsed_ms")
	rest, err := json.Marshal(page)
	require.NoError(s.T(), err)
	require.JSONEq(s.T(), `{"columns":[{"name":"id","type":"INTEGER"},{"name":"body","type":"TEXT"}],
		"rows":[[3,"three"]],"more":false,"total":2}`, string(rest))
}

func (s *ServerSuite) TestDBRowsDefaults() {
	s.dbChannel()
	rec := s.dbRequest("GET", "/api/channels/ch-1/db/rows?path=app.db&table=notes", "")
	require.Equal(s.T(), http.StatusOK, rec.Code, rec.Body.String())
	var page dbview.Page
	require.NoError(s.T(), json.Unmarshal(rec.Body.Bytes(), &page))
	require.EqualValues(s.T(), 3, page.Total)
	require.Len(s.T(), page.Rows, 3)
}

func (s *ServerSuite) TestDBQuery() {
	s.dbChannel()
	rec := s.dbRequest("POST", "/api/channels/ch-1/db/query?path=app.db", `{"sql":"SELECT count(*) AS n FROM notes","limit":10}`)
	require.Equal(s.T(), http.StatusOK, rec.Code, rec.Body.String())
	require.Contains(s.T(), rec.Body.String(), `"rows":[[3]]`)
}

func (s *ServerSuite) TestDBExport() {
	s.dbChannel()
	rec := s.dbRequest("POST", "/api/channels/ch-1/db/export?path=app.db", `{"table":"notes","order":"id","desc":true,"where":"id < 3"}`)
	require.Equal(s.T(), http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(s.T(), "text/csv; charset=utf-8", rec.Header().Get("Content-Type"))
	require.Equal(s.T(), "id,body\n2,two\n1,one\n", rec.Body.String())

	rec = s.dbRequest("POST", "/api/channels/ch-1/db/export?path=app.db", `{"sql":"SELECT body FROM notes WHERE id = 1"}`)
	require.Equal(s.T(), http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(s.T(), "body\none\n", rec.Body.String())
}

func (s *ServerSuite) TestDBRefused() {
	dir := s.dbChannel()
	require.NoError(s.T(), os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("plain text, not a database"), 0o644))
	// A link inside the folder to one outside it.
	require.NoError(s.T(), os.Symlink(s.realTempDir(), filepath.Join(dir, "out")))
	cases := []struct {
		name   string
		method string
		target string
		body   string
		code   int
		msg    string
	}{
		{"missing file", "GET", "/api/channels/ch-1/db/schema?path=nope.db", "", http.StatusNotFound, "database not found"},
		{"not a database", "GET", "/api/channels/ch-1/db/schema?path=notes.txt", "", http.StatusUnprocessableEntity, "not a SQLite database"},
		{"outside the folder", "GET", "/api/channels/ch-1/db/schema?path=../app.db", "", http.StatusBadRequest, "must lie in the channel's folder"},
		{"absolute path", "GET", "/api/channels/ch-1/db/schema?path=/etc/app.db", "", http.StatusBadRequest, "must lie in the channel's folder"},
		{"no path", "GET", "/api/channels/ch-1/db/schema", "", http.StatusBadRequest, "must lie in the channel's folder"},
		{"through a symlink out", "GET", "/api/channels/ch-1/db/schema?path=out/app.db", "", http.StatusBadRequest, "path traversal"},
		{"no such root", "GET", "/api/channels/ch-1/db/schema?path=app.db&root=3", "", http.StatusBadRequest, "invalid root index"},
		{"unknown table", "GET", "/api/channels/ch-1/db/rows?path=app.db&table=nope", "", http.StatusBadRequest, "no such table: nope"},
		{"bad limit", "GET", "/api/channels/ch-1/db/rows?path=app.db&table=notes&limit=0", "", http.StatusBadRequest, "invalid limit"},
		{"bad offset", "GET", "/api/channels/ch-1/db/rows?path=app.db&table=notes&offset=x", "", http.StatusBadRequest, "invalid offset"},
		{"negative offset", "GET", "/api/channels/ch-1/db/rows?path=app.db&table=notes&offset=-1", "", http.StatusBadRequest, "invalid offset"},
		{"write", "POST", "/api/channels/ch-1/db/query?path=app.db", `{"sql":"DELETE FROM notes"}`, http.StatusBadRequest, "only reads"},
		{"bad query body", "POST", "/api/channels/ch-1/db/query?path=app.db", `{`, http.StatusBadRequest, "invalid request body"},
		{"export of a write", "POST", "/api/channels/ch-1/db/export?path=app.db", `{"sql":"DELETE FROM notes"}`, http.StatusBadRequest, "only reads"},
		{"bad export body", "POST", "/api/channels/ch-1/db/export?path=app.db", `[`, http.StatusBadRequest, "invalid request body"},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			rec := s.dbRequest(tc.method, tc.target, tc.body)
			require.Equal(s.T(), tc.code, rec.Code, rec.Body.String())
			require.Contains(s.T(), rec.Body.String(), tc.msg)
		})
	}
	rec := s.dbRequest("GET", "/api/channels/ch-1/db/rows?path=app.db&table=notes", "")
	require.Contains(s.T(), rec.Body.String(), `"total":3`)
}

func (s *ServerSuite) TestDBStoreNotConfigured() {
	srv := nilServer()
	rec := httptest.NewRecorder()
	srv.buildMux().ServeHTTP(rec, httptest.NewRequest("GET", "/api/channels/ch-1/db/schema?path=app.db", nil))
	require.Equal(s.T(), http.StatusNotImplemented, rec.Code)
}

// mockDatabase makes ch-1's app.db open as a MockDBConn.
func (s *ServerSuite) mockDatabase() *MockDBConn {
	dir := s.dbChannel()
	conn := new(MockDBConn)
	engine := new(MockDBEngine)
	engine.On("Open", mock.Anything, dbview.Target{Path: filepath.Join(dir, "app.db")}).Return(conn, nil)
	conn.On("Close").Return(nil)
	s.srv.databases = engine
	return conn
}

func (s *ServerSuite) TestDBTimedOut() {
	conn := s.mockDatabase()
	s.srv.dbTimeoutOverride = 10 * time.Millisecond
	conn.On("Schema", mock.Anything).Run(func(args mock.Arguments) {
		<-args.Get(0).(context.Context).Done()
	}).Return((*dbview.Schema)(nil), errors.New("interrupted"))
	rec := s.dbRequest("GET", "/api/channels/ch-1/db/schema?path=app.db", "")
	require.Equal(s.T(), http.StatusBadRequest, rec.Code)
	require.Equal(s.T(), "stopped after 10ms\n", rec.Body.String())
	conn.AssertCalled(s.T(), "Close")
}

func (s *ServerSuite) TestDBExportCutShort() {
	conn := s.mockDatabase()
	conn.On("Export", mock.Anything, dbview.ExportQuery{Table: "notes"}, mock.Anything).Run(func(args mock.Arguments) {
		_, _ = args.Get(2).(io.Writer).Write([]byte("id,body\n1,one\n"))
	}).Return(errors.New("disk I/O error"))
	rec := s.dbRequest("POST", "/api/channels/ch-1/db/export?path=app.db", `{"table":"notes"}`)
	require.Equal(s.T(), http.StatusOK, rec.Code)
	require.Equal(s.T(), "id,body\n1,one\n", rec.Body.String())
}
