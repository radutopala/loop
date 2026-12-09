package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	stdiotest "testing/iotest"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

type FileBinarySuite struct {
	suite.Suite
}

func TestFileBinarySuite(t *testing.T) {
	suite.Run(t, new(FileBinarySuite))
}

const binaryStrings = "ab\x00abcd\x01xyz\tq\x00\x00\x7fhello world\x00tail"

func (s *FileBinarySuite) TestStringsReader() {
	cases := []struct {
		name string
		src  io.Reader
	}{
		{"whole", strings.NewReader(binaryStrings)},
		{"a byte at a time", stdiotest.OneByteReader(strings.NewReader(binaryStrings))},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			// Read back a byte at a time, too.
			got, err := io.ReadAll(stdiotest.OneByteReader(newStringsReader(tc.src)))
			require.NoError(s.T(), err)
			require.Equal(s.T(), "abcd\nxyz\tq\nhello world\ntail\n", string(got))
		})
	}
	_, err := io.ReadAll(newStringsReader(stdiotest.ErrReader(errors.New("boom"))))
	require.EqualError(s.T(), err, "boom")
}

func (s *FileBinarySuite) TestBuildStringsIndex() {
	data := "\x00aaaa\x00bbbb\x00\x00ccccc\x00dd\x00dddd"
	idx, err := buildStringsIndex(stdiotest.OneByteReader(strings.NewReader(data)), 2)
	require.NoError(s.T(), err)
	require.Equal(s.T(), &lineIndex{size: int64(len(data)), total: 4, offsets: []int64{0, 12}, strings: true}, idx)

	_, err = buildStringsIndex(stdiotest.ErrReader(errors.New("boom")), 2)
	require.EqualError(s.T(), err, "boom")
}

func (s *FileBinarySuite) TestStringsAsLines() {
	// Past a stride, a read starts at a string.
	var b bytes.Buffer
	for i := range lineIndexStride + 3 {
		b.WriteString("\x00\x01str")
		b.WriteString(strings.Repeat("x", i%3+1))
	}
	idx, err := buildStringsIndex(bytes.NewReader(b.Bytes()), lineIndexStride)
	require.NoError(s.T(), err)
	require.Equal(s.T(), lineIndexStride+3, idx.total)
	chunk, err := readLines(bytes.NewReader(b.Bytes()), idx, lineIndexStride, 3, maxLinesBytes)
	require.NoError(s.T(), err)
	require.Equal(s.T(), "strxx\nstrxxx\nstrx\n", string(chunk.text))

	match, err := newLineMatcher(searchSpec{query: "STRXXX"})
	require.NoError(s.T(), err)
	res, err := searchForward(bytes.NewReader(b.Bytes()), idx, 3, match, never)
	require.NoError(s.T(), err)
	require.Equal(s.T(), lineSearchResult{Found: true, Line: 5, TotalLines: idx.total}, res)
}

func (s *FileBinarySuite) TestBytePattern() {
	cases := []struct {
		name    string
		q       string
		isHex   bool
		cased   bool
		want    []byte
		fold    bool
		wantErr string
	}{
		{"hex", "de ad BE\tef", true, false, []byte{0xde, 0xad, 0xbe, 0xef}, false, ""},
		{"hex, run together", "7f454c46", true, false, []byte("\x7fELF"), false, ""},
		{"text, any case", "AbC", false, false, []byte("abc"), true, ""},
		{"text, cased", "AbC", false, true, []byte("AbC"), false, ""},
		{"not hex", "xyz", true, false, nil, false, "not hex bytes"},
		{"odd hex", "abc", true, false, nil, false, "not hex bytes"},
		{"empty hex", " ", true, false, nil, false, "empty query"},
		{"empty text", "", false, false, nil, false, "empty query"},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			pat, fold, err := bytePattern(tc.q, tc.isHex, tc.cased)
			if tc.wantErr != "" {
				require.EqualError(s.T(), err, tc.wantErr)
				return
			}
			require.NoError(s.T(), err)
			require.Equal(s.T(), tc.want, pat)
			require.Equal(s.T(), tc.fold, fold)
		})
	}
}

// blocksOf searches data for pat.
func blocksOf(data []byte, pat string, fold bool) *byteBlocks {
	return &byteBlocks{r: bytes.NewReader(data), size: int64(len(data)), pat: []byte(pat), fold: fold}
}

type readAtFails struct{}

func (readAtFails) ReadAt([]byte, int64) (int, error) { return 0, errors.New("no read") }

