package api

import (
	"bytes"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
)

// The editor shows a binary file as a hex dump, read through
// GET /api/channels/{id}/file/bytes and searched through …/file/bytesearch,
// or as its strings, the /file/lines and /file/search of ?view=strings.
const (
	// minStringLen is the shortest printable run that counts as a string,
	// as for strings(1).
	minStringLen = 4
	// stringsBuffer is how much of the file a strings reader takes at a time.
	stringsBuffer = 64 * 1024
	// defaultBytesCount is what a bytes read returns without a count.
	defaultBytesCount = 64 * 1024
	// maxBytesCount caps the bytes one read returns.
	maxBytesCount = 1 << 20
	// byteSearchBlock is how much of the file a byte search reads at a time,
	// checking its budget between reads.
	byteSearchBlock = 1 << 20
)

// isPrintable says whether b may be part of a string: printable ASCII or a
// tab.
func isPrintable(b byte) bool {
	return b == '\t' || (b >= 0x20 && b < 0x7f)
}

// stringsScan finds the strings of a stream fed to it a block at a time.
type stringsScan struct {
	// run is how long the printable run under way is; head holds its first
	// bytes until it's long enough to count.
	run  int
	head [minStringLen]byte
	// count drops the strings, for a scan that only counts them.
	count bool
}

// scan appends the strings in b, which starts at offset pos of the stream,
// to dst, each ended by a newline once it ends; started, when set, gets
// where each string starts as it comes to count.
func (sc *stringsScan) scan(dst, b []byte, pos int64, started func(int64)) []byte {
	for i, c := range b {
		switch {
		case !isPrintable(c):
			if sc.run >= minStringLen && !sc.count {
				dst = append(dst, '\n')
			}
			sc.run = 0
		case sc.run < minStringLen-1:
			sc.head[sc.run] = c
			sc.run++
		case sc.run == minStringLen-1:
			sc.head[sc.run] = c
			sc.run++
			if started != nil {
				started(pos + int64(i) - (minStringLen - 1))
			}
			if !sc.count {
				dst = append(dst, sc.head[:]...)
			}
		case !sc.count:
			dst = append(dst, c)
		}
	}
	return dst
}

// end ends a string the stream ended in.
func (sc *stringsScan) end(dst []byte) []byte {
	if sc.run >= minStringLen {
		dst = append(dst, '\n')
	}
	sc.run = 0
	return dst
}

// stringsReader reads a stream's strings, one a line.
type stringsReader struct {
	src     io.Reader
	sc      stringsScan
	buf     []byte
	out     []byte
	pending []byte
	err     error
}

// newStringsReader reads src's strings, src starting where one may.
func newStringsReader(src io.Reader) io.Reader {
	return &stringsReader{src: src, buf: make([]byte, stringsBuffer)}
}

