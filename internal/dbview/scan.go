package dbview

import (
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/hex"
	"fmt"
	"io"
	"math"
	"strconv"
	"time"
	"unicode/utf8"
)

// maxSafeInt is the largest integer a JavaScript number holds exactly.
const maxSafeInt = 1<<53 - 1

// querier runs statements: a *sql.DB, *sql.Conn or *sql.Tx.
type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// rowSource is the part of *sql.Rows a result is read from.
type rowSource interface {
	ColumnTypes() ([]*sql.ColumnType, error)
	Next() bool
	Scan(dest ...any) error
	Err() error
}

// runQuery runs query and reads up to limit rows of its result.
func runQuery(ctx context.Context, q querier, now func() time.Time, limit int, query string, args ...any) (*Result, error) {
	start := now()
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	res, err := readRows(rows, limit)
	if err != nil {
		return nil, err
	}
	res.ElapsedMS = now().Sub(start).Milliseconds()
	return res, nil
}

// readRows reads rows' columns and up to limit rows, noting whether more
// were left.
func readRows(rows rowSource, limit int) (*Result, error) {
	cols, err := resultColumns(rows)
	if err != nil {
		return nil, err
	}
	res := &Result{Columns: cols, Rows: [][]any{}}
	for rows.Next() {
		if len(res.Rows) == limit {
			res.More = true
			break
		}
		vals, err := scanRow(rows, len(cols))
		if err != nil {
			return nil, err
		}
		for i, v := range vals {
			vals[i] = jsonValue(v)
		}
		res.Rows = append(res.Rows, vals)
	}
	return res, rows.Err()
}

func resultColumns(rows rowSource) ([]Column, error) {
	types, err := rows.ColumnTypes()
	if err != nil {
		return nil, err
	}
	cols := make([]Column, len(types))
	for i, t := range types {
		cols[i] = Column{Name: t.Name(), Type: t.DatabaseTypeName()}
	}
	return cols, nil
}

func scanRow(rows rowSource, n int) ([]any, error) {
	vals := make([]any, n)
	ptrs := make([]any, n)
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	if err := rows.Scan(ptrs...); err != nil {
		return nil, err
	}
	return vals, nil
}

// jsonValue is v as the app gets it: integers a JavaScript number can't
// hold exactly become strings, blobs a BlobValue, long texts a TextValue.
func jsonValue(v any) any {
	switch v := v.(type) {
	case nil:
		return nil
	case int64:
		if v > maxSafeInt || v < -maxSafeInt {
			return strconv.FormatInt(v, 10)
		}
		return v
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return strconv.FormatFloat(v, 'g', -1, 64)
		}
		return v
	case string:
		if len(v) > maxText {
			return TextValue{Text: cutText(v, maxText), Size: len(v)}
		}
		return v
	case []byte:
		return BlobValue{Size: len(v), Hex: hex.EncodeToString(v[:min(len(v), blobPreview)])}
	default:
		return textValue(v)
	}
}

// cutText is s cut to at most n bytes, not splitting a character.
func cutText(s string, n int) string {
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// textValue is v as text in an export: blobs as hex, times as RFC 3339.
func textValue(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case []byte:
		return hex.EncodeToString(v)
	case time.Time:
		return v.Format(time.RFC3339Nano)
	case string:
		return v
	default:
		return fmt.Sprint(v)
	}
}

// writeCSV runs query and writes its columns and every row to w as CSV.
func writeCSV(ctx context.Context, q querier, w io.Writer, query string, args ...any) error {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	return writeRows(rows, w)
}

// writeRows writes rows' columns and every row to w as CSV.
func writeRows(rows rowSource, w io.Writer) error {
	cols, err := resultColumns(rows)
	if err != nil {
		return err
	}
	out := csv.NewWriter(w)
	record := make([]string, len(cols))
	for i, c := range cols {
		record[i] = c.Name
	}
	if err := out.Write(record); err != nil {
		return err
	}
	for rows.Next() {
		vals, err := scanRow(rows, len(cols))
		if err != nil {
			return err
		}
		for i, v := range vals {
			record[i] = textValue(v)
		}
		if err := out.Write(record); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	out.Flush()
	return out.Error()
}
