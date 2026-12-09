package api

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"
	"unicode/utf8"
)

// The editor opens a text file over maxFileSize a window of lines at a time,
// read through GET /api/channels/{id}/file/lines.
const (
	// lineIndexStride is how many lines apart the index keeps a byte offset:
	// a read seeks to the offset before its first line and skips the rest.
	lineIndexStride = 4096
	// maxLinesCount caps the lines one read returns.
	maxLinesCount = 20000
	// defaultLinesCount is what a read returns without a count.
	defaultLinesCount = 2000
	// maxLinesBytes caps the text one read returns. A read stops before the
	// line that would pass it; a single line longer than it is clipped.
	maxLinesBytes = 1 << 20
	// lineIndexCacheSize is how many files' indexes stay cached.
	lineIndexCacheSize = 16
	// lineScanBuffer is the read size used to count lines.
	lineScanBuffer = 1 << 20
)

// lineIndex locates a file's lines: offsets[i] is where line i*stride
// starts. It belongs to one size and modification time of the file.
type lineIndex struct {
	size    int64
	modTime time.Time
	total   int
	offsets []int64
	binary  bool
	// strings says the lines are the file's printable runs, as
	// newStringsReader reads them, and offsets are where runs start.
	strings bool
}

// lines reads the index's lines from r, at one of its offsets.
func (idx *lineIndex) lines(r io.Reader) io.Reader {
	if idx.strings {
		return newStringsReader(r)
	}
	return r
}

// buildLineIndex counts r's lines, noting where every stride-th one starts.
// A file is binary when its first 512 bytes hold a NUL, as for /file.
func buildLineIndex(r io.Reader, stride int) (*lineIndex, error) {
	idx := &lineIndex{offsets: []int64{0}}
	buf := make([]byte, lineScanBuffer)
	var pos int64
	var last byte
	for {
		n, err := r.Read(buf)
		chunk := buf[:n]
		if pos < 512 && bytes.IndexByte(chunk[:min(n, int(512-pos))], 0) >= 0 {
			idx.binary = true
		}
		for i := 0; ; {
			j := bytes.IndexByte(chunk[i:], '\n')
			if j < 0 {
				break
			}
			i += j + 1
			idx.total++
			if idx.total%stride == 0 {
				idx.offsets = append(idx.offsets, pos+int64(i))
			}
		}
		if n > 0 {
			last = chunk[n-1]
		}
		pos += int64(n)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	// A last line without a newline still counts.
	if pos > 0 && last != '\n' {
		idx.total++
	}
	idx.size = pos
	return idx, nil
}

// lineChunk is the text of lines [start, end) of a file; clipped says the
// one line it holds was cut at maxLinesBytes.
type lineChunk struct {
	text    []byte
	end     int
	clipped bool
}

// readLines reads up to count lines from start, which the caller keeps
// within idx.total, holding at most maxBytes of text.
func readLines(f io.ReadSeeker, idx *lineIndex, start, count, maxBytes int) (lineChunk, error) {
	if _, err := f.Seek(idx.offsets[start/lineIndexStride], io.SeekStart); err != nil {
		return lineChunk{}, err
	}
	br := bufio.NewReaderSize(idx.lines(f), 64*1024)
	for range start % lineIndexStride {
		if _, err := readLine(br, nil, 0); err != nil {
			return lineChunk{}, err
		}
	}
	out := lineChunk{end: start}
	for out.end < min(start+count, idx.total) {
		line, err := readLine(br, nil, maxBytes+1)
		if err != nil {
			return lineChunk{}, err
		}
		if len(out.text)+len(line) > maxBytes {
			if out.end > start {
				break
			}
			out.text = clipUTF8(line, maxBytes)
			out.clipped = true
			out.end++
			break
		}
		out.text = append(out.text, line...)
		out.end++
	}
	return out, nil
}

// readLine reads one line with its newline onto dst, keeping at most keep
// bytes of it. The file's last line may end at EOF without a newline.
func readLine(br *bufio.Reader, dst []byte, keep int) ([]byte, error) {
	line := dst
	got := false
	for {
		part, err := br.ReadSlice('\n')
		got = got || len(part) > 0
		if room := keep - (len(line) - len(dst)); room > 0 {
			line = append(line, part[:min(len(part), room)]...)
		}
		switch {
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF) && got:
			return line, nil
		default:
			return line, err
		}
	}
}

// clipUTF8 cuts b to at most n bytes without splitting a character.
func clipUTF8(b []byte, n int) []byte {
	b = b[:n]
	for len(b) > 0 && !utf8.Valid(b[max(0, len(b)-utf8.UTFMax):]) {
		b = b[:len(b)-1]
	}
	return b
}

// lineIndexCache keeps the indexes of the files read most recently; one
// whose file changed size or time is built again. The zero value is ready.
type lineIndexCache struct {
	mu    sync.Mutex
	byKey map[string]*lineIndex
	order []string
}

