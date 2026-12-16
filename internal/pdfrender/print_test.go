package pdfrender

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

// fakeBrowser answers CDP commands from canned replies, in order per method.
type fakeBrowser struct {
	replies map[string][]string
	errs    map[string]error
	calls   []string
	params  map[string]any
}

func newFakeBrowser() *fakeBrowser {
	return &fakeBrowser{
		replies: map[string][]string{
			"Page.getFrameTree": {`{"frameTree":{"frame":{"id":"frame-1"}}}`},
			"Page.printToPDF":   {`{"stream":"stream-1"}`},
			"IO.read": {
				`{"base64Encoded":true,"data":"` + base64.StdEncoding.EncodeToString([]byte("%PDF-")) + `","eof":false}`,
				`{"base64Encoded":false,"data":"1.4","eof":true}`,
			},
		},
		errs:   map[string]error{},
		params: map[string]any{},
	}
}

func (f *fakeBrowser) Execute(_ context.Context, method string, params, res any) error {
	f.calls = append(f.calls, method)
	f.params[method] = params
	if err := f.errs[method]; err != nil {
		return err
	}
	queue := f.replies[method]
	if len(queue) == 0 || res == nil {
		return nil
	}
	f.replies[method] = queue[1:]
	return json.Unmarshal([]byte(queue[0]), res)
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("client gone") }

type PrintSuite struct {
	suite.Suite
	browser *fakeBrowser
	chrome  chrome
	wsURL   string
	// events are sent to the page listener when it's set.
	events []any
}

func TestPrintSuite(t *testing.T) {
	suite.Run(t, new(PrintSuite))
}

func (s *PrintSuite) SetupTest() {
	s.browser = newFakeBrowser()
	s.wsURL = ""
	s.events = []any{&page.EventFrameNavigated{}, &page.EventLoadEventFired{}, &page.EventLoadEventFired{}}
	s.chrome = chrome{
		allocate: func(ctx context.Context, url string, _ ...chromedp.RemoteAllocatorOption) (context.Context, context.CancelFunc) {
			s.wsURL = url
			return ctx, func() {}
		},
		newTab: func(ctx context.Context, _ ...chromedp.ContextOption) (context.Context, context.CancelFunc) {
			return ctx, func() {}
		},
		listen: func(_ context.Context, fn func(any)) {
			for _, ev := range s.events {
				fn(ev)
			}
		},
		run: func(ctx context.Context, actions ...chromedp.Action) error {
			ctx = cdp.WithExecutor(ctx, s.browser)
			for _, a := range actions {
				if err := a.Do(ctx); err != nil {
					return err
				}
			}
			return nil
		},
		now:      func() time.Time { return time.Date(2026, 12, 16, 9, 30, 0, 0, time.UTC) },
		loadWait: time.Minute,
	}
}

func (s *PrintSuite) TestPrintsStreamedPDF() {
	var out bytes.Buffer
	err := s.chrome.print(context.Background(), "ws://127.0.0.1:1", "<p>hi</p>", &out)
	s.Require().NoError(err)
	s.Require().Equal("%PDF-1.4", out.String())
	s.Require().Equal("ws://127.0.0.1:1", s.wsURL)
	s.Require().Equal([]string{
		"Page.enable", "Emulation.setScriptExecutionDisabled", "Page.getFrameTree", "Page.setDocumentContent",
		"Page.printToPDF", "IO.read", "IO.read", "IO.close",
	}, s.browser.calls)

	content, _ := json.Marshal(s.browser.params["Page.setDocumentContent"])
	s.Require().JSONEq(`{"frameId":"frame-1","html":"<p>hi</p>"}`, string(content))
	scripts, _ := json.Marshal(s.browser.params["Emulation.setScriptExecutionDisabled"])
	s.Require().JSONEq(`{"value":true}`, string(scripts))

	printed, _ := json.Marshal(s.browser.params["Page.printToPDF"])
	var p page.PrintToPDFParams
	s.Require().NoError(json.Unmarshal(printed, &p))
	s.Require().True(p.DisplayHeaderFooter)
	s.Require().True(p.PrintBackground)
	s.Require().True(p.PreferCSSPageSize)
	s.Require().Equal(page.PrintToPDFTransferModeReturnAsStream, p.TransferMode)
	s.Require().Contains(p.HeaderTemplate, `class="title"`)
	s.Require().Contains(p.FooterTemplate, "<span>2026-12-16 09:30</span>")
	s.Require().Contains(p.FooterTemplate, `<span class="pageNumber"></span>/<span class="totalPages"></span>`)
}

func (s *PrintSuite) TestPrintsWithoutLoadEvent() {
	s.events = nil
	s.chrome.loadWait = time.Millisecond
	var out bytes.Buffer
	s.Require().NoError(s.chrome.print(context.Background(), "ws://x", "", &out))
	s.Require().Equal("%PDF-1.4", out.String())
}

func (s *PrintSuite) TestCancelledWhileLoading() {
	s.events = nil
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := s.chrome.print(ctx, "ws://x", "", &bytes.Buffer{})
	s.Require().ErrorIs(err, context.Canceled)
	s.Require().NotContains(s.browser.calls, "Page.printToPDF")
}

func (s *PrintSuite) TestFailures() {
	cases := []struct {
		name   string
		method string
		want   string
	}{
		{name: "frame tree", method: "Page.getFrameTree", want: "loading the page: boom"},
		{name: "set content", method: "Page.setDocumentContent", want: "loading the page: boom"},
		{name: "print", method: "Page.printToPDF", want: "printing: boom"},
		{name: "read", method: "IO.read", want: "reading the PDF: boom"},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			s.SetupTest()
			s.browser.errs[tc.method] = errors.New("boom")
			err := s.chrome.print(context.Background(), "ws://x", "", &bytes.Buffer{})
			s.Require().EqualError(err, tc.want)
		})
	}
}

func (s *PrintSuite) TestBadBase64() {
	s.browser.replies["IO.read"] = []string{`{"base64Encoded":true,"data":"!!","eof":true}`}
	err := s.chrome.print(context.Background(), "ws://x", "", &bytes.Buffer{})
	s.Require().ErrorContains(err, "decoding the PDF")
	s.Require().Equal("IO.close", s.browser.calls[len(s.browser.calls)-1])
}

func (s *PrintSuite) TestWriterFails() {
	err := s.chrome.print(context.Background(), "ws://x", "", failWriter{})
	s.Require().EqualError(err, "client gone")
	s.Require().Equal("IO.close", s.browser.calls[len(s.browser.calls)-1])
}

func TestDefaultChrome(t *testing.T) {
	c := defaultChrome()
	require.NotNil(t, c.allocate)
	require.NotNil(t, c.newTab)
	require.NotNil(t, c.listen)
	require.NotNil(t, c.run)
	require.NotNil(t, c.now)
	require.Equal(t, 10*time.Second, c.loadWait)
}

func TestDocument(t *testing.T) {
	doc := Document(`a<b>&"c"`, "<p>body</p>")
	require.True(t, strings.HasPrefix(doc, "<!doctype html>"))
	require.Contains(t, doc, "<title>a&lt;b&gt;&amp;&#34;c&#34;</title>")
	require.Contains(t, doc, "@page")
	require.True(t, strings.HasSuffix(doc, "<body><p>body</p></body></html>"))
}

func TestFooterTemplateEscapesDate(t *testing.T) {
	require.Contains(t, footerTemplate("<x>"), "<span>&lt;x&gt;</span>")
}
