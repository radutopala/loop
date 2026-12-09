package api

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	stdiotest "testing/iotest"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	"github.com/radutopala/loop/internal/db"
	"github.com/radutopala/loop/internal/testutil"
)

type FileLinesSuite struct {
	suite.Suite
}

func TestFileLinesSuite(t *testing.T) {
	suite.Run(t, new(FileLinesSuite))
}

// numbered returns n lines "line 0\n" .. "line n-1\n".
func numbered(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	return b.String()
}

func (s *FileLinesSuite) TestBuildLineIndex() {
	cases := []struct {
		name    string
		in      string
		stride  int
		total   int
		offsets []int64
		binary  bool
	}{
		{"empty", "", 2, 0, []int64{0}, false},
		{"one line without newline", "abc", 2, 1, []int64{0}, false},
		{"newline-terminated", "a\nb\n", 2, 2, []int64{0, 4}, false},
		{"last line without newline", "a\nbb\nc", 2, 3, []int64{0, 5}, false},
		{"stride offsets", "a\nb\nc\nd\ne\n", 2, 5, []int64{0, 4, 8}, false},
		{"blank lines", "\n\n\n", 1, 3, []int64{0, 1, 2, 3}, false},
		{"binary", "a\x00b\n", 2, 1, []int64{0}, true},
		{"NUL past 512 bytes", strings.Repeat("a", 512) + "\x00", 2, 1, []int64{0}, false},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			// One byte per read also covers data arriving with io.EOF.
			idx, err := buildLineIndex(stdiotest.DataErrReader(stdiotest.OneByteReader(strings.NewReader(tc.in))), tc.stride)
			require.NoError(s.T(), err)
			require.Equal(s.T(), tc.total, idx.total)
			require.Equal(s.T(), tc.offsets, idx.offsets)
			require.Equal(s.T(), tc.binary, idx.binary)
			require.Equal(s.T(), int64(len(tc.in)), idx.size)
		})
	}
}

func (s *FileLinesSuite) TestBuildLineIndexReadError() {
	_, err := buildLineIndex(stdiotest.ErrReader(errors.New("boom")), 2)
	require.EqualError(s.T(), err, "boom")
}

// index builds text's index with the production stride.
func (s *FileLinesSuite) index(text string) *lineIndex {
	idx, err := buildLineIndex(strings.NewReader(text), lineIndexStride)
	require.NoError(s.T(), err)
	return idx
}

func (s *FileLinesSuite) TestReadLines() {
	text := numbered(lineIndexStride*2 + 10)
	lines := strings.SplitAfter(text, "\n")
	idx := s.index(text)
	cases := []struct {
		name     string
		start    int
		count    int
		maxBytes int
		end      int
	}{
		{"from the top", 0, 3, maxLinesBytes, 3},
		{"past a stride offset", lineIndexStride + 5, 4, maxLinesBytes, lineIndexStride + 9},
		{"across a stride", lineIndexStride - 2, 4, maxLinesBytes, lineIndexStride + 2},
		{"stops at the last line", idx.total - 2, 10, maxLinesBytes, idx.total},
		{"stops before the byte cap", 0, 100, len(lines[0]) + len(lines[1]) + 1, 2},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			got, err := readLines(strings.NewReader(text), idx, tc.start, tc.count, tc.maxBytes)
			require.NoError(s.T(), err)
			require.Equal(s.T(), tc.end, got.end)
			require.Equal(s.T(), strings.Join(lines[tc.start:tc.end], ""), string(got.text))
			require.False(s.T(), got.clipped)
		})
	}
}

func (s *FileLinesSuite) TestReadLinesLastLineWithoutNewline() {
	text := "a\nb"
	got, err := readLines(strings.NewReader(text), s.index(text), 1, 5, maxLinesBytes)
	require.NoError(s.T(), err)
	require.Equal(s.T(), lineChunk{text: []byte("b"), end: 2}, got)
}

func (s *FileLinesSuite) TestReadLinesLongLines() {
	// Lines longer than the 64 KiB read buffer, skipped and read.
	long := strings.Repeat("x", 200*1024)
	text := long + "\n" + long + "\n" + "é" + long
	idx := s.index(text)

	got, err := readLines(strings.NewReader(text), idx, 1, 1, maxLinesBytes)
	require.NoError(s.T(), err)
	require.Equal(s.T(), long+"\n", string(got.text))

	// A line over the cap is clipped, without splitting a character.
	got, err = readLines(strings.NewReader(text), idx, 2, 3, 1)
	require.NoError(s.T(), err)
	require.Equal(s.T(), lineChunk{text: []byte{}, end: 3, clipped: true}, got)
	got, err = readLines(strings.NewReader(text), idx, 2, 3, 3)
	require.NoError(s.T(), err)
	require.Equal(s.T(), lineChunk{text: []byte("éx"), end: 3, clipped: true}, got)
}