// get returns path's index for info, of its lines or its strings, building
// it from f on a miss.
func (c *lineIndexCache) get(path string, info os.FileInfo, f io.Reader, strs bool) (*lineIndex, error) {
	build := buildLineIndex
	if strs {
		path, build = "strings:"+path, buildStringsIndex
	}
	c.mu.Lock()
	idx, ok := c.byKey[path]
	c.mu.Unlock()
	if ok && idx.size == info.Size() && idx.modTime.Equal(info.ModTime()) {
		return idx, nil
	}
	idx, err := build(f, lineIndexStride)
	if err != nil {
		return nil, err
	}
	idx.modTime = info.ModTime()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.byKey == nil {
		c.byKey = map[string]*lineIndex{}
	}
	if _, had := c.byKey[path]; !had {
		c.order = append(c.order, path)
		if len(c.order) > lineIndexCacheSize {
			delete(c.byKey, c.order[0])
			c.order = c.order[1:]
		}
	}
	c.byKey[path] = idx
	return idx, nil
}

// fileLinesResponse is a window of a file's lines; start and end are
// 0-based, end exclusive.
type fileLinesResponse struct {
	Size       int64  `json:"size"`
	TotalLines int    `json:"total_lines"`
	Start      int    `json:"start"`
	End        int    `json:"end"`
	Text       string `json:"text"`
	Clipped    bool   `json:"clipped,omitempty"`
	Binary     bool   `json:"binary,omitempty"`
}

// queryInt reads a non-negative integer query parameter, def when absent.
func queryInt(r *http.Request, name string, def int) (int, bool) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return def, true
	}
	n, err := strconv.Atoi(v)
	return n, err == nil && n >= 0
}

// indexedFile is a text file the editor reads in windows, open, with its
// line index.
type indexedFile struct {
	f   *os.File
	idx *lineIndex
}

// openIndexedFile opens the ?path= file of the channel's ?root= and
// indexes its lines, or with ?view=strings its strings, answering the
// request itself and returning nil when it can't. The caller closes the
// file.
func (s *Server) openIndexedFile(w http.ResponseWriter, r *http.Request) *indexedFile {
	view := r.URL.Query().Get("view")
	if view != "" && view != "strings" {
		http.Error(w, "invalid view", http.StatusBadRequest)
		return nil
	}
	f, info := s.openChannelFile(w, r)
	if f == nil {
		return nil
	}
	idx, err := s.lineIndexes.get(f.Name(), info, f, view == "strings")
	if err != nil {
		f.Close() //nolint:errcheck
		http.Error(w, "failed to read file", http.StatusInternalServerError)
		return nil
	}
	return &indexedFile{f: f, idx: idx}
}

// openChannelFile opens the ?path= file of the channel's ?root=, answering
// the request itself and returning nil when it can't. The caller closes the
// file.
func (s *Server) openChannelFile(w http.ResponseWriter, r *http.Request) (*os.File, os.FileInfo) {
	if !requireConfigured(w, s.store, "channel listing not configured") {
		return nil, nil
	}
	dirPath, err := s.resolveRootDir(r.Context(), r.PathValue("id"), r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return nil, nil
	}
	absPath, err := s.validateFilePath(dirPath, r.URL.Query().Get("path"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return nil, nil
	}
	info, err := s.sys.Stat(absPath)
	if err != nil {
		if os.IsNotExist(err) {
			http.Error(w, "file not found", http.StatusNotFound)
			return nil, nil
		}
		http.Error(w, "failed to stat file", http.StatusInternalServerError)
		return nil, nil
	}
	if info.IsDir() {
		http.Error(w, "path is a directory", http.StatusBadRequest)
		return nil, nil
	}
	f, err := s.sys.Open(absPath)
	if err != nil {
		http.Error(w, "failed to read file", http.StatusInternalServerError)
		return nil, nil
	}
	return f, info
}

// handleReadFileLines serves ?count= lines of a text file from line ?start=
// (0-based), with the file's exact line count, for files too large for
// /file. The first read of a file indexes it; later reads seek.
func (s *Server) handleReadFileLines(w http.ResponseWriter, r *http.Request) {
	start, okStart := queryInt(r, "start", 0)
	count, okCount := queryInt(r, "count", defaultLinesCount)
	if !okStart || !okCount || count == 0 || count > maxLinesCount {
		http.Error(w, "invalid start or count", http.StatusBadRequest)
		return
	}
	file := s.openIndexedFile(w, r)
	if file == nil {
		return
	}
	defer file.f.Close() //nolint:errcheck
	idx := file.idx
	resp := fileLinesResponse{Size: idx.size, TotalLines: idx.total, Binary: idx.binary}
	if !idx.binary {
		resp.Start = min(start, idx.total)
		chunk, err := readLines(file.f, idx, resp.Start, count, maxLinesBytes)
		if err != nil {
			http.Error(w, "failed to read file", http.StatusInternalServerError)
			return
		}
		resp.End, resp.Text, resp.Clipped = chunk.end, string(chunk.text), chunk.clipped
	}
	writeHTTPJSON(w, http.StatusOK, resp, s.logger)
}
