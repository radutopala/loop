package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

type FileSearchSuite struct {
	suite.Suite
}

func TestFileSearchSuite(t *testing.T) {
	suite.Run(t, new(FileSearchSuite))
}

func never() bool { return false }

func always() bool { return true }

func (s *FileSearchSuite) TestLineMatcher() {
	cases := []struct {
		name string
		spec searchSpec
		line string
		want bool
	}{
		{"literal", searchSpec{query: "Foo", caseSensitive: true}, "a Foo b", true},
		{"literal, case differs", searchSpec{query: "Foo", caseSensitive: true}, "a foo b", false},
		{"ignoring case", searchSpec{query: "FoO"}, "a fOo b", true},
		{"ignoring case, no match", searchSpec{query: "foo"}, "a fo b", false},
		{"regexp characters are literal", searchSpec{query: "a.c"}, "abc", false},
		{"non-ASCII, ignoring case", searchSpec{query: "ÉTÉ"}, "un été", true},
		{"non-ASCII, case kept", searchSpec{query: "été", caseSensitive: true}, "un ÉTÉ", false},
		{"by word", searchSpec{query: "cat", wholeWord: true}, "a cat.", true},
		{"by word, inside one", searchSpec{query: "cat", wholeWord: true}, "concatenate", false},
		{"by word, a later one", searchSpec{query: "cat", wholeWord: true}, "cats cat", true},
		{"by word, at the ends", searchSpec{query: "cat", wholeWord: true, caseSensitive: true}, "cat", true},
		{"by word, a non-word query", searchSpec{query: "=", wholeWord: true}, "a=b", true},
		{"by word, non-ASCII", searchSpec{query: "été", wholeWord: true}, "étéx été", true},
		{"by word, non-ASCII inside one", searchSpec{query: "été", wholeWord: true}, "étés", false},
		{"regexp", searchSpec{query: `status=5\d\d`, regexp: true, caseSensitive: true}, "status=503", true},
		{"regexp, ignoring case", searchSpec{query: `^err`, regexp: true}, "ERROR x", true},
		{"regexp, by word", searchSpec{query: `ab+`, regexp: true, wholeWord: true}, "xabb abbb", true},
		{"regexp, by word, none", searchSpec{query: `ab+`, regexp: true, wholeWord: true}, "xabb", false},
		{"regexp, by word, empty matches", searchSpec{query: `z*`, regexp: true, wholeWord: true}, "a b", false},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			match, err := newLineMatcher(tc.spec)
			require.NoError(s.T(), err)
			require.Equal(s.T(), tc.want, match([]byte(tc.line)))
		})
	}
}

func (s *FileSearchSuite) TestLineMatcherReusesItsBuffer() {
	match, err := newLineMatcher(searchSpec{query: "ab"})
	require.NoError(s.T(), err)
	require.True(s.T(), match([]byte("xxxxAB")))
	require.False(s.T(), match([]byte("a")))
	require.True(s.T(), match([]byte("aB")))
}

func (s *FileSearchSuite) TestLineMatcherErrors() {
	_, err := newLineMatcher(searchSpec{})
	require.EqualError(s.T(), err, "empty query")
	_, err = newLineMatcher(searchSpec{query: "(", regexp: true})
	require.ErrorContains(s.T(), err, "missing closing )")
}

// lineFile is text as a file to scan, with its index.
func (s *FileSearchSuite) lineFile(text string) (*strings.Reader, *lineIndex) {
	idx, err := buildLineIndex(strings.NewReader(text), lineIndexStride)
	require.NoError(s.T(), err)
	return strings.NewReader(text), idx
}

func (s *FileSearchSuite) TestScanLines() {
	f, idx := s.lineFile("a\r\nb\nc")
	var got []string
	at, err := scanLines(f, idx, 1, 3, never, func(n int, line []byte) bool {
		got = append(got, string(line))
		return false
	})
	require.NoError(s.T(), err)
	require.Equal(s.T(), 3, at)
	require.Equal(s.T(), []string{"b", "c"}, got)

	// Nothing to scan.
	at, err = scanLines(f, idx, 2, 2, always, nil)
	require.NoError(s.T(), err)
	require.Equal(s.T(), 2, at)
}

func (s *FileSearchSuite) TestScanLinesChecksItsBudget() {
	text := numbered(searchCheckEvery*2 + 5)
	f, idx := s.lineFile(text)
	calls := 0
	stop := func() bool { calls++; return calls == 2 }
	at, err := scanLines(f, idx, 3, idx.total, stop, func(int, []byte) bool { return false })
	require.ErrorIs(s.T(), err, errSearchStopped)
	require.Equal(s.T(), 3+searchCheckEvery, at)
}