func (s *FileLinesSuite) TestReadLineEndsAtBufferBoundary() {
	// The last line fills the buffer exactly, so EOF comes with no bytes.
	br := bufio.NewReaderSize(strings.NewReader(strings.Repeat("y", 16)), 16)
	line, err := readLine(br, nil, 100)
	require.NoError(s.T(), err)
	require.Equal(s.T(), strings.Repeat("y", 16), string(line))
}

// seekFails is a ReadSeeker whose Seek fails.
type seekFails struct{ io.Reader }

func (seekFails) Seek(int64, int) (int64, error) { return 0, errors.New("no seek") }

func (s *FileLinesSuite) TestReadLinesErrors() {
	text := numbered(10)
	idx := s.index(text)

	_, err := readLines(seekFails{strings.NewReader(text)}, idx, 0, 1, maxLinesBytes)
	require.EqualError(s.T(), err, "no seek")

	// The file shrank after it was indexed: skipping or reading hits EOF.
	_, err = readLines(strings.NewReader("a\n"), idx, 5, 1, maxLinesBytes)
	require.ErrorIs(s.T(), err, io.EOF)
	_, err = readLines(strings.NewReader("a\n"), idx, 0, 5, maxLinesBytes)
	require.ErrorIs(s.T(), err, io.EOF)
}

// fakeInfo is the os.FileInfo the cache compares.
type fakeInfo struct {
	os.FileInfo
	size int64
	mod  time.Time
}

func (f fakeInfo) Size() int64        { return f.size }
func (f fakeInfo) ModTime() time.Time { return f.mod }

func (s *FileLinesSuite) TestLineIndexCache() {
	var c lineIndexCache
	t0 := time.Unix(100, 0)

	idx, err := c.get("a", fakeInfo{size: 4, mod: t0}, strings.NewReader("a\nb\n"), false)
	require.NoError(s.T(), err)
	require.Equal(s.T(), 2, idx.total)
	require.Equal(s.T(), t0, idx.modTime)

	// Same size and time: cached, the reader isn't touched.
	again, err := c.get("a", fakeInfo{size: 4, mod: t0}, stdiotest.ErrReader(errors.New("unread")), false)
	require.NoError(s.T(), err)
	require.Same(s.T(), idx, again)

	// A changed file is indexed again, in the same slot.
	changed, err := c.get("a", fakeInfo{size: 6, mod: t0.Add(time.Second)}, strings.NewReader("a\nb\nc\n"), false)
	require.NoError(s.T(), err)
	require.Equal(s.T(), 3, changed.total)
	require.Equal(s.T(), []string{"a"}, c.order)

	_, err = c.get("b", fakeInfo{}, stdiotest.ErrReader(errors.New("boom")), false)
	require.EqualError(s.T(), err, "boom")

	// The oldest file drops out past the cap.
	for i := range lineIndexCacheSize {
		_, err := c.get(fmt.Sprintf("f%d", i), fakeInfo{}, strings.NewReader(""), false)
		require.NoError(s.T(), err)
	}
	require.Len(s.T(), c.byKey, lineIndexCacheSize)
	require.NotContains(s.T(), c.byKey, "a")
}

func (s *FileLinesSuite) TestClipUTF8() {
	require.Equal(s.T(), "ab", string(clipUTF8([]byte("abc"), 2)))
	require.Equal(s.T(), "a", string(clipUTF8([]byte("aé"), 2)))
	require.Equal(s.T(), "", string(clipUTF8([]byte("€"), 2)))
}

// ── handleReadFileLines ──

// linesFile makes channel ch-1's big.log, returning its path.
func (s *ServerSuite) linesFile(content string) string {
	tmpDir := s.T().TempDir()
	path := filepath.Join(tmpDir, "big.log")
	require.NoError(s.T(), os.WriteFile(path, []byte(content), 0o644))
	require.NoError(s.T(), os.Mkdir(filepath.Join(tmpDir, "sub"), 0o755))
	s.store.On("GetChannel", mock.Anything, "ch-1").
		Return(&db.Channel{ChannelID: "ch-1", DirPath: tmpDir}, nil)
	return path
}

func (s *ServerSuite) readLinesResp(query string) fileLinesResponse {
	rec := s.testRequest("GET", "/api/channels/ch-1/file/lines?"+query, "")
	require.Equal(s.T(), http.StatusOK, rec.Code, rec.Body.String())
	var resp fileLinesResponse
	require.NoError(s.T(), json.Unmarshal(rec.Body.Bytes(), &resp))
	return resp
}

func (s *ServerSuite) TestReadFileLines() {
	text := numbered(5000)
	s.linesFile(text)
	lines := strings.SplitAfter(text, "\n")

	resp := s.readLinesResp("path=big.log&start=4095&count=3")
	require.Equal(s.T(), fileLinesResponse{
		Size: int64(len(text)), TotalLines: 5000, Start: 4095, End: 4098,
		Text: lines[4095] + lines[4096] + lines[4097],
	}, resp)

	// Defaults: from the top, defaultLinesCount lines.
	resp = s.readLinesResp("path=big.log")
	require.Equal(s.T(), 0, resp.Start)
	require.Equal(s.T(), defaultLinesCount, resp.End)

	// A start past the end reads nothing from the end.
	resp = s.readLinesResp("path=big.log&start=99999")
	require.Equal(s.T(), fileLinesResponse{Size: int64(len(text)), TotalLines: 5000, Start: 5000, End: 5000}, resp)
}

