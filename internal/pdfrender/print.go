package pdfrender

import (
	"context"
	"encoding/base64"
	"fmt"
	"html"
	"io"
	"sync"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	cdpio "github.com/chromedp/cdproto/io"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

// readChunk is how much of the PDF each IO.read asks Chrome for.
const readChunk = 1 << 16

// Chrome prints these in each page's margins, filling the spans by class:
// the document's title up top, "page/pages" bottom right. They take no
// styles from the page, hence their own font.
const (
	marginStyle    = `font: 8px -apple-system, BlinkMacSystemFont, "Segoe UI", Helvetica, Arial, sans-serif; color: #59636e; width: 100%; margin: 0 16mm; display: flex; justify-content: space-between;`
	headerTemplate = `<div style='` + marginStyle + `'><span class="title"></span></div>`
)

// footerTemplate puts date bottom left: the daemon's clock, since Chrome's
// own date span reads the sidecar's, which is in UTC.
func footerTemplate(date string) string {
	return `<div style='` + marginStyle + `'><span>` + html.EscapeString(date) +
		`</span><span><span class="pageNumber"></span>/<span class="totalPages"></span></span></div>`
}

// chrome holds the chromedp calls printing makes, so a test can stand in a
// fake browser for them.
type chrome struct {
	allocate func(context.Context, string, ...chromedp.RemoteAllocatorOption) (context.Context, context.CancelFunc)
	newTab   func(context.Context, ...chromedp.ContextOption) (context.Context, context.CancelFunc)
	listen   func(context.Context, func(any))
	run      func(context.Context, ...chromedp.Action) error
	now      func() time.Time
	// loadWait caps the wait for the page's load event; past it, the page
	// is printed as it stands.
	loadWait time.Duration
}

func defaultChrome() chrome {
	return chrome{
		allocate: chromedp.NewRemoteAllocator,
		newTab:   chromedp.NewContext,
		listen:   chromedp.ListenTarget,
		run:      chromedp.Run,
		now:      time.Now,
		loadWait: 10 * time.Second,
	}
}

// print loads doc into a new tab of the Chrome at wsURL, with scripts off,
// and writes the PDF to w as Chrome hands it over. The tab is closed after;
// the browser stays up.
func (c chrome) print(ctx context.Context, wsURL, doc string, w io.Writer) error {
	alloc, cancelAlloc := c.allocate(ctx, wsURL)
	defer cancelAlloc()
	tab, closeTab := c.newTab(alloc)
	defer closeTab()

	loaded := make(chan struct{})
	var once sync.Once
	c.listen(tab, func(ev any) {
		if _, ok := ev.(*page.EventLoadEventFired); ok {
			once.Do(func() { close(loaded) })
		}
	})
	setContent := chromedp.ActionFunc(func(ctx context.Context) error {
		tree, err := page.GetFrameTree().Do(ctx)
		if err != nil {
			return err
		}
		return page.SetDocumentContent(tree.Frame.ID, doc).Do(ctx)
	})
	if err := c.run(tab, page.Enable(), emulation.SetScriptExecutionDisabled(true), setContent); err != nil {
		return fmt.Errorf("loading the page: %w", err)
	}
	// Images are inline or blocked, so the load comes at once; the cap is
	// for a page that never reports one.
	select {
	case <-loaded:
	case <-time.After(c.loadWait):
	case <-ctx.Done():
		return ctx.Err()
	}
	date := c.now().Format("2006-01-02 15:04")
	return c.run(tab, chromedp.ActionFunc(func(ctx context.Context) error { return streamPDF(ctx, date, w) }))
}

// streamPDF prints the tab and copies the PDF to w a chunk at a time, so
// none of it waits whole in memory.
func streamPDF(ctx context.Context, date string, w io.Writer) error {
	_, stream, err := page.PrintToPDF().
		WithPrintBackground(true).
		WithPreferCSSPageSize(true).
		WithDisplayHeaderFooter(true).
		WithHeaderTemplate(headerTemplate).
		WithFooterTemplate(footerTemplate(date)).
		WithTransferMode(page.PrintToPDFTransferModeReturnAsStream).
		Do(ctx)
	if err != nil {
		return fmt.Errorf("printing: %w", err)
	}
	defer func() { _ = cdpio.Close(stream).Do(ctx) }()
	for {
		// IO.read's own Do drops whether the chunk is base64.
		var res cdpio.ReadReturns
		if err := cdp.Execute(ctx, cdpio.CommandRead, cdpio.Read(stream).WithSize(readChunk), &res); err != nil {
			return fmt.Errorf("reading the PDF: %w", err)
		}
		data := []byte(res.Data)
		if res.Base64encoded {
			if data, err = base64.StdEncoding.DecodeString(res.Data); err != nil {
				return fmt.Errorf("decoding the PDF: %w", err)
			}
		}
		if _, err := w.Write(data); err != nil {
			return err
		}
		if res.EOF {
			return nil
		}
	}
}