func (s *FileSearchSuite) TestScanLinesErrors() {
	text := numbered(10)
	_, idx := s.lineFile(text)
	_, err := scanLines(seekFails{strings.NewReader(text)}, idx, 0, 5, never, nil)
	require.EqualError(s.T(), err, "no seek")
	// The file shrank after it was indexed.
	_, err = scanLines(strings.NewReader("line 0\n"), idx, 0, 5, never, func(int, []byte) bool { return false })
	require.ErrorIs(s.T(), err, io.EOF)
}

func (s *FileSearchSuite) TestSearch() {
	// Matches either side of a stride boundary, and one far past it.
	total := lineIndexStride*2 + 10
	lines := strings.Split(strings.TrimSuffix(numbered(total), "\n"), "\n")
	for _, n := range []int{5, lineIndexStride - 1, lineIndexStride + 1, lineIndexStride*2 + 3} {
		lines[n] = "hit " + lines[n]
	}
	f, idx := s.lineFile(strings.Join(lines, "\n") + "\n")
	match, err := newLineMatcher(searchSpec{query: "HIT"})
	require.NoError(s.T(), err)

	cases := []struct {
		name    string
		back    bool
		from    int
		line    int
		wrapped bool
	}{
		{"forward, the line itself", false, 5, 5, false},
		{"forward", false, 6, lineIndexStride - 1, false},
		{"forward, past a stride", false, lineIndexStride, lineIndexStride + 1, false},
		{"forward, wrapping", false, lineIndexStride*2 + 4, 5, true},
		{"back, the line itself", true, lineIndexStride + 1, lineIndexStride + 1, false},
		{"back, across a stride", true, lineIndexStride, lineIndexStride - 1, false},
		{"back, in an earlier stride", true, lineIndexStride - 2, 5, false},
		{"back, wrapping", true, 4, lineIndexStride*2 + 3, true},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			search := searchForward
			if tc.back {
				search = searchBackward
			}
			res, err := search(f, idx, tc.from, match, never)
			require.NoError(s.T(), err)
			require.Equal(s.T(), lineSearchResult{Found: true, Line: tc.line, Wrapped: tc.wrapped, TotalLines: total}, res)
		})
	}
}

func (s *FileSearchSuite) TestSearchFindsNothing() {
	f, idx := s.lineFile(numbered(lineIndexStride + 10))
	match, err := newLineMatcher(searchSpec{query: "absent"})
	require.NoError(s.T(), err)
	for _, search := range []func(io.ReadSeeker, *lineIndex, int, lineMatcher, func() bool) (lineSearchResult, error){searchForward, searchBackward} {
		res, err := search(f, idx, 7, match, never)
		require.NoError(s.T(), err)
		require.Equal(s.T(), lineSearchResult{TotalLines: idx.total}, res)
	}
}

func (s *FileSearchSuite) TestSearchStops() {
	f, idx := s.lineFile(numbered(10))
	match, err := newLineMatcher(searchSpec{query: "line"})
	require.NoError(s.T(), err)
	res, err := searchForward(f, idx, 4, match, always)
	require.NoError(s.T(), err)
	require.Equal(s.T(), lineSearchResult{Stopped: true, StoppedAt: 4, TotalLines: 10}, res)
	res, err = searchBackward(f, idx, 4, match, always)
	require.NoError(s.T(), err)
	require.Equal(s.T(), lineSearchResult{Stopped: true, StoppedAt: 5, TotalLines: 10}, res)
}

func (s *FileSearchSuite) TestSearchReadErrors() {
	text := numbered(10)
	_, idx := s.lineFile(text)
	match, err := newLineMatcher(searchSpec{query: "x"})
	require.NoError(s.T(), err)
	_, err = searchForward(seekFails{strings.NewReader(text)}, idx, 0, match, never)
	require.EqualError(s.T(), err, "no seek")
	_, err = searchBackward(seekFails{strings.NewReader(text)}, idx, 9, match, never)
	require.EqualError(s.T(), err, "no seek")
}

func (s *FileSearchSuite) TestBudgetStop() {
	now := time.Unix(100, 0)
	clock := func() time.Time { return now }
	stop := budgetStop(context.Background(), clock, time.Second)
	require.False(s.T(), stop())
	now = now.Add(2 * time.Second)
	require.True(s.T(), stop())

	ctx, cancel := context.WithCancel(context.Background())
	stop = budgetStop(ctx, clock, time.Hour)
	require.False(s.T(), stop())
	cancel()
	require.True(s.T(), stop())
}