func (s *ServerSuite) TestReadFileLinesClipped() {
	s.linesFile(strings.Repeat("z", maxLinesBytes+10) + "\nshort\n")
	resp := s.readLinesResp("path=big.log&count=2")
	require.True(s.T(), resp.Clipped)
	require.Equal(s.T(), 1, resp.End)
	require.Len(s.T(), resp.Text, maxLinesBytes)
}

func (s *ServerSuite) TestReadFileLinesBinary() {
	s.linesFile("PK\x00\x01\n")
	resp := s.readLinesResp("path=big.log")
	require.Equal(s.T(), fileLinesResponse{Size: 5, TotalLines: 1, Binary: true}, resp)
}

func (s *ServerSuite) TestReadFileLinesBadRequests() {
	s.linesFile("a\n")
	cases := []struct {
		query string
		want  string
	}{
		{"path=../etc/passwd", ""},
		{"path=big.log&start=x", "invalid start or count"},
		{"path=big.log&start=-1", "invalid start or count"},
		{"path=big.log&count=0", "invalid start or count"},
		{fmt.Sprintf("path=big.log&count=%d", maxLinesCount+1), "invalid start or count"},
		{"path=sub", "directory"},
	}
	for _, tc := range cases {
		s.Run(tc.query, func() {
			rec := s.testRequest("GET", "/api/channels/ch-1/file/lines?"+tc.query, "")
			require.Equal(s.T(), http.StatusBadRequest, rec.Code)
			require.Contains(s.T(), rec.Body.String(), tc.want)
		})
	}

	rec := s.testRequest("GET", "/api/channels/ch-1/file/lines?path=gone.log", "")
	require.Equal(s.T(), http.StatusNotFound, rec.Code)
}

func (s *ServerSuite) TestReadFileLinesNotConfigured() {
	srv := nilServer()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/channels/{id}/file/lines", srv.handleReadFileLines)
	req, _ := http.NewRequest("GET", "/api/channels/ch-1/file/lines?path=a", nil)
	w := newRecorder()
	mux.ServeHTTP(w, req)
	require.Equal(s.T(), http.StatusNotImplemented, w.Code)
}

func (s *ServerSuite) TestReadFileLinesChannelNotFound() {
	s.store.On("GetChannel", mock.Anything, "missing").Return((*db.Channel)(nil), nil)
	rec := s.testRequest("GET", "/api/channels/missing/file/lines?path=a", "")
	require.Equal(s.T(), http.StatusBadRequest, rec.Code)
}

func (s *ServerSuite) TestReadFileLinesStatError() {
	s.linesFile("a\n")
	s.sys.Override("Stat", mock.Anything).Return(nil, fmt.Errorf("injected stat error"))
	s.srv.sys = &realOpenSys{s.sys}
	rec := s.testRequest("GET", "/api/channels/ch-1/file/lines?path=big.log", "")
	require.Equal(s.T(), http.StatusInternalServerError, rec.Code)
}

// openWithSys validates and stats against the real OS and opens through
// open.
type openWithSys struct {
	*testutil.MockSystem
	open func(string) (*os.File, error)
}

func (o openWithSys) Stat(name string) (os.FileInfo, error)    { return os.Stat(name) }
func (o openWithSys) EvalSymlinks(path string) (string, error) { return filepath.EvalSymlinks(path) }
func (o openWithSys) Open(name string) (*os.File, error)       { return o.open(name) }

func (s *ServerSuite) TestReadFileLinesReadErrors() {
	cases := []struct {
		name string
		open func(string) (*os.File, error)
	}{
		{"open fails", func(string) (*os.File, error) { return nil, errors.New("injected open error") }},
		// Reading a directory fails, so indexing does: the file's own.
		{"index fails", func(name string) (*os.File, error) { return os.Open(filepath.Dir(name)) }},
		// A pipe reads for the index but can't seek to read lines.
		{"read fails", func(string) (*os.File, error) {
			r, w, err := os.Pipe()
			require.NoError(s.T(), err)
			_, err = w.WriteString("a\n")
			require.NoError(s.T(), err)
			require.NoError(s.T(), w.Close())
			return r, nil
		}},
	}
	s.linesFile("a\n")
	for _, tc := range cases {
		s.Run(tc.name, func() {
			s.srv.lineIndexes = lineIndexCache{}
			s.srv.sys = openWithSys{s.sys, tc.open}
			rec := s.testRequest("GET", "/api/channels/ch-1/file/lines?path=big.log", "")
			require.Equal(s.T(), http.StatusInternalServerError, rec.Code)
			require.Contains(s.T(), rec.Body.String(), "failed to read file")
		})
	}
}
