package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/radutopala/loop/internal/container"
	"github.com/radutopala/loop/internal/db"
)

// mockContainerManager implements ContainerManager for testing.
type mockContainerManager struct {
	mock.Mock
	containers []*container.ContainerInfo
	byChannel  []*container.ContainerInfo
	runningIDs map[string]struct{}
}

func (m *mockContainerManager) List() []*container.ContainerInfo {
	return m.containers
}

func (m *mockContainerManager) ListByChannel(channelID string) []*container.ContainerInfo {
	out := []*container.ContainerInfo{}
	for _, info := range m.byChannel {
		if info.ChannelID == channelID {
			out = append(out, info)
		}
	}
	return out
}

func (m *mockContainerManager) Get(containerID string) *container.ContainerInfo {
	for _, info := range append(m.byChannel, m.containers...) {
		if info.ContainerID == containerID {
			return info
		}
	}
	return nil
}

func (m *mockContainerManager) RunningChannelIDs(context.Context) map[string]struct{} {
	return m.runningIDs
}

func (m *mockContainerManager) RemoveContainer(ctx context.Context, containerID string) error {
	return m.Called(ctx, containerID).Error(0)
}

func (m *mockContainerManager) ScheduleRemove(containerID string, delay time.Duration) {
	m.Called(containerID, delay)
}

func (m *mockContainerManager) Reclaim(containerID string) bool {
	return m.Called(containerID).Bool(0)
}

func (m *mockContainerManager) FindOrCreateShell(ctx context.Context, channelID, dirPath, parentDirPath string) (string, error) {
	args := m.Called(ctx, channelID, dirPath, parentDirPath)
	return args.String(0), args.Error(1)
}

func (s *ServerSuite) TestListContainersNotConfigured() {
	// containerRegistry is nil by default.
	rec := s.testRequest("GET", "/api/containers", "")
	require.Equal(s.T(), http.StatusServiceUnavailable, rec.Code)
}

func (s *ServerSuite) TestListContainersEmpty() {
	reg := container.NewRegistry(nil)
	s.srv.SetContainerRegistry(reg)

	rec := s.testRequest("GET", "/api/containers", "")
	require.Equal(s.T(), http.StatusOK, rec.Code)

	var result []*container.ContainerInfo
	err := json.Unmarshal(rec.Body.Bytes(), &result)
	require.NoError(s.T(), err)
	require.Empty(s.T(), result)
}

func (s *ServerSuite) TestListContainers() {
	s.store.On("GetChannel", mock.Anything, "ch-1").Return(&db.Channel{ChannelID: "ch-1", Name: "web"}, nil)
	reg := container.NewRegistry(nil)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	reg.SetTimeNow(func() time.Time { return now })
	s.srv.containerRegistry = reg

	reg.Register(&container.ContainerInfo{
		ContainerID:   "c1",
		ChannelID:     "ch-1",
		Type:          container.ContainerTypeAgent,
		ContainerName: "loop-test-abc",
	})
	reg.Register(&container.ContainerInfo{
		ContainerID: "c2",
		ChannelID:   "ch-1",
		Type:        container.ContainerTypeShell,
	})

	rec := s.testRequest("GET", "/api/containers", "")
	require.Equal(s.T(), http.StatusOK, rec.Code)

	var result []*container.ContainerInfo
	err := json.Unmarshal(rec.Body.Bytes(), &result)
	require.NoError(s.T(), err)
	require.Len(s.T(), result, 2)
}

func (s *ServerSuite) TestListContainersNamesTheirSession() {
	tests := []struct {
		name     string
		channel  *db.Channel
		err      error
		wantName string
		wantOpen string
	}{
		{name: "thread", channel: &db.Channel{ChannelID: "ch-1", ParentID: "p", Name: "Login fix"}, wantName: "Login fix", wantOpen: "ch-1"},
		{name: "side chat opens its parent", channel: &db.Channel{ChannelID: "ch-1", ParentID: "p", Name: "Side", Kind: db.ChannelKindSide}, wantName: "Side", wantOpen: "p"},
		{name: "learn pass opens its parent", channel: &db.Channel{ChannelID: "ch-1", ParentID: "p", Name: "learn: web", Kind: db.ChannelKindLearn}, wantName: "learn: web", wantOpen: "p"},
		{name: "deleted session"},
		{name: "unreadable session", err: errors.New("db down")},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.SetupTest()
			reg := container.NewRegistry(nil)
			s.srv.containerRegistry = reg
			reg.Register(&container.ContainerInfo{ContainerID: "c1", ChannelID: "ch-1"})
			reg.Register(&container.ContainerInfo{ContainerID: "c2", ChannelID: "ch-1"})
			s.store.On("GetChannel", mock.Anything, "ch-1").Return(tt.channel, tt.err).Once()

			rec := s.testRequest("GET", "/api/containers", "")
			require.Equal(s.T(), http.StatusOK, rec.Code)
			var got []containerResponse
			require.NoError(s.T(), json.Unmarshal(rec.Body.Bytes(), &got))
			require.Len(s.T(), got, 2)
			for _, c := range got {
				require.Equal(s.T(), "ch-1", c.ChannelID)
				require.Equal(s.T(), tt.wantName, c.ChannelName)
				require.Equal(s.T(), tt.wantOpen, c.OpenChannelID)
			}
			s.store.AssertExpectations(s.T())
		})
	}
}
