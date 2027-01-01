package api

import (
	"errors"
	"io/fs"
	"net/http"
)

// ToolImageReader reads the images tools returned in a channel's chat.
type ToolImageReader interface {
	// Read returns a saved image and its media type, or fs.ErrNotExist.
	Read(channelID, name string) ([]byte, string, error)
}

// WithToolImages sets where the images tools returned are read from.
func WithToolImages(t ToolImageReader) Option {
	return func(s *Server) { s.toolImages = t }
}

// handleToolImage returns an image a tool returned, as a tool_result's
// images name it.
func (s *Server) handleToolImage(w http.ResponseWriter, r *http.Request) {
	if s.toolImages == nil {
		http.Error(w, "tool images not configured", http.StatusNotImplemented)
		return
	}
	img, mediaType, err := s.toolImages.Read(r.PathValue("id"), r.PathValue("name"))
	if errors.Is(err, fs.ErrNotExist) {
		http.Error(w, "image not found", http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, "failed to read image", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// The name is the content's hash, so it never changes.
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	_, _ = w.Write(img)
}