func (s *FileBinarySuite) TestSearchBytes() {
	// Three blocks and a bit, with matches either side of a block's edge,
	// one across it, and one far past it.
	data := make([]byte, 3*byteSearchBlock+100)
	for _, at := range []int{10, byteSearchBlock - 3, 2*byteSearchBlock + 7} {
		copy(data[at:], "NEEDLE")
	}
	cases := []struct {
		name    string
		back    bool
		from    int64
		at      int64
		wrapped bool
	}{
		{"forward, at from", false, 10, 10, false},
		{"forward, across a block's edge", false, 11, byteSearchBlock - 3, false},
		{"forward, blocks on", false, byteSearchBlock, 2*byteSearchBlock + 7, false},
		{"forward, wrapping", false, 2*byteSearchBlock + 8, 10, true},
		{"back, at from", true, byteSearchBlock - 3, byteSearchBlock - 3, false},
		{"back, across a block's edge", true, 2*byteSearchBlock + 6, byteSearchBlock - 3, false},
		{"back, wrapping", true, 9, 2*byteSearchBlock + 7, true},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			search := searchBytesForward
			if tc.back {
				search = searchBytesBackward
			}
			res, err := search(blocksOf(data, "needle", false), tc.from, never)
			require.NoError(s.T(), err)
			require.Equal(s.T(), byteSearchResult{Size: int64(len(data))}, res, "case kept")
			res, err = search(blocksOf(data, "needle", true), tc.from, never)
			require.NoError(s.T(), err)
			require.Equal(s.T(), byteSearchResult{Found: true, Offset: tc.at, Wrapped: tc.wrapped, Size: int64(len(data))}, res)
		})
	}
}

func (s *FileBinarySuite) TestSearchBytesStopsAndFails() {
	data := make([]byte, 100)
	res, err := searchBytesForward(blocksOf(data, "x", false), 40, always)
	require.NoError(s.T(), err)
	require.Equal(s.T(), byteSearchResult{Stopped: true, StoppedAt: 40, Size: 100}, res)
	res, err = searchBytesBackward(blocksOf(data, "x", false), 40, always)
	require.NoError(s.T(), err)
	require.Equal(s.T(), byteSearchResult{Stopped: true, StoppedAt: 41, Size: 100}, res)

	for _, search := range []func(*byteBlocks, int64, func() bool) (byteSearchResult, error){searchBytesForward, searchBytesBackward} {
		_, err := search(&byteBlocks{r: readAtFails{}, size: 100, pat: []byte("x")}, 40, never)
		require.EqualError(s.T(), err, "no read")
	}
}

// ── handlers ──

func (s *ServerSuite) TestReadFileBytes() {
	s.linesFile("\x7fELF\x00\x01hello")
	cases := []struct {
		query string
		want  fileBytesResponse
	}{
		{"path=big.log", fileBytesResponse{Size: 11, Data: []byte("\x7fELF\x00\x01hello")}},
		{"path=big.log&offset=4&count=3", fileBytesResponse{Size: 11, Offset: 4, Data: []byte("\x00\x01h")}},
		{"path=big.log&offset=99", fileBytesResponse{Size: 11, Offset: 11, Data: []byte{}}},
	}
	for _, tc := range cases {
		s.Run(tc.query, func() {
			rec := s.testRequest("GET", "/api/channels/ch-1/file/bytes?"+tc.query, "")
			require.Equal(s.T(), http.StatusOK, rec.Code, rec.Body.String())
			var got fileBytesResponse
			require.NoError(s.T(), json.Unmarshal(rec.Body.Bytes(), &got))
			require.Equal(s.T(), tc.want, got)
		})
	}
}

func (s *ServerSuite) TestReadFileBytesErrors() {
	s.linesFile("abc")
	cases := []struct {
		query string
		code  int
		want  string
	}{
		{"path=big.log&offset=-1", http.StatusBadRequest, "invalid offset or count"},
		{"path=big.log&count=0", http.StatusBadRequest, "invalid offset or count"},
		{"path=big.log&count=99999999", http.StatusBadRequest, "invalid offset or count"},
		{"path=gone.log", http.StatusNotFound, "file not found"},
	}
	for _, tc := range cases {
		s.Run(tc.query, func() {
			rec := s.testRequest("GET", "/api/channels/ch-1/file/bytes?"+tc.query, "")
			require.Equal(s.T(), tc.code, rec.Code)
			require.Contains(s.T(), rec.Body.String(), tc.want)
		})
	}
}

