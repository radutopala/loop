package api

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// The editor's search, in a file it shows a window of lines at a time,
// asks GET /api/channels/{id}/file/search for the next line that matches
// past the lines it holds.
const (
	// fileSearchBudget is how long one search may scan before it answers
	// with where it stopped.
	fileSearchBudget = 10 * time.Second
	// searchCheckEvery is how many lines a scan reads between checks of
	// its budget.
	searchCheckEvery = 4096
)

// lineMatcher reports whether a line, without its line break, matches.
type lineMatcher func(line []byte) bool

// searchSpec is what to look for, as the editor's search panel sets it.
type searchSpec struct {
	query         string
	regexp        bool
	caseSensitive bool
	wholeWord     bool
}

// newLineMatcher builds the matcher for spec, or fails on a bad pattern.
// A literal query matches as written; the client unescapes \n and the like
// first, as the editor does.
func newLineMatcher(spec searchSpec) (lineMatcher, error) {
	if spec.query == "" {
		return nil, errors.New("empty query")
	}
	if !spec.regexp && (spec.caseSensitive || isASCII(spec.query)) {
		return literalMatcher(spec), nil
	}
	pattern := spec.query
	if !spec.regexp {
		pattern = regexp.QuoteMeta(pattern)
	}
	if !spec.caseSensitive {
		pattern = "(?i)" + pattern
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, err
	}
	if !spec.wholeWord {
		return re.Match, nil
	}
	return func(line []byte) bool {
		for _, m := range re.FindAllIndex(line, -1) {
			if m[1] > m[0] && wordBoundary(line, m[0]) && wordBoundary(line, m[1]) {
				return true
			}
		}
		return false
	}, nil
}

// literalMatcher matches spec's query as written, ignoring case by
// lowering ASCII letters, which keeps every byte where it was: the query
// is ASCII when case is ignored. It reuses one buffer, so it serves one
// scan at a time.
func literalMatcher(spec searchSpec) lineMatcher {
	fold := !spec.caseSensitive
	needle := []byte(spec.query)
	if fold {
		needle = asciiLower(nil, needle)
	}
	var buf []byte
	return func(line []byte) bool {
		hay := line
		if fold {
			buf = asciiLower(buf[:0], line)
			hay = buf
		}
		if !spec.wholeWord {
			return bytes.Contains(hay, needle)
		}
		for off := 0; ; {
			i := bytes.Index(hay[off:], needle)
			if i < 0 {
				return false
			}
			start := off + i
			if wordBoundary(line, start) && wordBoundary(line, start+len(needle)) {
				return true
			}
			off = start + 1
		}
	}
}

// isASCII reports whether s is all ASCII.
func isASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// asciiLower appends b to dst with its ASCII letters lowered.
func asciiLower(dst, b []byte) []byte {
	for _, c := range b {
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		dst = append(dst, c)
	}
	return dst
}

// isWordRune is what the editor counts as part of a word.
func isWordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

// wordBoundary reports whether pos in line sits between a word and what
// isn't one, as the editor's "by word" search asks of a match's ends.
func wordBoundary(line []byte, pos int) bool {
	before, after := false, false
	if pos > 0 {
		r, _ := utf8.DecodeLastRune(line[:pos])
		before = isWordRune(r)
	}
	if pos < len(line) {
		r, _ := utf8.DecodeRune(line[pos:])
		after = isWordRune(r)
	}
	return !before || !after
}

// errSearchStopped ends a scan whose budget ran out.
var errSearchStopped = errors.New("search stopped")

// scanLines calls fn with each line of [from, to), without its line break
// and cut at maxLinesBytes, in order, until fn returns true. Every
// searchCheckEvery lines it asks stop, and ends with errSearchStopped and
// the line it got to when stop says so.
func scanLines(f io.ReadSeeker, idx *lineIndex, from, to int, stop func() bool, fn func(n int, line []byte) bool) (int, error) {
	if from >= to {
		return to, nil
	}
	if _, err := f.Seek(idx.offsets[from/lineIndexStride], io.SeekStart); err != nil {
		return from, err
	}
	br := bufio.NewReaderSize(idx.lines(f), 256*1024)
	var buf []byte
	for n := from - from%lineIndexStride; n < to; n++ {
		if (n-from)%searchCheckEvery == 0 && n >= from && stop() {
			return n, errSearchStopped
		}
		var err error
		buf, err = readLine(br, buf[:0], maxLinesBytes)
		if err != nil {
			return n, err
		}
		if n < from {
			continue
		}
		line := bytes.TrimSuffix(bytes.TrimSuffix(buf, []byte{'\n'}), []byte{'\r'})
		if fn(n, line) {
			return n, nil
		}
	}
	return to, nil
}

