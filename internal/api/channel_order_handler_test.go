package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func (s *ServerSuite) TestSetChannelOrder() {
	tests := []struct {
		name     string
		body     string
		setup    func()
		withHub  bool
		wantCode int
	}{
		{
			name: "threads of a channel",
			body: `{"parent_id":"p","order":["b","a"]}`,
			setup: func() {
				s.store.On("SetChannelOrder", mock.Anything, "p", []string{"b", "a"}).Return(nil)
			},
			withHub:  true,
			wantCode: http.StatusNoContent,
		},
		{
			name: "top-level channels, no hub",
			body: `{"order":["c"]}`,
			setup: func() {
				s.store.On("SetChannelOrder", mock.Anything, "", []string{"c"}).Return(nil)
			},
			wantCode: http.StatusNoContent,
		},
		{name: "bad json", body: `{bad}`, wantCode: http.StatusBadRequest},
		{
			name: "store error",
			body: `{"order":["c"]}`,
			setup: func() {
				s.store.On("SetChannelOrder", mock.Anything, "", []string{"c"}).Return(errors.New("db error"))
			},
			wantCode: http.StatusInternalServerError,
		},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.SetupTest()
			if tt.setup != nil {
				tt.setup()
			}
			if tt.withHub {
				s.srv.eventsHub = NewEventsHub(testLogger())
			}
			rec := s.testRequest("PUT", "/api/channels/order", tt.body)
			require.Equal(s.T(), tt.wantCode, rec.Code, rec.Body.String())
			s.store.AssertExpectations(s.T())
		})
	}
}

func (s *ServerSuite) TestSetChannelOrderNotConfigured() {
	srv := NewServer(nil, nil, nil, nil, nil, testLogger())
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /api/channels/order", srv.handleSetChannelOrder)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("PUT", "/api/channels/order", strings.NewReader(`{"order":[]}`)))
	require.Equal(s.T(), http.StatusNotImplemented, rec.Code)
}