// pipeOpen opens a pipe holding data in place of the file: it reads, but
// can't seek or read at an offset.
func (s *ServerSuite) pipeOpen(data string) func(string) (*os.File, error) {
	return func(string) (*os.File, error) {
		r, w, err := os.Pipe()
		require.NoError(s.T(), err)
		_, err = w.WriteString(data)
		require.NoError(s.T(), err)
		require.NoError(s.T(), w.Close())
		return r, nil
	}
}

func (s *ServerSuite) TestFileBytesReadFails() {
	s.linesFile("abc")
	s.srv.sys = openWithSys{s.sys, s.pipeOpen("abc")}
	for _, path := range []string{"bytes?path=big.log", "bytesearch?path=big.log&q=b"} {
		rec := s.testRequest("GET", "/api/channels/ch-1/file/"+path, "")
		require.Equal(s.T(), http.StatusInternalServerError, rec.Code, path)
		require.Contains(s.T(), rec.Body.String(), "failed to read file")
	}
}

func (s *ServerSuite) TestSearchFileBytes() {
	s.linesFile("\x7fELF\x00hello\x00HELLO")
	cases := []struct {
		query string
		want  byteSearchResult
	}{
		{"path=big.log&q=hello&from=2", byteSearchResult{Found: true, Offset: 5, Size: 16}},
		{"path=big.log&q=hello&from=6", byteSearchResult{Found: true, Offset: 11, Size: 16}},
		{"path=big.log&q=hello&from=6&case=1", byteSearchResult{Found: true, Offset: 5, Wrapped: true, Size: 16}},
		{"path=big.log&q=7f+45&hex=1&from=99&back=1", byteSearchResult{Found: true, Offset: 0, Size: 16}},
		{"path=big.log&q=00&hex=1&from=9&back=1", byteSearchResult{Found: true, Offset: 4, Size: 16}},
		{"path=big.log&q=zz", byteSearchResult{Size: 16}},
	}
	for _, tc := range cases {
		s.Run(tc.query, func() {
			rec := s.testRequest("GET", "/api/channels/ch-1/file/bytesearch?"+tc.query, "")
			require.Equal(s.T(), http.StatusOK, rec.Code, rec.Body.String())
			var got byteSearchResult
			require.NoError(s.T(), json.Unmarshal(rec.Body.Bytes(), &got))
			require.Equal(s.T(), tc.want, got)
		})
	}
}

func (s *ServerSuite) TestSearchFileBytesEdges() {
	path := s.linesFile("abc")
	for _, tc := range []struct {
		query string
		code  int
		want  string
	}{
		{"path=big.log&q=a&from=x", http.StatusBadRequest, "invalid from"},
		{"path=big.log&q=zz&hex=1", http.StatusBadRequest, "invalid query: not hex bytes"},
		{"path=gone.log&q=a", http.StatusNotFound, "file not found"},
	} {
		rec := s.testRequest("GET", "/api/channels/ch-1/file/bytesearch?"+tc.query, "")
		require.Equal(s.T(), tc.code, rec.Code, tc.query)
		require.Contains(s.T(), rec.Body.String(), tc.want)
	}

	// Stopped once the request ends.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequestWithContext(ctx, "GET", "/api/channels/ch-1/file/bytesearch?path=big.log&q=a&from=1", nil)
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, req)
	require.JSONEq(s.T(), `{"found":false,"offset":0,"stopped":true,"stopped_at":1,"size":3}`, rec.Body.String())

	require.NoError(s.T(), os.Truncate(path, 0))
	rec = s.testRequest("GET", "/api/channels/ch-1/file/bytesearch?path=big.log&q=a", "")
	require.JSONEq(s.T(), `{"found":false,"offset":0,"size":0}`, rec.Body.String())
}

func (s *ServerSuite) TestFileLinesOfStrings() {
	s.linesFile("\x00\x01abcd\x00xy\x00hello\x00")
	rec := s.testRequest("GET", "/api/channels/ch-1/file/lines?path=big.log&view=strings", "")
	require.Equal(s.T(), http.StatusOK, rec.Code)
	require.JSONEq(s.T(), `{"size":16,"total_lines":2,"start":0,"end":2,"text":"abcd\nhello\n"}`, rec.Body.String())
	require.Equal(s.T(), lineSearchResult{Found: true, Line: 1, TotalLines: 2}, s.searchResp("path=big.log&view=strings&q=hell"))

	rec = s.testRequest("GET", "/api/channels/ch-1/file/lines?path=big.log&view=hex", "")
	require.Equal(s.T(), http.StatusBadRequest, rec.Code)
	require.Contains(s.T(), rec.Body.String(), "invalid view")
}
