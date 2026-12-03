package lsp

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

type FramingSuite struct {
	suite.Suite
}

func TestFramingSuite(t *testing.T) {
	suite.Run(t, new(FramingSuite))
}

func (s *FramingSuite) TestRoundTrip() {
	var buf bytes.Buffer
	require.NoError(s.T(), Write(&buf, []byte(`{"a":1}`)))
	require.NoError(s.T(), Write(&buf, []byte(`{"b":2}`)))
	require.Equal(s.T(), "Content-Length: 7\r\n\r\n{\"a\":1}Content-Length: 7\r\n\r\n{\"b\":2}", buf.String())

	r := NewReader(&buf)
	msg, err := r.Read()
	require.NoError(s.T(), err)
	require.Equal(s.T(), `{"a":1}`, string(msg))
	msg, err = r.Read()
	require.NoError(s.T(), err)
	require.Equal(s.T(), `{"b":2}`, string(msg))
	_, err = r.Read()
	require.ErrorIs(s.T(), err, io.EOF)
}

func (s *FramingSuite) TestReadErrors() {
	tests := []struct {
		name  string
		input string
		want  string
		is    error
	}{
		{name: "extra headers", input: "Content-Type: application/vscode-jsonrpc; charset=utf-8\r\nContent-Length: 2\r\n\r\n{}"},
		{name: "missing length", input: "Content-Type: x\r\n\r\n{}", want: "lsp: missing Content-Length"},
		{name: "bad length", input: "Content-Length: x\r\n\r\n", want: `lsp: bad Content-Length "x"`},
		{name: "negative length", input: "Content-Length: -1\r\n\r\n", want: `lsp: bad Content-Length "-1"`},
		{name: "too large", input: "Content-Length: 16777217\r\n\r\n", is: ErrTooLarge},
		{name: "short body", input: "Content-Length: 5\r\n\r\n{}", want: "lsp: reading body: unexpected EOF"},
		{name: "cut header", input: "Content-Length: 5", want: "lsp: reading header: EOF"},
		{name: "malformed header", input: "nocolon\r\n\r\n", want: `lsp: reading header: malformed MIME header: missing colon: "nocolon"`},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			msg, err := NewReader(strings.NewReader(tt.input)).Read()
			switch {
			case tt.is != nil:
				require.ErrorIs(s.T(), err, tt.is)
			case tt.want != "":
				require.EqualError(s.T(), err, tt.want)
			default:
				require.NoError(s.T(), err)
				require.Equal(s.T(), "{}", string(msg))
			}
		})
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("closed") }

func (s *FramingSuite) TestWriteErrors() {
	require.ErrorIs(s.T(), Write(io.Discard, make([]byte, MaxMessageSize+1)), ErrTooLarge)
	require.EqualError(s.T(), Write(failWriter{}, []byte("{}")), "closed")
}
