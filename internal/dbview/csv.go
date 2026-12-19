package dbview

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	// csvIdle is how long a CSV's copy is kept once nothing reads it.
	csvIdle = 5 * time.Minute
	// csvMaxBytes caps the CSV held in memory, counted in file bytes.
	// A file over it doesn't open; reaching it drops the copy read longest ago.
	csvMaxBytes = 256 << 20
	// csvConns is how many requests can read one CSV's copy at once.
	csvConns = 4
	// sniffBytes is how much of the start of a file is looked at for its separator.
	sniffBytes = 64 << 10
)

// csvSeparators are the separators a .csv file may use, in the order a
// tie between them is settled.
var csvSeparators = []rune{',', ';', '\t', '|'}

var utf8BOM = []byte("\xef\xbb\xbf")

// IsCSV reports whether path names a CSV or TSV file.
func IsCSV(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".csv", ".tsv":
		return true
	}
	return false
}

// Files opens a database file by its kind: CSV and TSV files with CSV, any
// other with SQLite.
type Files struct {
	SQLite Engine
	CSV    Engine
}

// NewFiles returns the engine the Database panel opens files with.
func NewFiles() Files { return Files{SQLite: NewSQLite(), CSV: NewCSV()} }

func (f Files) Open(ctx context.Context, t Target) (Conn, error) {
	if IsCSV(t.Path) {
		return f.CSV.Open(ctx, t)
	}
	return f.SQLite.Open(ctx, t)
}

// CSV opens CSV and TSV files as a SQLite database held in memory: one
// table, named after the file, with a column per header field. A column whose
// values are all whole numbers is INTEGER, all numbers REAL, else TEXT; an
// empty field is NULL.
//
// The copy is kept for the next request on the file. Each request compares
// the file's size and modification time with the copy's, and reads the file
// again when either differs. The copy is stamped with the file as it was
// before the read, so one that changed while being read is read again on the
// next request. A copy is dropped after csvIdle unread, or, past csvMaxBytes,
// the one read longest ago; one still being read closes once the last request
// on it ends.
type CSV struct {
	driver   string
	idle     time.Duration
	maxBytes int64
	// open, guard and afterFunc are os.Open, allowOnlyReads and
	// time.AfterFunc; tests swap them.
	open      func(name string) (io.ReadCloser, error)
	guard     func(driverConn any) error
	afterFunc func(d time.Duration, f func()) (stop func() bool)
	// name starts its copies' in-memory database names. SQLite's memdb names
	// are shared by the whole process, so it is random, not the engine's
	// address, which a later engine can be given.
	name string

	mu      sync.Mutex
	entries map[string]*csvCopy
	held    int64
	seq     int
	tick    int64
}

// NewCSV returns the CSV engine with an empty cache.
func NewCSV() *CSV {
	return &CSV{
		driver:   "sqlite",
		idle:     csvIdle,
		maxBytes: csvMaxBytes,
		open:     func(name string) (io.ReadCloser, error) { return os.Open(name) },
		guard:    allowOnlyReads,
		afterFunc: func(d time.Duration, f func()) func() bool {
			return time.AfterFunc(d, f).Stop
		},
		name:    rand.Text(),
		entries: map[string]*csvCopy{},
	}
}

// csvStamp is what a file's copy is checked against: its size and
// modification time.
type csvStamp struct {
	size int64
	mod  time.Time
}

// csvCopy is a CSV file read into a SQLite database in memory.
type csvCopy struct {
	// id names its in-memory database.
	id    int
	path  string
	stamp csvStamp
	// ready closes once the file is read; err is then set if it couldn't be.
	ready chan struct{}
	err   error
	db    *sql.DB
	// hold keeps the in-memory database alive between requests.
	hold *sql.Conn
	// users counts the requests on the copy, including the one reading it.
	users int
	// used orders copies by when they were last asked for.
	used int64
	// dropped is set once the copy left the cache; it closes when unused.
	dropped  bool
	stopIdle func() bool
}

func (c *CSV) Open(ctx context.Context, t Target) (Conn, error) {
	info, err := os.Stat(t.Path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if info.Size() > c.maxBytes {
		return nil, &InputError{Msg: fmt.Sprintf("the file is %d MB; CSV files over %d MB don't open", info.Size()>>20, c.maxBytes>>20)}
	}
	cp, fresh := c.acquire(t.Path, csvStamp{size: info.Size(), mod: info.ModTime()})
	if fresh {
		// The read isn't the asker's alone: others may be waiting on it.
		readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), QueryTimeout)
		err := c.read(readCtx, cp)
		cancel()
		c.loaded(cp, err)
	}
	select {
	case <-cp.ready:
	case <-ctx.Done():
	}
	// Stopped waiting before the copy was ready: the request was cancelled.
	select {
	case <-cp.ready:
	default:
		c.release(cp)
		return nil, ctx.Err()
	}
	if cp.err != nil {
		c.release(cp)
		return nil, cp.err
	}
	conn, err := cp.db.Conn(ctx)
	if err != nil {
		c.release(cp)
		return nil, err
	}
	if err := conn.Raw(c.guard); err != nil {
		_ = conn.Close()
		c.release(cp)
		return nil, err
	}
	return &sqliteConn{conn: conn, now: time.Now, release: func() error {
		c.release(cp)
		return nil
	}}, nil
}

