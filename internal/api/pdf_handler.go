package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"path"
	"strings"
)

// PDFRenderer prints HTML to PDF, writing it to w as it's made.
type PDFRenderer interface {
	Render(ctx context.Context, title, body string, w io.Writer) error
}

// SetPDFRenderer configures the renderer behind POST /api/pdf.
func (s *Server) SetPDFRenderer(r PDFRenderer) {
	s.pdf = r
}

// pdfMaxBody caps the HTML sent to print; inline images count.
const pdfMaxBody = 32 << 20

// pdfRequest is POST /api/pdf's body: the rendered HTML to print and the
// name, without ".pdf", to save it as and title it with.
type pdfRequest struct {
	Name string `json:"name"`
	HTML string `json:"html"`
}

// handleExportPDF handles POST /api/pdf: it prints the HTML and streams the
// PDF back as a download.
func (s *Server) handleExportPDF(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, s.pdf, "PDF export not configured") {
		return
	}
	var req pdfRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, pdfMaxBody)).Decode(&req); err != nil {
		if _, tooBig := errors.AsType[*http.MaxBytesError](err); tooBig {
			http.Error(w, "document too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	name := pdfName(req.Name)
	out := &pdfResponse{w: w, rc: http.NewResponseController(w), filename: name + ".pdf"}
	if err := s.pdf.Render(r.Context(), name, req.HTML, out); err != nil {
		if out.started {
			// The headers are gone; the client sees a cut-off download.
			s.logger.Warn("PDF export failed mid-stream", "name", name, "error", err)
			return
		}
		s.logger.Error("PDF export failed", "name", name, "error", err)
		http.Error(w, err.Error(), http.StatusBadGateway)
	}
}

// pdfName is the file name a PDF is saved under, without its extension:
// the name sent, with no directory, or "document".
func pdfName(name string) string {
	name = strings.TrimSpace(path.Base(strings.ReplaceAll(name, `\`, "/")))
	if name == "" || name == "." || name == "/" || name == ".." {
		return "document"
	}
	return name
}

// pdfResponse sends the PDF on as it's written: the download's headers go
// with its first bytes, so a print failing before then can still answer
// with an error status.
type pdfResponse struct {
	w        http.ResponseWriter
	rc       *http.ResponseController
	filename string
	started  bool
}

func (p *pdfResponse) Write(b []byte) (int, error) {
	if !p.started {
		p.started = true
		h := p.w.Header()
		h.Set("Content-Type", "application/pdf")
		h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": p.filename}))
		h.Set("Cache-Control", "no-store")
		p.w.WriteHeader(http.StatusOK)
	}
	n, err := p.w.Write(b)
	if err != nil {
		return n, err
	}
	_ = p.rc.Flush()
	return n, nil
}
