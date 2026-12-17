package dbview

import (
	"context"
	"database/sql"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

type ScanSuite struct {
	suite.Suite
	ctx context.Context
}

func TestScanSuite(t *testing.T) {
	suite.Run(t, new(ScanSuite))
}

func (s *ScanSuite) SetupTest() {
	s.ctx = context.Background()
}

// fakeRows is a result that fails where told to.
type fakeRows struct {
	types    []*sql.ColumnType
	typesErr error
	rows     int
	value    any
	scanErr  error
	err      error
}

func (f *fakeRows) ColumnTypes() ([]*sql.ColumnType, error) { return f.types, f.typesErr }

func (f *fakeRows) Next() bool {
	f.rows--
	return f.rows >= 0
}

func (f *fakeRows) Scan(dest ...any) error {
	if f.scanErr != nil {
		return f.scanErr
	}
	for _, d := range dest {
		*d.(*any) = f.value
	}
	return nil
}

func (f *fakeRows) Err() error { return f.err }

// failingWriter fails every write.
type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errBoom }

// columnTypes is a real column list, one column named name.
func (s *ScanSuite) columnTypes(name string) []*sql.ColumnType {
	db, mock, err := sqlmock.New()
	require.NoError(s.T(), err)
	s.T().Cleanup(func() { _ = db.Close() })
	mock.ExpectQuery("SELECT").WillReturnRows(sqlmock.NewRows([]string{name}))
	rows, err := db.Query("SELECT")
	require.NoError(s.T(), err)
	types, err := rows.ColumnTypes()
	require.NoError(s.T(), err)
	require.NoError(s.T(), rows.Close())
	return types
}

func (s *ScanSuite) TestReadRowsFailures() {
	_, err := readRows(&fakeRows{typesErr: errBoom}, 10)
	require.ErrorIs(s.T(), err, errBoom)

	_, err = readRows(&fakeRows{types: s.columnTypes("a"), rows: 1, scanErr: errBoom}, 10)
	require.ErrorIs(s.T(), err, errBoom)
}

func (s *ScanSuite) TestRunQueryRowError() {
	db, mock, err := sqlmock.New()
	require.NoError(s.T(), err)
	defer func() { _ = db.Close() }()
	mock.ExpectQuery("SELECT").WillReturnRows(sqlmock.NewRows([]string{"a"}).AddRow(1).RowError(0, errBoom))
	_, err = runQuery(s.ctx, db, time.Now, 10, "SELECT")
	require.ErrorIs(s.T(), err, errBoom)
}

func (s *ScanSuite) TestRunQueryElapsed() {
	db, mock, err := sqlmock.New()
	require.NoError(s.T(), err)
	defer func() { _ = db.Close() }()
	mock.ExpectQuery("SELECT").WillReturnRows(sqlmock.NewRows([]string{"a"}).AddRow(1))
	at := time.Unix(0, 0)
	now := func() time.Time {
		at = at.Add(1500 * time.Millisecond)
		return at
	}
	res, err := runQuery(s.ctx, db, now, 10, "SELECT")
	require.NoError(s.T(), err)
	require.EqualValues(s.T(), 1500, res.ElapsedMS)
	require.Equal(s.T(), [][]any{{int64(1)}}, res.Rows)
}

func (s *ScanSuite) TestWriteRowsFailures() {
	long := strings.Repeat("x", 8192)
	cases := []struct {
		name string
		rows *fakeRows
	}{
		{"columns", &fakeRows{typesErr: errBoom}},
		{"header", &fakeRows{types: s.columnTypes(long)}},
		{"row", &fakeRows{types: s.columnTypes("a"), rows: 1, value: long}},
		{"scan", &fakeRows{types: s.columnTypes("a"), rows: 1, scanErr: errBoom}},
		{"rows", &fakeRows{types: s.columnTypes("a"), err: errBoom}},
		{"flush", &fakeRows{types: s.columnTypes("a")}},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			require.ErrorIs(s.T(), writeRows(tc.rows, failingWriter{}), errBoom)
		})
	}
}

func (s *ScanSuite) TestJSONValue() {
	long := strings.Repeat("é", maxText) // two bytes each
	when := time.Date(2026, 12, 17, 10, 30, 0, 5, time.UTC)
	cases := []struct {
		name string
		in   any
		want any
	}{
		{"null", nil, nil},
		{"small int", int64(42), int64(42)},
		{"largest safe int", int64(maxSafeInt), int64(maxSafeInt)},
		{"int past 2^53", int64(maxSafeInt + 1), "9007199254740992"},
		{"int below -2^53", int64(-maxSafeInt - 1), "-9007199254740992"},
		{"float", 1.5, 1.5},
		{"NaN", math.NaN(), "NaN"},
		{"negative infinity", math.Inf(-1), "-Inf"},
		{"text", "hi", "hi"},
		{"long text", long, TextValue{Text: long[:maxText], Size: len(long)}},
		{"blob", []byte{0xde, 0xad}, BlobValue{Size: 2, Hex: "dead"}},
		{"long blob", make([]byte, 100), BlobValue{Size: 100, Hex: strings.Repeat("00", blobPreview)}},
		{"time", when, "2026-12-17T10:30:00.000000005Z"},
		{"bool", true, "true"},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			require.Equal(s.T(), tc.want, jsonValue(tc.in))
		})
	}
}

func (s *ScanSuite) TestCutText() {
	cases := []struct {
		in   string
		n    int
		want string
	}{
		{"abcdef", 3, "abc"},
		{"aéb", 2, "a"},
		{"aéb", 3, "aé"},
		{"é", 1, ""},
	}
	for _, tc := range cases {
		require.Equal(s.T(), tc.want, cutText(tc.in, tc.n), "%q %d", tc.in, tc.n)
	}
}

func (s *ScanSuite) TestTextValue() {
	cases := []struct {
		in   any
		want string
	}{
		{nil, ""},
		{[]byte{1, 255}, "01ff"},
		{time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), "2026-01-02T03:04:05Z"},
		{"x", "x"},
		{int64(7), "7"},
		{2.5, "2.5"},
	}
	for _, tc := range cases {
		require.Equal(s.T(), tc.want, textValue(tc.in))
	}
}

func (s *ScanSuite) TestInputError() {
	require.EqualError(s.T(), &InputError{Msg: "no such table: t"}, "no such table: t")
}