// lineSearchResult is the line a search found, 0-based. Wrapped says it
// went past the file's end (or start) to find it; Stopped says the budget
// ran out at line StoppedAt with no match yet.
type lineSearchResult struct {
	Found      bool `json:"found"`
	Line       int  `json:"line"`
	Wrapped    bool `json:"wrapped,omitempty"`
	Stopped    bool `json:"stopped,omitempty"`
	StoppedAt  int  `json:"stopped_at,omitempty"`
	TotalLines int  `json:"total_lines"`
}

// searchForward finds the first line from line from on that matches,
// going on from the file's start past its end.
func searchForward(f io.ReadSeeker, idx *lineIndex, from int, match lineMatcher, stop func() bool) (lineSearchResult, error) {
	res := lineSearchResult{TotalLines: idx.total}
	spans := [][2]int{{from, idx.total}, {0, from}}
	for i, span := range spans {
		at, err := scanLines(f, idx, span[0], span[1], stop, func(n int, line []byte) bool {
			if match(line) {
				res.Found, res.Line, res.Wrapped = true, n, i == 1
				return true
			}
			return false
		})
		if errors.Is(err, errSearchStopped) {
			res.Stopped, res.StoppedAt = true, at
			return res, nil
		}
		if err != nil || res.Found {
			return res, err
		}
	}
	return res, nil
}

// searchBackward finds the last line at or before line from that matches,
// going on from the file's end past its start. It reads a stride of lines
// at a time, forward, keeping the last match in it.
func searchBackward(f io.ReadSeeker, idx *lineIndex, from int, match lineMatcher, stop func() bool) (lineSearchResult, error) {
	res := lineSearchResult{TotalLines: idx.total}
	spans := [][2]int{{0, from + 1}, {from + 1, idx.total}}
	for i, span := range spans {
		for hi := span[1]; hi > span[0]; {
			lo := max(span[0], (hi-1)/lineIndexStride*lineIndexStride)
			last := -1
			_, err := scanLines(f, idx, lo, hi, stop, func(n int, line []byte) bool {
				if match(line) {
					last = n
				}
				return false
			})
			// Lines from hi on are searched; a search again goes on below.
			if errors.Is(err, errSearchStopped) {
				res.Stopped, res.StoppedAt = true, hi
				return res, nil
			}
			if err != nil {
				return res, err
			}
			if last >= 0 {
				res.Found, res.Line, res.Wrapped = true, last, i == 1
				return res, nil
			}
			hi = lo
		}
	}
	return res, nil
}

// budgetStop is a scan's stop: the request's end, or its time running out.
func budgetStop(ctx context.Context, now func() time.Time, budget time.Duration) func() bool {
	deadline := now().Add(budget)
	return func() bool { return ctx.Err() != nil || now().After(deadline) }
}

// handleSearchFileLines finds the next line of a large text file matching
// ?q=, from line ?from= (0-based) on, or back from it with ?back=1, past
// the file's end to its start (or the other way) when need be. ?regexp=1,
// ?case=1 and ?word=1 are the search panel's options.
func (s *Server) handleSearchFileLines(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	from, okFrom := queryInt(r, "from", 0)
	if !okFrom {
		http.Error(w, "invalid from", http.StatusBadRequest)
		return
	}
	match, err := newLineMatcher(searchSpec{
		query:         q.Get("q"),
		regexp:        q.Get("regexp") == "1",
		caseSensitive: q.Get("case") == "1",
		wholeWord:     q.Get("word") == "1",
	})
	if err != nil {
		http.Error(w, "invalid query: "+strings.TrimPrefix(err.Error(), "error parsing regexp: "), http.StatusBadRequest)
		return
	}
	file := s.openIndexedFile(w, r)
	if file == nil {
		return
	}
	defer file.f.Close() //nolint:errcheck
	idx := file.idx
	if idx.binary || idx.total == 0 {
		writeHTTPJSON(w, http.StatusOK, lineSearchResult{TotalLines: idx.total}, s.logger)
		return
	}
	from = min(from, idx.total-1)
	stop := budgetStop(r.Context(), time.Now, fileSearchBudget)
	search := searchForward
	if q.Get("back") == "1" {
		search = searchBackward
	}
	res, err := search(file.f, idx, from, match, stop)
	if err != nil {
		http.Error(w, "failed to read file", http.StatusInternalServerError)
		return
	}
	writeHTTPJSON(w, http.StatusOK, res, s.logger)
}