func (r *stringsReader) Read(p []byte) (int, error) {
	for len(r.pending) == 0 {
		if r.err != nil {
			return 0, r.err
		}
		n, err := r.src.Read(r.buf)
		r.out = r.sc.scan(r.out[:0], r.buf[:n], 0, nil)
		if err != nil {
			r.out, r.err = r.sc.end(r.out), err
		}
		r.pending = r.out
	}
	n := copy(p, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}

// buildStringsIndex counts r's strings, noting where every stride-th one
// starts.
func buildStringsIndex(r io.Reader, stride int) (*lineIndex, error) {
	idx := &lineIndex{offsets: []int64{0}, strings: true}
	sc := stringsScan{count: true}
	started := func(at int64) {
		if idx.total > 0 && idx.total%stride == 0 {
			idx.offsets = append(idx.offsets, at)
		}
		idx.total++
	}
	buf := make([]byte, lineScanBuffer)
	for {
		n, err := r.Read(buf)
		sc.scan(nil, buf[:n], idx.size, started)
		idx.size += int64(n)
		if errors.Is(err, io.EOF) {
			return idx, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

// fileBytesResponse is bytes of a file from offset on; data goes as base64.
type fileBytesResponse struct {
	Size   int64  `json:"size"`
	Offset int64  `json:"offset"`
	Data   []byte `json:"data"`
}

// handleReadFileBytes serves ?count= bytes of a file from byte ?offset=,
// with the file's size, for a hex dump of it.
func (s *Server) handleReadFileBytes(w http.ResponseWriter, r *http.Request) {
	offset, okOffset := queryInt(r, "offset", 0)
	count, okCount := queryInt(r, "count", defaultBytesCount)
	if !okOffset || !okCount || count == 0 || count > maxBytesCount {
		http.Error(w, "invalid offset or count", http.StatusBadRequest)
		return
	}
	f, info := s.openChannelFile(w, r)
	if f == nil {
		return
	}
	defer f.Close() //nolint:errcheck
	resp := fileBytesResponse{Size: info.Size(), Offset: min(int64(offset), info.Size())}
	buf := make([]byte, min(int64(count), resp.Size-resp.Offset))
	n, err := f.ReadAt(buf, resp.Offset)
	// The file may have shrunk since: what's there.
	if err != nil && !errors.Is(err, io.EOF) {
		http.Error(w, "failed to read file", http.StatusInternalServerError)
		return
	}
	resp.Data = buf[:n]
	writeHTTPJSON(w, http.StatusOK, resp, s.logger)
}

// byteSearchResult is the offset where a byte search found a match, or
// where it stopped, out of time; a search again goes on from there.
type byteSearchResult struct {
	Found     bool  `json:"found"`
	Offset    int64 `json:"offset"`
	Wrapped   bool  `json:"wrapped,omitempty"`
	Stopped   bool  `json:"stopped,omitempty"`
	StoppedAt int64 `json:"stopped_at,omitempty"`
	Size      int64 `json:"size"`
}

// bytePattern is what a byte search looks for: q's text, or with isHex the
// bytes its hex digits spell, spaces aside. fold, for text, ignores ASCII
// case; the pattern comes lowered then.
func bytePattern(q string, isHex, caseSensitive bool) (pat []byte, fold bool, err error) {
	if isHex {
		pat, err = hex.DecodeString(strings.Join(strings.Fields(q), ""))
		if err != nil {
			return nil, false, errors.New("not hex bytes")
		}
	} else {
		pat = []byte(q)
		fold = !caseSensitive
		if fold {
			pat = asciiLower(nil, pat)
		}
	}
	if len(pat) == 0 {
		return nil, false, errors.New("empty query")
	}
	return pat, fold, nil
}

// byteBlocks reads [lo, hi) of r, and the bytes a match starting before hi
// runs on into, up to size, lowered with fold.
type byteBlocks struct {
	r    io.ReaderAt
	size int64
	pat  []byte
	fold bool
	buf  []byte
	low  []byte
}

func (b *byteBlocks) read(lo, hi int64) ([]byte, error) {
	end := min(b.size, hi+int64(len(b.pat))-1)
	if cap(b.buf) < int(end-lo) {
		b.buf = make([]byte, end-lo)
	}
	n, err := b.r.ReadAt(b.buf[:end-lo], lo)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if !b.fold {
		return b.buf[:n], nil
	}
	b.low = asciiLower(b.low[:0], b.buf[:n])
	return b.low, nil
}

// searchBytesForward finds the first match starting at from or after,
// going on from the file's start past its end.
func searchBytesForward(b *byteBlocks, from int64, stop func() bool) (byteSearchResult, error) {
	res := byteSearchResult{Size: b.size}
	for i, span := range [][2]int64{{from, b.size}, {0, from}} {
		for pos := span[0]; pos < span[1]; pos += byteSearchBlock {
			if stop() {
				res.Stopped, res.StoppedAt = true, pos
				return res, nil
			}
			data, err := b.read(pos, min(span[1], pos+byteSearchBlock))
			if err != nil {
				return res, err
			}
			if j := bytes.Index(data, b.pat); j >= 0 {
				res.Found, res.Offset, res.Wrapped = true, pos+int64(j), i == 1
				return res, nil
			}
		}
	}
	return res, nil
}

// searchBytesBackward finds the last match starting at from or before,
// going on from the file's end past its start.
func searchBytesBackward(b *byteBlocks, from int64, stop func() bool) (byteSearchResult, error) {
	res := byteSearchResult{Size: b.size}
	for i, span := range [][2]int64{{0, from + 1}, {from + 1, b.size}} {
		for hi := span[1]; hi > span[0]; hi -= byteSearchBlock {
			// Bytes from hi on are searched; a search again goes on below.
			if stop() {
				res.Stopped, res.StoppedAt = true, hi
				return res, nil
			}
			lo := max(span[0], hi-byteSearchBlock)
			data, err := b.read(lo, hi)
			if err != nil {
				return res, err
			}
			if j := bytes.LastIndex(data, b.pat); j >= 0 {
				res.Found, res.Offset, res.Wrapped = true, lo+int64(j), i == 1
				return res, nil
			}
		}
	}
	return res, nil
}

// handleSearchFileBytes finds the next match of ?q= in a file from byte
// ?from= on, or back from it with ?back=1, past the file's end to its start
// (or the other way) when need be. ?hex=1 takes q as hex bytes; ?case=1
// matches text's case.
func (s *Server) handleSearchFileBytes(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	from, okFrom := queryInt(r, "from", 0)
	if !okFrom {
		http.Error(w, "invalid from", http.StatusBadRequest)
		return
	}
	pat, fold, err := bytePattern(q.Get("q"), q.Get("hex") == "1", q.Get("case") == "1")
	if err != nil {
		http.Error(w, "invalid query: "+err.Error(), http.StatusBadRequest)
		return
	}
	f, info := s.openChannelFile(w, r)
	if f == nil {
		return
	}
	defer f.Close() //nolint:errcheck
	blocks := &byteBlocks{r: f, size: info.Size(), pat: pat, fold: fold}
	if blocks.size == 0 {
		writeHTTPJSON(w, http.StatusOK, byteSearchResult{}, s.logger)
		return
	}
	stop := budgetStop(r.Context(), time.Now, fileSearchBudget)
	search := searchBytesForward
	if q.Get("back") == "1" {
		search = searchBytesBackward
	}
	res, err := search(blocks, min(int64(from), blocks.size-1), stop)
	if err != nil {
		http.Error(w, "failed to read file", http.StatusInternalServerError)
		return
	}
	writeHTTPJSON(w, http.StatusOK, res, s.logger)
}