// ── handleSearchFileLines ──

func (s *ServerSuite) searchResp(query string) lineSearchResult {
	rec := s.testRequest("GET", "/api/channels/ch-1/file/search?"+query, "")
	require.Equal(s.T(), http.StatusOK, rec.Code, rec.Body.String())
	var resp lineSearchResult
	require.NoError(s.T(), json.Unmarshal(rec.Body.Bytes(), &resp))
	return resp
}

func (s *ServerSuite) TestSearchFileLines() {
	s.linesFile("alpha\nBeta beta\ngamma\nbetamax\n")
	cases := []struct {
		query string
		want  lineSearchResult
	}{
		{"path=big.log&q=beta", lineSearchResult{Found: true, Line: 1, TotalLines: 4}},
		{"path=big.log&q=beta&from=2", lineSearchResult{Found: true, Line: 3, TotalLines: 4}},
		{"path=big.log&q=beta&from=2&word=1", lineSearchResult{Found: true, Line: 1, Wrapped: true, TotalLines: 4}},
		{"path=big.log&q=Beta&from=2&case=1", lineSearchResult{Found: true, Line: 1, Wrapped: true, TotalLines: 4}},
		{"path=big.log&q=beta&from=99&back=1", lineSearchResult{Found: true, Line: 3, TotalLines: 4}},
		{"path=big.log&q=beta&from=2&back=1", lineSearchResult{Found: true, Line: 1, TotalLines: 4}},
		{"path=big.log&q=%5Eg.m&regexp=1", lineSearchResult{Found: true, Line: 2, TotalLines: 4}},
		{"path=big.log&q=delta", lineSearchResult{TotalLines: 4}},
	}
	for _, tc := range cases {
		s.Run(tc.query, func() {
			require.Equal(s.T(), tc.want, s.searchResp(tc.query))
		})
	}
}

func (s *ServerSuite) TestSearchFileLinesNothingToSearch() {
	path := s.linesFile("PK\x00\x01 beta\n")
	require.Equal(s.T(), lineSearchResult{TotalLines: 1}, s.searchResp("path=big.log&q=beta"))
	require.NoError(s.T(), os.Truncate(path, 0))
	require.Equal(s.T(), lineSearchResult{}, s.searchResp("path=big.log&q=beta"))
}

func (s *ServerSuite) TestSearchFileLinesStopsWhenTheRequestEnds() {
	s.linesFile("a\nb\n")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequestWithContext(ctx, "GET", "/api/channels/ch-1/file/search?path=big.log&q=b&from=1", nil)
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, req)
	require.Equal(s.T(), http.StatusOK, rec.Code)
	require.JSONEq(s.T(), `{"found":false,"line":0,"stopped":true,"stopped_at":1,"total_lines":2}`, rec.Body.String())
}

func (s *ServerSuite) TestSearchFileLinesBadRequests() {
	s.linesFile("a\n")
	cases := []struct {
		query string
		code  int
		want  string
	}{
		{"path=big.log&q=a&from=x", http.StatusBadRequest, "invalid from"},
		{"path=big.log&q=", http.StatusBadRequest, "invalid query: empty query"},
		{"path=big.log&q=(&regexp=1", http.StatusBadRequest, "invalid query: missing closing )"},
		{"path=../etc/passwd&q=a", http.StatusBadRequest, ""},
		{"path=gone.log&q=a", http.StatusNotFound, "file not found"},
	}
	for _, tc := range cases {
		s.Run(tc.query, func() {
			rec := s.testRequest("GET", "/api/channels/ch-1/file/search?"+tc.query, "")
			require.Equal(s.T(), tc.code, rec.Code)
			require.Contains(s.T(), rec.Body.String(), tc.want)
		})
	}
}

func (s *ServerSuite) TestSearchFileLinesReadFails() {
	s.linesFile("a\n")
	// A pipe reads for the index but can't seek to search.
	s.srv.sys = openWithSys{s.sys, func(string) (*os.File, error) {
		r, w, err := os.Pipe()
		require.NoError(s.T(), err)
		_, err = w.WriteString("a\n")
		require.NoError(s.T(), err)
		require.NoError(s.T(), w.Close())
		return r, nil
	}}
	rec := s.testRequest("GET", "/api/channels/ch-1/file/search?path=big.log&q=a", "")
	require.Equal(s.T(), http.StatusInternalServerError, rec.Code)
	require.Contains(s.T(), rec.Body.String(), "failed to read file")
}
