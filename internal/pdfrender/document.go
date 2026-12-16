// Package pdfrender turns rendered HTML into a PDF in a headless Chrome the
// daemon runs for it: a sidecar of its own, started on the first export and
// removed once idle, so no channel's browser is touched.
package pdfrender

import (
	_ "embed"
	"html"
)

//go:embed print.css
var printCSS string

// Document is body as a light, paged page titled title. body is HTML the
// caller has already sanitized; it's printed with scripts and the network
// off either way.
func Document(title, body string) string {
	return `<!doctype html><html><head><meta charset="utf-8"><title>` + html.EscapeString(title) +
		`</title><style>` + printCSS + `</style></head><body>` + body + `</body></html>`
}
