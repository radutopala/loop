package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

// mockPDF writes the chunks its expectation returns, then its error.
type mockPDF struct{ mock.Mock }

func (m *mockPDF) Render(ctx context.Context, title, body string, w io.Writer) error {
	args := m.Called(ctx, title, body)
	for _, chunk := range args.Get(0).([]string) {
		if _, err := w.Write([]byte(chunk)); err != nil {
			return err
		}
	}
	return args.Error(1)
}

// failingWriter is a ResponseWriter whose body writes fail.
type failingWriter struct{ *httptest.ResponseRecorder }

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("client gone") }

type PDFHandlerSuite struct {
	suite.Suite
	pdf *mockPDF
	srv *Server
	mux *http.ServeMux
}

func TestPDFHandlerSuite(t *testing.T) { suite.Run(t, new(PDFHandlerSuite)) }

func (s *PDFHandlerSuite) SetupTest() {
	s.pdf = new(mockPDF)
	s.srv = nilServer()
	s.srv.SetPDFRenderer(s.pdf)
	s.mux = http.NewServeMux()
	s.srv.registerSystemRoutes(s.mux)
}

func (s *PDFHandlerSuite) TearDownTest() {
	s.pdf.AssertExpectations(s.T())
}

func (s *PDFHandlerSuite) post(body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/pdf", strings.NewReader(body)))
	return rec
}

func (s *PDFHandlerSuite) TestStreamsDownload() {
	s.pdf.On("Render", mock.Anything, "notes", "<p>hi</p>").Return([]string{"%PDF-", "1.4"}, nil).Once()
	rec := s.post(`{"name":"notes","html":"<p>hi</p>"}`)
	s.Require().Equal(http.StatusOK, rec.Code)
	s.Require().Equal("%PDF-1.4", rec.Body.String())
	s.Require().Equal("application/pdf", rec.Header().Get("Content-Type"))
	s.Require().Equal(`attachment; filename=notes.pdf`, rec.Header().Get("Content-Disposition"))
	s.Require().Equal("no-store", rec.Header().Get("Cache-Control"))
	s.Require().True(rec.Flushed)
}

func (s *PDFHandlerSuite) TestFileNames() {
	cases := []struct {
		name  string
		sent  string
		title string
		disp  string
	}{
		{name: "path stripped", sent: "../docs/notes", title: "notes", disp: "attachment; filename=notes.pdf"},
		{name: "windows path stripped", sent: `C:\docs\notes`, title: "notes", disp: "attachment; filename=notes.pdf"},
		{name: "empty", sent: "  ", title: "document", disp: "attachment; filename=document.pdf"},
		{name: "dot dot", sent: "..", title: "document", disp: "attachment; filename=document.pdf"},
		{name: "spaces quoted", sent: "my notes", title: "my notes", disp: `attachment; filename="my notes.pdf"`},
		{name: "non-ascii encoded", sent: "notițe", title: "notițe", disp: "attachment; filename*=utf-8''noti%C8%9Be.pdf"},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			s.pdf.On("Render", mock.Anything, tc.title, "").Return([]string{"%PDF"}, nil).Once()
			rec := s.post(`{"name":` + jsonString(tc.sent) + `}`)
			s.Require().Equal(http.StatusOK, rec.Code)
			s.Require().Equal(tc.disp, rec.Header().Get("Content-Disposition"))
		})
	}
}

func (s *PDFHandlerSuite) TestBadRequests() {
	cases := []struct {
		name string
		body string
		code int
	}{
		{name: "not json", body: "{", code: http.StatusBadRequest},
		{name: "too large", body: `{"html":"` + strings.Repeat("a", pdfMaxBody) + `"}`, code: http.StatusRequestEntityTooLarge},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			s.Require().Equal(tc.code, s.post(tc.body).Code)
		})
	}
}

func (s *PDFHandlerSuite) TestNotConfigured() {
	s.srv.SetPDFRenderer(nil)
	s.Require().Equal(http.StatusNotImplemented, s.post(`{}`).Code)
}

func (s *PDFHandlerSuite) TestFailsBeforeStreaming() {
	s.pdf.On("Render", mock.Anything, "notes", "").Return([]string{}, errors.New("chrome down")).Once()
	rec := s.post(`{"name":"notes"}`)
	s.Require().Equal(http.StatusBadGateway, rec.Code)
	s.Require().Equal("chrome down\n", rec.Body.String())
	s.Require().NotEqual("application/pdf", rec.Header().Get("Content-Type"))
}

func (s *PDFHandlerSuite) TestFailsMidStream() {
	s.pdf.On("Render", mock.Anything, "notes", "").Return([]string{"%PDF"}, errors.New("tab crashed")).Once()
	rec := s.post(`{"name":"notes"}`)
	s.Require().Equal(http.StatusOK, rec.Code)
	s.Require().Equal("%PDF", rec.Body.String())
}

func (s *PDFHandlerSuite) TestClientGone() {
	s.pdf.On("Render", mock.Anything, "notes", "").Return([]string{"%PDF"}, nil).Once()
	rec := failingWriter{httptest.NewRecorder()}
	s.mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/pdf", strings.NewReader(`{"name":"notes"}`)))
	s.Require().Equal(http.StatusOK, rec.Code)
}

func TestPDFName(t *testing.T) {
	require.Equal(t, "document", pdfName("/"))
	require.Equal(t, "a", pdfName("x/a"))
}

func jsonString(v string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(v) + `"`
}