// acquire returns path's copy for stamp, counting the caller as its user.
// fresh is set when there was none, or only a stale one: the caller then
// reads the file into it.
func (c *CSV) acquire(path string, stamp csvStamp) (cp *csvCopy, fresh bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.tick++
	if cp := c.entries[path]; cp != nil {
		if cp.stamp.size == stamp.size && cp.stamp.mod.Equal(stamp.mod) {
			cp.users++
			cp.used = c.tick
			if cp.stopIdle != nil {
				cp.stopIdle()
				cp.stopIdle = nil
			}
			return cp, false
		}
		c.drop(cp)
	}
	c.seq++
	cp = &csvCopy{id: c.seq, path: path, stamp: stamp, ready: make(chan struct{}), users: 1, used: c.tick}
	c.entries[path] = cp
	return cp, true
}

// loaded records how reading cp went, and wakes the requests waiting on it.
func (c *CSV) loaded(cp *csvCopy, err error) {
	c.mu.Lock()
	if err != nil {
		cp.err = err
		c.drop(cp)
	} else {
		c.held += cp.stamp.size
		c.evict(cp)
	}
	c.mu.Unlock()
	close(cp.ready)
}

// evict drops the copies read longest ago, none in use and not keep, until
// the cache is back under its cap.
func (c *CSV) evict(keep *csvCopy) {
	for c.held > c.maxBytes {
		var oldest *csvCopy
		for _, cp := range c.entries {
			if cp != keep && cp.users == 0 && (oldest == nil || cp.used < oldest.used) {
				oldest = cp
			}
		}
		if oldest == nil {
			return
		}
		c.drop(oldest)
	}
}

// release ends a request on cp. An unused copy is dropped after the idle
// time, or at once if it already left the cache.
func (c *CSV) release(cp *csvCopy) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cp.users--
	if cp.users > 0 {
		return
	}
	if cp.dropped {
		c.close(cp)
		return
	}
	cp.stopIdle = c.afterFunc(c.idle, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		// A request may have taken it up as the timer fired.
		if cp.users == 0 && !cp.dropped {
			c.drop(cp)
		}
	})
}

// drop takes cp out of the cache, closing it unless a request is on it.
func (c *CSV) drop(cp *csvCopy) {
	if c.entries[cp.path] == cp {
		delete(c.entries, cp.path)
	}
	cp.dropped = true
	if cp.stopIdle != nil {
		cp.stopIdle()
		cp.stopIdle = nil
	}
	if cp.users == 0 {
		c.close(cp)
	}
}

func (c *CSV) close(cp *csvCopy) {
	if cp.db == nil {
		return
	}
	c.held -= cp.stamp.size
	_ = cp.hold.Close()
	_ = cp.db.Close()
	cp.db = nil
}

// read reads cp's file into a new in-memory database.
func (c *CSV) read(ctx context.Context, cp *csvCopy) error {
	f, err := c.open(cp.path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	name := tableName(cp.path)
	header, records, err := parseCSV(f, strings.EqualFold(filepath.Ext(cp.path), ".tsv"))
	if err != nil {
		return err
	}
	db, err := sql.Open(c.driver, fmt.Sprintf("file:/loop-csv-%s-%d?vfs=memdb", c.name, cp.id))
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(csvConns + 1)
	hold, err := db.Conn(ctx)
	if err == nil {
		err = fill(ctx, hold, name, header, records)
		if err != nil {
			_ = hold.Close()
		}
	}
	if err != nil {
		_ = db.Close()
		return err
	}
	cp.db, cp.hold = db, hold
	return nil
}

// parseCSV reads a CSV file's header and rows. The separator is a tab for a
// TSV file; for a CSV, whichever of csvSeparators its first line has most.
// Rows may be ragged: the header grows to the widest one.
func parseCSV(r io.Reader, tsv bool) ([]string, [][]string, error) {
	br := bufio.NewReaderSize(r, sniffBytes)
	if head, _ := br.Peek(len(utf8BOM)); bytes.Equal(head, utf8BOM) {
		_, _ = br.Discard(len(utf8BOM))
	}
	cr := csv.NewReader(br)
	cr.Comma = '\t'
	if !tsv {
		head, _ := br.Peek(sniffBytes)
		cr.Comma = sniffSeparator(head)
	}
	cr.FieldsPerRecord = -1
	cr.LazyQuotes = true
	header, err := cr.Read()
	if errors.Is(err, io.EOF) {
		return nil, nil, &InputError{Msg: "the file is empty"}
	}
	if err != nil {
		return nil, nil, err
	}
	var records [][]string
	width := len(header)
	for {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, nil, err
		}
		width = max(width, len(rec))
		records = append(records, rec)
	}
	return headerNames(header, width), records, nil
}

