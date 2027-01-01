package api

import (
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/radutopala/loop/internal/db"
)

type mockToolImages struct{ mock.Mock }

func (m *mockToolImages) Read(channelID, name string) ([]byte, string, error) {
	args := m.Called(channelID, name)
	return []byte(args.String(0)), args.String(1), args.Error(2)
}

func TestHandleToolImage(t *testing.T) {
	tests := []struct {
		name    string
		readErr error
		code    int
	}{
		{"found", nil, http.StatusOK},
		{"gone", fs.ErrNotExist, http.StatusNotFound},
		{"unreadable", errors.New("disk"), http.StatusInternalServerError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			images := new(mockToolImages)
			images.On("Read", "ch1", "a.png").Return("bytes", "image/png", tt.readErr)
			s := &Server{}
			WithToolImages(images)(s)
			mux := http.NewServeMux()
			mux.HandleFunc("GET /api/channels/{id}/tool-images/{name}", s.handleToolImage)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/channels/ch1/tool-images/a.png", nil))
			require.Equal(t, tt.code, rec.Code)
			images.AssertExpectations(t)
			if tt.readErr == nil {
				require.Equal(t, "bytes", rec.Body.String())
				require.Equal(t, "image/png", rec.Header().Get("Content-Type"))
				require.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))
				require.Contains(t, rec.Header().Get("Cache-Control"), "immutable")
			}
		})
	}
}

func TestHandleToolImageNotConfigured(t *testing.T) {
	rec := httptest.NewRecorder()
	(&Server{}).handleToolImage(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, http.StatusNotImplemented, rec.Code)
}

func TestTimelineItemImages(t *testing.T) {
	row := &db.Message{Kind: db.MessageKindToolResult, ToolUseID: "t1"}
	require.Nil(t, buildTimelineItem(row).Images)
	row.Tags = map[string]string{db.TagImages: "a.png,b.jpg"}
	require.Equal(t, []string{"a.png", "b.jpg"}, buildTimelineItem(row).Images)
}
