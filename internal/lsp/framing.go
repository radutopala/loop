// Package lsp runs language servers for the editor: one server process per
// editor connection, in the channel's shell container, bridged between the
// editor's WebSocket and the server's stdio.
package lsp

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/textproto"
	"strconv"
	"strings"
)

// MaxMessageSize caps one message either way. A workspace symbol list or a
// big file's semantic tokens stay far below it.
const MaxMessageSize = 16 << 20

// ErrTooLarge is returned for a message past MaxMessageSize.
var ErrTooLarge = errors.New("lsp: message too large")

// Reader reads Content-Length framed messages, the base protocol of LSP.
type Reader struct {
	r   *textproto.Reader
	buf *bufio.Reader
}

// NewReader returns a Reader over r.
func NewReader(r io.Reader) *Reader {
	buf := bufio.NewReader(r)
	return &Reader{r: textproto.NewReader(buf), buf: buf}
}

// Read returns the next message's body.
func (r *Reader) Read() ([]byte, error) {
	header, err := r.r.ReadMIMEHeader()
	if err != nil {
		if errors.Is(err, io.EOF) && len(header) == 0 {
			return nil, io.EOF
		}
		return nil, fmt.Errorf("lsp: reading header: %w", err)
	}
	v := strings.TrimSpace(header.Get("Content-Length"))
	if v == "" {
		return nil, errors.New("lsp: missing Content-Length")
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return nil, fmt.Errorf("lsp: bad Content-Length %q", v)
	}
	if n > MaxMessageSize {
		return nil, ErrTooLarge
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(r.buf, body); err != nil {
		return nil, fmt.Errorf("lsp: reading body: %w", err)
	}
	return body, nil
}

// Write writes msg to w as one framed message.
func Write(w io.Writer, msg []byte) error {
	if len(msg) > MaxMessageSize {
		return ErrTooLarge
	}
	frame := make([]byte, 0, len(msg)+32)
	frame = fmt.Appendf(frame, "Content-Length: %d\r\n\r\n", len(msg))
	frame = append(frame, msg...)
	_, err := w.Write(frame)
	return err
}