// sniffSeparator picks the separator the first line of head has most of,
// counting outside quotes; a comma if it has none.
func sniffSeparator(head []byte) rune {
	counts := map[rune]int{}
	quoted := false
	for _, b := range head {
		if b == '"' {
			quoted = !quoted
		}
		if b == '\n' && !quoted {
			break
		}
		if !quoted {
			counts[rune(b)]++
		}
	}
	best := csvSeparators[0]
	for _, sep := range csvSeparators[1:] {
		if counts[sep] > counts[best] {
			best = sep
		}
	}
	return best
}

// headerNames makes width column names from a header: a blank one becomes
// "column N", and a repeated one gets a "_2", "_3" suffix.
func headerNames(header []string, width int) []string {
	names := make([]string, width)
	seen := map[string]bool{}
	for i := range names {
		name := ""
		if i < len(header) {
			name = strings.TrimSpace(header[i])
		}
		if name == "" {
			name = fmt.Sprintf("column %d", i+1)
		}
		base := name
		for n := 2; seen[strings.ToLower(name)]; n++ {
			name = fmt.Sprintf("%s_%d", base, n)
		}
		seen[strings.ToLower(name)] = true
		names[i] = name
	}
	return names
}

// csvKind is the type a column's values fit: whole numbers, numbers, or text.
type csvKind int

const (
	kindInteger csvKind = iota
	kindReal
	kindText
)

var kindTypes = [...]string{"INTEGER", "REAL", "TEXT"}

// valueKind is the narrowest kind v fits. A number with a leading zero, as
// codes and postcodes have, is text, so its zeros aren't lost; so are
// Inf, NaN and hex numbers.
func valueKind(v string) csvKind {
	digits := strings.TrimLeft(v, "+-")
	if len(digits) > 1 && digits[0] == '0' && digits[1] >= '0' && digits[1] <= '9' {
		return kindText
	}
	if _, err := strconv.ParseInt(v, 10, 64); err == nil {
		return kindInteger
	}
	if _, err := strconv.ParseFloat(v, 64); err == nil && !strings.ContainsAny(strings.ToLower(v), "inx") {
		return kindReal
	}
	return kindText
}

// columnKinds is the kind of each column: the widest of its non-empty
// values' kinds. A column with no values is text.
func columnKinds(records [][]string, width int) []csvKind {
	kinds := make([]csvKind, width)
	filled := make([]bool, width)
	for _, rec := range records {
		for i, v := range rec {
			if v == "" || kinds[i] == kindText {
				continue
			}
			filled[i] = true
			kinds[i] = max(kinds[i], valueKind(v))
		}
	}
	for i, ok := range filled {
		if !ok {
			kinds[i] = kindText
		}
	}
	return kinds
}

// tableName names the table after the file, without its extension, as a
// plain identifier: letters, digits and "_", every other character an "_",
// and a "t_" before a leading digit. The console can then name it without
// quotes, and nothing of the file name reaches SQL but those characters.
func tableName(path string) string {
	var b strings.Builder
	for _, r := range strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)) {
		switch {
		case r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r):
			if b.Len() == 0 && unicode.IsDigit(r) {
				b.WriteString("t_")
			}
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	if b.Len() == 0 {
		return "data"
	}
	return b.String()
}

// fill creates the table and inserts the rows, in one transaction on conn.
func fill(ctx context.Context, conn *sql.Conn, table string, columns []string, records [][]string) error {
	kinds := columnKinds(records, len(columns))
	defs := make([]string, len(columns))
	marks := make([]string, len(columns))
	for i, name := range columns {
		defs[i] = quoteIdent(name) + " " + kindTypes[kinds[i]]
		marks[i] = "?"
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "CREATE TABLE "+quoteIdent(table)+" ("+strings.Join(defs, ", ")+")"); err != nil {
		return err
	}
	insert, err := tx.PrepareContext(ctx, "INSERT INTO "+quoteIdent(table)+" VALUES ("+strings.Join(marks, ", ")+")")
	if err != nil {
		return err
	}
	args := make([]any, len(columns))
	for _, rec := range records {
		for i := range args {
			args[i] = csvValue(rec, i, kinds[i])
		}
		if _, err := insert.ExecContext(ctx, args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// csvValue is field i of rec as its column's kind: NULL when it's empty or
// missing.
func csvValue(rec []string, i int, kind csvKind) any {
	if i >= len(rec) || rec[i] == "" {
		return nil
	}
	v := rec[i]
	switch kind {
	case kindInteger:
		n, _ := strconv.ParseInt(v, 10, 64)
		return n
	case kindReal:
		f, _ := strconv.ParseFloat(v, 64)
		return f
	}
	return v
}
