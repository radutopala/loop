package container

import (
	"context"
	"errors"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	"github.com/radutopala/loop/internal/events"
	"github.com/radutopala/loop/internal/testutil"
)

// MockImageBroadcaster implements ImageBroadcaster for testing.
type MockImageBroadcaster struct {
	mock.Mock
}

func (m *MockImageBroadcaster) BroadcastImageBuildStatus(data events.ImageBuildStatusData) {
	m.Called(data)
}

func (m *MockImageBroadcaster) BroadcastImageUpdateAvailable(data events.ImageUpdateAvailableData) {
	m.Called(data)
}

// LifecycleSuite tests ImageLifecycleManager.
type LifecycleSuite struct {
	suite.Suite
	client      *MockDockerClient
	sys         *testutil.MockSystem
	broadcaster *MockImageBroadcaster

	containerDir string
	imageName    string
	loopVersion  string
}

func TestLifecycleSuite(t *testing.T) {
	suite.Run(t, new(LifecycleSuite))
}

func (s *LifecycleSuite) SetupTest() {
	s.client = new(MockDockerClient)
	s.client.On("ImageEnv", mock.Anything, mock.Anything).Maybe().Return(nil, nil)
	s.sys = new(testutil.MockSystem)
	s.broadcaster = new(MockImageBroadcaster)
	s.containerDir = "/tmp/container"
	s.imageName = "loop-agent:latest"
	s.loopVersion = "1.0.0"
}

// newManager creates a lifecycle manager for tests with standard defaults.
// It sets up the sys mock to return a home dir and no versions file.
func (s *LifecycleSuite) newManager(latestClaudeVersion func() string) *ImageLifecycleManager {
	s.sys.On("UserHomeDir").Return("/home/test", nil).Maybe()
	s.sys.On("ReadFile", "/home/test/.loop/image-versions.json").Return(nil, os.ErrNotExist).Maybe()
	return NewImageLifecycleManager(
		s.client, s.broadcaster, s.sys, nil,
		s.containerDir, s.imageName, s.loopVersion,
		latestClaudeVersion,
	)
}

// expectImageClaudeVersion makes the image on disk report claudeVersion, which
// is where CheckClaudeUpdate reads the installed version from.
func (s *LifecycleSuite) expectImageClaudeVersion(claudeVersion string) {
	s.client.On("ImageInspectLabels", mock.Anything, s.imageName).Return(map[string]string{
		"loop.version":        s.loopVersion,
		"loop.claude_version": claudeVersion,
	}, nil).Maybe()
}

// expectUninspectableImage makes image inspection fail, which is what sends
// CheckClaudeUpdate to the version recorded by the last build in this process.
func (s *LifecycleSuite) expectUninspectableImage() {
	s.client.On("ImageInspectLabels", mock.Anything, s.imageName).
		Return(map[string]string(nil), errors.New("no such image")).Maybe()
}

// --- NewImageLifecycleManager ---

func (s *LifecycleSuite) TestNewImageLifecycleManager_DefaultState() {
	m := s.newManager(func() string { return "" })

	require.Equal(s.T(), "idle", m.Status().State)
	require.Equal(s.T(), s.containerDir, m.containerDir)
	require.Equal(s.T(), s.imageName, m.imageName)
	require.Equal(s.T(), s.loopVersion, m.loopVersion)
	require.NotNil(s.T(), m.logger)
}

func (s *LifecycleSuite) TestNewImageLifecycleManager_NilLogger() {
	s.sys.On("UserHomeDir").Return("/home/test", nil).Maybe()
	s.sys.On("ReadFile", "/home/test/.loop/image-versions.json").Return(nil, os.ErrNotExist).Maybe()

	m := NewImageLifecycleManager(
		s.client, s.broadcaster, s.sys, nil,
		s.containerDir, s.imageName, s.loopVersion,
		func() string { return "" },
	)
	require.NotNil(s.T(), m.logger, "nil logger should be replaced with discard logger")
}

// --- Status ---

func (s *LifecycleSuite) TestStatus_ReturnsCurrentState() {
	m := s.newManager(func() string { return "" })

	require.Equal(s.T(), "idle", m.Status().State)

	m.mu.Lock()
	m.status = ImageBuildStatus{State: "building", Phase: "removing"}
	m.mu.Unlock()

	st := m.Status()
	require.Equal(s.T(), "building", st.State)
	require.Equal(s.T(), "removing", st.Phase)
}

// --- Versions ---

func (s *LifecycleSuite) TestVersions_ReadsFromLabelsWithBuiltAt() {
	m := s.newManager(func() string { return "" })

	s.client.On("ImageInspectLabels", mock.Anything, s.imageName).Return(map[string]string{
		"loop.version":        "3.0.0",
		"loop.claude_version": "5.0.0",
		"loop.built_at":       "2026-03-28T10:00:00Z",
	}, nil)

	v := m.Versions()
	require.Equal(s.T(), "3.0.0", v.LoopVersion)
	require.Equal(s.T(), "5.0.0", v.ClaudeVersion)
	require.Equal(s.T(), 2026, v.BuiltAt.Year())
}

func (s *LifecycleSuite) TestVersions_ReadsFromLabels() {
	m := s.newManager(func() string { return "" })

	s.client.On("ImageInspectLabels", mock.Anything, s.imageName).Return(map[string]string{
		"loop.version":        "3.0.0",
		"loop.claude_version": "5.0.0",
	}, nil)

	v := m.Versions()
	require.Equal(s.T(), "3.0.0", v.LoopVersion)
	require.Equal(s.T(), "5.0.0", v.ClaudeVersion)
}

func (s *LifecycleSuite) TestVersions_InspectLabelsError_FallsBackToCached() {
	m := s.newManager(func() string { return "" })
	m.mu.Lock()
	m.versions = ImageVersions{LoopVersion: "1.0.0", ClaudeVersion: "2.0.0"}
	m.mu.Unlock()

	s.client.On("ImageInspectLabels", mock.Anything, s.imageName).Return(nil, errors.New("inspect failed"))

	v := m.Versions()
	require.Equal(s.T(), "1.0.0", v.LoopVersion)
	require.Equal(s.T(), "2.0.0", v.ClaudeVersion)
}

func (s *LifecycleSuite) TestVersions_InspectLabelsNilMap_FallsBackToCached() {
	m := s.newManager(func() string { return "" })

	s.client.On("ImageInspectLabels", mock.Anything, s.imageName).Return(nil, nil)

	v := m.Versions()
	require.Empty(s.T(), v.LoopVersion)
}

// --- RemoveImage ---

func (s *LifecycleSuite) TestRemoveImage_Success() {
	m := s.newManager(func() string { return "" })

	s.client.On("RemoveImageAndContainers", mock.Anything, s.imageName).Return(nil)

	err := m.RemoveImage(context.Background())
	require.NoError(s.T(), err)
	s.client.AssertCalled(s.T(), "RemoveImageAndContainers", mock.Anything, s.imageName)
}

func (s *LifecycleSuite) TestRemoveImage_Error() {
	m := s.newManager(func() string { return "" })

	s.client.On("RemoveImageAndContainers", mock.Anything, s.imageName).Return(errors.New("remove failed"))

	err := m.RemoveImage(context.Background())
	require.EqualError(s.T(), err, "remove failed")
}

func (s *LifecycleSuite) TestRemoveImage_UnregistersContainers() {
	m := s.newManager(func() string { return "" })

	reg := NewRegistry(nil)
	reg.Register(&ContainerInfo{ContainerID: "c1", ChannelID: "ch-1", Type: ContainerTypeAgent})
	reg.Register(&ContainerInfo{ContainerID: "c2", ChannelID: "ch-2", Type: ContainerTypeShell})
	reg.Register(&ContainerInfo{ContainerID: "p1", ChannelID: "ch-1", Type: ContainerTypePlugin})
	m.SetContainerRegistry(reg)

	s.client.On("RemoveImageAndContainers", mock.Anything, s.imageName).Return(nil)

	err := m.RemoveImage(context.Background())
	require.NoError(s.T(), err)

	// Only the plugin container, which runs another image, stays registered.
	list := reg.List()
	require.Len(s.T(), list, 1)
	require.Equal(s.T(), "p1", list[0].ContainerID)
}

func (s *LifecycleSuite) TestRemoveImage_ErrorDoesNotUnregister() {
	m := s.newManager(func() string { return "" })

	reg := NewRegistry(nil)
	reg.Register(&ContainerInfo{ContainerID: "c1", ChannelID: "ch-1", Type: ContainerTypeAgent})
	m.SetContainerRegistry(reg)

	s.client.On("RemoveImageAndContainers", mock.Anything, s.imageName).Return(errors.New("fail"))

	err := m.RemoveImage(context.Background())
	require.Error(s.T(), err)

	// Registry should still have entries — removal failed.
	require.Len(s.T(), reg.List(), 1)
}

func (s *LifecycleSuite) TestSetContainerRegistry() {
	m := s.newManager(func() string { return "" })
	require.Nil(s.T(), m.registry)

	reg := NewRegistry(nil)
	m.SetContainerRegistry(reg)
	require.NotNil(s.T(), m.registry)
}

// --- Rebuild ---

func (s *LifecycleSuite) TestRebuild_AlreadyBuilding() {
	m := s.newManager(func() string { return "" })
	m.mu.Lock()
	m.status = ImageBuildStatus{State: "building"}
	m.mu.Unlock()

	err := m.Rebuild(context.Background())
	require.EqualError(s.T(), err, "build already in progress")
}

func (s *LifecycleSuite) TestRebuild_StartsAsyncBuild() {
	m := s.newManager(func() string { return "" })

	// Set up all mocks needed by doRebuild.
	s.client.On("RemoveImageAndContainers", mock.Anything, s.imageName).Return(nil)
	// Hold the build until "building" is observed, so the async goroutine
	// can't finish before the status is read.
	release := make(chan struct{})
	s.client.On("ImageBuild", mock.Anything, s.containerDir, s.imageName).
		Run(func(mock.Arguments) { <-release }).Return(nil)
	s.client.On("ImageInspectLabels", mock.Anything, s.imageName).Return(map[string]string{
		"loop.version":        "1.0.0",
		"loop.claude_version": "2.0.0",
	}, nil)
	s.sys.On("WriteFile", "/home/test/.loop/image-versions.json", mock.Anything, os.FileMode(0o644)).Return(nil)
	s.broadcaster.On("BroadcastImageBuildStatus", mock.Anything).Return()

	err := m.Rebuild(context.Background())
	require.NoError(s.T(), err)

	// The status should be "building" immediately after Rebuild returns.
	st := m.Status()
	require.Equal(s.T(), "building", st.State)
	close(release)

	// Wait for the async goroutine to finish.
	require.Eventually(s.T(), func() bool {
		return m.Status().State == "completed"
	}, 2*time.Second, 10*time.Millisecond)
}

// --- doRebuild ---

func (s *LifecycleSuite) TestDoRebuild_BuildFailure() {
	m := s.newManager(func() string { return "" })
	m.mu.Lock()
	m.status = ImageBuildStatus{State: "building", Phase: "building"}
	m.mu.Unlock()

	s.client.On("ImageBuild", mock.Anything, s.containerDir, s.imageName).Return(errors.New("build exploded"))
	s.broadcaster.On("BroadcastImageBuildStatus", mock.Anything).Return()

	m.doRebuild(context.Background(), func() {}, func() {})

	st := m.Status()
	require.Equal(s.T(), "failed", st.State)
	require.Equal(s.T(), "build exploded", st.Error)
}

func (s *LifecycleSuite) TestDoRebuild_Success_WithLabels() {
	m := s.newManager(func() string { return "" })
	m.mu.Lock()
	m.status = ImageBuildStatus{State: "building", Phase: "building"}
	m.mu.Unlock()

	s.client.On("ImageBuild", mock.Anything, s.containerDir, s.imageName).Return(nil)
	s.client.On("ImageInspectLabels", mock.Anything, s.imageName).Return(map[string]string{
		"loop.version":        "1.1.0",
		"loop.claude_version": "3.0.0",
	}, nil)
	s.sys.On("WriteFile", "/home/test/.loop/image-versions.json", mock.Anything, os.FileMode(0o644)).Return(nil)
	s.broadcaster.On("BroadcastImageBuildStatus", mock.Anything).Return()

	m.doRebuild(context.Background(), func() {}, func() {})

	st := m.Status()
	require.Equal(s.T(), "completed", st.State)
	require.Equal(s.T(), "1.1.0", m.Versions().LoopVersion)
	require.Equal(s.T(), "3.0.0", m.Versions().ClaudeVersion)
}

func (s *LifecycleSuite) TestDoRebuild_ClearsPendingUpdate() {
	m := s.newManager(func() string { return "3.0.0" })
	m.mu.Lock()
	m.updateAvailable = &events.ImageUpdateAvailableData{
		CurrentVersion: "2.0.0",
		LatestVersion:  "3.0.0",
		Component:      "claude_code",
	}
	m.mu.Unlock()

	s.client.On("ImageBuild", mock.Anything, s.containerDir, s.imageName).Return(nil)
	s.expectImageClaudeVersion("3.0.0")
	s.broadcaster.On("BroadcastImageBuildStatus", mock.Anything).Return()
	s.broadcaster.On("BroadcastImageUpdateAvailable", mock.Anything).Return()

	m.doRebuild(context.Background(), func() {}, func() {})

	// The build answered the pending prompt, so the recheck runs immediately
	// instead of leaving the banner up until the next half-hourly tick.
	require.Nil(s.T(), m.UpdateAvailable())
	s.broadcaster.AssertCalled(s.T(), "BroadcastImageUpdateAvailable", events.ImageUpdateAvailableData{
		Component: "claude_code",
	})
}

func (s *LifecycleSuite) TestDoRebuild_Success_LabelInspectFails() {
	m := s.newManager(func() string { return "" })
	m.mu.Lock()
	m.status = ImageBuildStatus{State: "building", Phase: "building"}
	m.mu.Unlock()

	s.client.On("ImageBuild", mock.Anything, s.containerDir, s.imageName).Return(nil)
	s.client.On("ImageInspectLabels", mock.Anything, s.imageName).Return(nil, errors.New("inspect fail"))
	s.sys.On("WriteFile", "/home/test/.loop/image-versions.json", mock.Anything, os.FileMode(0o644)).Return(nil)
	s.broadcaster.On("BroadcastImageBuildStatus", mock.Anything).Return()

	m.doRebuild(context.Background(), func() {}, func() {})

	st := m.Status()
	require.Equal(s.T(), "completed", st.State)
	v := m.Versions()
	require.Equal(s.T(), s.loopVersion, v.LoopVersion)
	require.Equal(s.T(), "unknown", v.ClaudeVersion)
}

func (s *LifecycleSuite) TestDoRebuild_Success_LabelInspectNilMap() {
	m := s.newManager(func() string { return "" })
	m.mu.Lock()
	m.status = ImageBuildStatus{State: "building", Phase: "building"}
	m.mu.Unlock()

	s.client.On("ImageBuild", mock.Anything, s.containerDir, s.imageName).Return(nil)
	// nil labels, nil error — should fall back to loopVersion/unknown
	s.client.On("ImageInspectLabels", mock.Anything, s.imageName).Return(nil, nil)
	s.sys.On("WriteFile", "/home/test/.loop/image-versions.json", mock.Anything, os.FileMode(0o644)).Return(nil)
	s.broadcaster.On("BroadcastImageBuildStatus", mock.Anything).Return()

	m.doRebuild(context.Background(), func() {}, func() {})

	st := m.Status()
	require.Equal(s.T(), "completed", st.State)
	v := m.Versions()
	require.Equal(s.T(), s.loopVersion, v.LoopVersion)
	require.Equal(s.T(), "unknown", v.ClaudeVersion)
}

func (s *LifecycleSuite) TestDoRebuild_BroadcastStatusSequence() {
	m := s.newManager(func() string { return "" })
	m.mu.Lock()
	m.status = ImageBuildStatus{State: "building", Phase: "building"}
	m.mu.Unlock()

	s.client.On("ImageBuild", mock.Anything, s.containerDir, s.imageName).Return(nil)
	s.client.On("ImageInspectLabels", mock.Anything, s.imageName).Return(map[string]string{
		"loop.version":        "1.0.0",
		"loop.claude_version": "2.0.0",
	}, nil)
	s.sys.On("WriteFile", "/home/test/.loop/image-versions.json", mock.Anything, os.FileMode(0o644)).Return(nil)

	var statusCalls []events.ImageBuildStatusData
	s.broadcaster.On("BroadcastImageBuildStatus", mock.Anything).Run(func(args mock.Arguments) {
		statusCalls = append(statusCalls, args.Get(0).(events.ImageBuildStatusData))
	}).Return()

	m.doRebuild(context.Background(), func() {}, func() {})

	// Should broadcast "completed" after successful build.
	require.Len(s.T(), statusCalls, 1)
	require.Equal(s.T(), "completed", statusCalls[0].State)
}

func (s *LifecycleSuite) TestDoRebuild_BuildFailed_BroadcastStatusSequence() {
	m := s.newManager(func() string { return "" })
	m.mu.Lock()
	m.status = ImageBuildStatus{State: "building", Phase: "building"}
	m.mu.Unlock()

	s.client.On("ImageBuild", mock.Anything, s.containerDir, s.imageName).Return(errors.New("build err"))

	var statusCalls []events.ImageBuildStatusData
	s.broadcaster.On("BroadcastImageBuildStatus", mock.Anything).Run(func(args mock.Arguments) {
		statusCalls = append(statusCalls, args.Get(0).(events.ImageBuildStatusData))
	}).Return()

	m.doRebuild(context.Background(), func() {}, func() {})

	// Should broadcast "failed" after build error.
	require.Len(s.T(), statusCalls, 1)
	require.Equal(s.T(), "failed", statusCalls[0].State)
	require.Equal(s.T(), "build err", statusCalls[0].Error)
}

func (s *LifecycleSuite) TestDoRebuild_NilBroadcaster() {
	s.sys.On("UserHomeDir").Return("/home/test", nil).Maybe()
	s.sys.On("ReadFile", "/home/test/.loop/image-versions.json").Return(nil, os.ErrNotExist).Maybe()

	m := NewImageLifecycleManager(
		s.client, nil, s.sys, nil,
		s.containerDir, s.imageName, s.loopVersion,
		func() string { return "" },
	)
	m.mu.Lock()
	m.status = ImageBuildStatus{State: "building", Phase: "building"}
	m.mu.Unlock()

	s.client.On("ImageBuild", mock.Anything, s.containerDir, s.imageName).Return(nil)
	s.client.On("ImageInspectLabels", mock.Anything, s.imageName).Return(map[string]string{
		"loop.version":        "1.0.0",
		"loop.claude_version": "2.0.0",
	}, nil)
	s.sys.On("WriteFile", "/home/test/.loop/image-versions.json", mock.Anything, os.FileMode(0o644)).Return(nil)

	// Should not panic with nil broadcaster.
	m.doRebuild(context.Background(), func() {}, func() {})
	require.Equal(s.T(), "completed", m.Status().State)
}

// --- CheckClaudeUpdate ---

func (s *LifecycleSuite) TestCheckClaudeUpdate_CurrentEqualsLatest() {
	m := s.newManager(func() string { return "2.0.0" })
	s.expectImageClaudeVersion("2.0.0")

	latest, available := m.CheckClaudeUpdate()
	require.False(s.T(), available)
	require.Empty(s.T(), latest)
}

func (s *LifecycleSuite) TestCheckClaudeUpdate_EmptyLatest() {
	m := s.newManager(func() string { return "" })
	s.expectImageClaudeVersion("2.0.0")

	latest, available := m.CheckClaudeUpdate()
	require.False(s.T(), available)
	require.Empty(s.T(), latest)
}

func (s *LifecycleSuite) TestCheckClaudeUpdate_LatestTooLong() {
	longVersion := "123456789012345678901" // 21 chars > 20
	m := s.newManager(func() string { return longVersion })
	s.expectImageClaudeVersion("2.0.0")

	latest, available := m.CheckClaudeUpdate()
	require.False(s.T(), available)
	require.Empty(s.T(), latest)
}

func (s *LifecycleSuite) TestCheckClaudeUpdate_LatestExactly20Chars() {
	version20 := "12345678901234567890" // exactly 20 chars
	m := s.newManager(func() string { return version20 })
	s.expectImageClaudeVersion("2.0.0")

	latest, available := m.CheckClaudeUpdate()
	require.True(s.T(), available)
	require.Equal(s.T(), version20, latest)
}

func (s *LifecycleSuite) TestCheckClaudeUpdate_EmptyCurrent() {
	m := s.newManager(func() string { return "3.0.0" })
	s.expectImageClaudeVersion("")

	latest, available := m.CheckClaudeUpdate()
	require.False(s.T(), available)
	require.Empty(s.T(), latest)
}

func (s *LifecycleSuite) TestCheckClaudeUpdate_UpdateAvailable() {
	m := s.newManager(func() string { return "3.0.0" })
	s.expectImageClaudeVersion("2.0.0")

	latest, available := m.CheckClaudeUpdate()
	require.True(s.T(), available)
	require.Equal(s.T(), "3.0.0", latest)
}

// --- RunUpdateChecker ---

func (s *LifecycleSuite) TestCheckClaudeUpdate_UninspectableImageUsesLastBuild() {
	m := s.newManager(func() string { return "3.0.0" })
	s.expectUninspectableImage()
	m.mu.Lock()
	m.versions.ClaudeVersion = "2.0.0"
	m.mu.Unlock()

	latest, available := m.CheckClaudeUpdate()

	require.True(s.T(), available)
	require.Equal(s.T(), "3.0.0", latest)
}

func (s *LifecycleSuite) TestRunUpdateChecker_CancelledContext() {
	m := s.newManager(func() string { return "" })

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Cancel immediately.

	done := make(chan struct{})
	go func() {
		m.RunUpdateChecker(ctx, 1*time.Hour)
		close(done)
	}()

	select {
	case <-done:
		// Good, it returned.
	case <-time.After(2 * time.Second):
		s.T().Fatal("RunUpdateChecker did not return after context cancellation")
	}
}

func (s *LifecycleSuite) TestRunUpdateChecker_ChecksAtStartup() {
	var called atomic.Bool
	m := s.newManager(func() string { return "3.0.0" })
	s.expectImageClaudeVersion("2.0.0")

	s.broadcaster.On("BroadcastImageUpdateAvailable", mock.Anything).Run(func(_ mock.Arguments) {
		called.Store(true)
	}).Return()

	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan struct{})
	go func() {
		m.RunUpdateChecker(ctx, 1*time.Hour)
		close(done)
	}()

	// Wait for the startup check to fire.
	require.Eventually(s.T(), called.Load, 2*time.Second, 10*time.Millisecond)

	cancel()
	<-done

	s.broadcaster.AssertCalled(s.T(), "BroadcastImageUpdateAvailable", events.ImageUpdateAvailableData{
		CurrentVersion: "2.0.0",
		LatestVersion:  "3.0.0",
		Component:      "claude_code",
	})
}

func (s *LifecycleSuite) TestRunUpdateChecker_TickerFires() {
	var callCount atomic.Int32
	m := s.newManager(func() string {
		callCount.Add(1)
		return "3.0.0"
	})
	s.expectImageClaudeVersion("2.0.0")

	s.broadcaster.On("BroadcastImageUpdateAvailable", mock.Anything).Return()

	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan struct{})
	go func() {
		m.RunUpdateChecker(ctx, 10*time.Millisecond) // very short interval
		close(done)
	}()

	// Wait until latestClaudeVersion has been called at least twice
	// (once at startup, once from the ticker).
	require.Eventually(s.T(), func() bool {
		return callCount.Load() >= 2
	}, 2*time.Second, 5*time.Millisecond)

	cancel()
	<-done
}

// --- checkAndBroadcast ---

func (s *LifecycleSuite) TestCheckAndBroadcast_UpdateAvailable() {
	m := s.newManager(func() string { return "3.0.0" })
	s.expectImageClaudeVersion("2.0.0")

	s.broadcaster.On("BroadcastImageUpdateAvailable", mock.Anything).Return()

	m.checkAndBroadcast()

	s.broadcaster.AssertCalled(s.T(), "BroadcastImageUpdateAvailable", events.ImageUpdateAvailableData{
		CurrentVersion: "2.0.0",
		LatestVersion:  "3.0.0",
		Component:      "claude_code",
	})

	// UpdateAvailable should be cached.
	ua := m.UpdateAvailable()
	require.NotNil(s.T(), ua)
	require.Equal(s.T(), "3.0.0", ua.LatestVersion)
}

func (s *LifecycleSuite) TestCheckAndBroadcast_NoUpdateAvailable() {
	m := s.newManager(func() string { return "2.0.0" })
	s.expectImageClaudeVersion("2.0.0")

	m.checkAndBroadcast()

	s.broadcaster.AssertNotCalled(s.T(), "BroadcastImageUpdateAvailable", mock.Anything)
}

func (s *LifecycleSuite) TestCheckAndBroadcast_NilBroadcaster() {
	s.sys.On("UserHomeDir").Return("/home/test", nil).Maybe()
	s.sys.On("ReadFile", "/home/test/.loop/image-versions.json").Return(nil, os.ErrNotExist).Maybe()

	m := NewImageLifecycleManager(
		s.client, nil, s.sys, nil,
		s.containerDir, s.imageName, s.loopVersion,
		func() string { return "3.0.0" },
	)
	s.expectImageClaudeVersion("2.0.0")

	// Should not panic with nil broadcaster.
	m.checkAndBroadcast()
}

func (s *LifecycleSuite) TestCheckAndBroadcast_ClearsPendingUpdate() {
	m := s.newManager(func() string { return "2.0.0" })
	s.expectImageClaudeVersion("2.0.0")
	m.mu.Lock()
	m.updateAvailable = &events.ImageUpdateAvailableData{
		CurrentVersion: "1.0.0",
		LatestVersion:  "2.0.0",
		Component:      "claude_code",
	}
	m.mu.Unlock()

	s.broadcaster.On("BroadcastImageUpdateAvailable", mock.Anything).Return()

	m.checkAndBroadcast()

	// An empty latest_version tells subscribers the pending prompt is gone;
	// without it the banner outlives the rebuild that satisfied it.
	s.broadcaster.AssertCalled(s.T(), "BroadcastImageUpdateAvailable", events.ImageUpdateAvailableData{
		Component: "claude_code",
	})
	require.Nil(s.T(), m.UpdateAvailable())
}

func (s *LifecycleSuite) TestCheckAndBroadcast_ClearsPendingUpdateNilBroadcaster() {
	s.sys.On("UserHomeDir").Return("/home/test", nil).Maybe()
	s.sys.On("ReadFile", "/home/test/.loop/image-versions.json").Return(nil, os.ErrNotExist).Maybe()

	m := NewImageLifecycleManager(
		s.client, nil, s.sys, nil,
		s.containerDir, s.imageName, s.loopVersion,
		func() string { return "2.0.0" },
	)
	s.expectImageClaudeVersion("2.0.0")
	m.mu.Lock()
	m.updateAvailable = &events.ImageUpdateAvailableData{LatestVersion: "2.0.0"}
	m.mu.Unlock()

	// Should not panic with nil broadcaster.
	m.checkAndBroadcast()

	require.Nil(s.T(), m.UpdateAvailable())
}

// --- broadcastStatus ---

func (s *LifecycleSuite) TestBroadcastStatus_NilBroadcaster() {
	s.sys.On("UserHomeDir").Return("/home/test", nil).Maybe()
	s.sys.On("ReadFile", "/home/test/.loop/image-versions.json").Return(nil, os.ErrNotExist).Maybe()

	m := NewImageLifecycleManager(
		s.client, nil, s.sys, nil,
		s.containerDir, s.imageName, s.loopVersion,
		func() string { return "" },
	)

	// Should not panic.
	m.broadcastStatus()
}

func (s *LifecycleSuite) TestSetStatus() {
	m := s.newManager(func() string { return "" })
	s.broadcaster.On("BroadcastImageBuildStatus", events.ImageBuildStatusData{State: "building", Phase: "pulling"}).Return().Once()
	m.SetStatus(ImageBuildStatus{State: "building", Phase: "pulling"})
	s.broadcaster.AssertExpectations(s.T())

	m.mu.Lock()
	require.Equal(s.T(), "building", m.status.State)
	require.Equal(s.T(), "pulling", m.status.Phase)
	m.mu.Unlock()
}

func (s *LifecycleSuite) TestBroadcastStatus_WithBroadcaster() {
	m := s.newManager(func() string { return "" })
	m.mu.Lock()
	m.status = ImageBuildStatus{State: "building", Phase: "removing"}
	m.mu.Unlock()

	s.broadcaster.On("BroadcastImageBuildStatus", events.ImageBuildStatusData{
		State: "building",
		Phase: "removing",
	}).Return()

	m.broadcastStatus()

	s.broadcaster.AssertCalled(s.T(), "BroadcastImageBuildStatus", events.ImageBuildStatusData{
		State: "building",
		Phase: "removing",
	})
}

func (s *LifecycleSuite) TestRebuildChildrenNilRebuilderHandsOff() {
	m := s.newManager(nil)
	handedOff := false
	m.RebuildChildren(context.Background(), func() { handedOff = true })
	require.True(s.T(), handedOff)
}

func (s *LifecycleSuite) TestRebuildChildrenInvokesWiredRebuilder() {
	m := s.newManager(nil)
	handedOff := false
	m.SetChildRebuilder(func(_ context.Context, handoff func()) { handoff() })
	m.RebuildChildren(context.Background(), func() { handedOff = true })
	require.True(s.T(), handedOff)
}

// --- sidecar rebuild ---

func (s *LifecycleSuite) TestDoRebuild_RebuildsSidecar() {
	m := s.newManager(func() string { return "" })
	m.mu.Lock()
	m.status = ImageBuildStatus{State: "building", Phase: "building"}
	m.mu.Unlock()

	var phaseDuringBuild string
	m.SetSidecarRebuilder("loop-chrome:latest", func(context.Context) error {
		phaseDuringBuild = m.Status().Phase
		return nil
	})

	s.client.On("ImageBuild", mock.Anything, s.containerDir, s.imageName).Return(nil)
	s.client.On("ImageInspectLabels", mock.Anything, s.imageName).Return(map[string]string{}, nil)
	s.sys.On("WriteFile", "/home/test/.loop/image-versions.json", mock.Anything, os.FileMode(0o644)).Return(nil)
	s.broadcaster.On("BroadcastImageBuildStatus", mock.Anything).Return()

	m.doRebuild(context.Background(), func() {}, func() {})

	require.Equal(s.T(), "browser", phaseDuringBuild, "the UI should be told the sidecar is what is building")
	require.Equal(s.T(), "completed", m.Status().State)
}

func (s *LifecycleSuite) TestDoRebuild_SidecarFailureFailsTheBuild() {
	m := s.newManager(func() string { return "" })
	m.mu.Lock()
	m.status = ImageBuildStatus{State: "building", Phase: "building"}
	m.mu.Unlock()
	m.SetSidecarRebuilder("loop-chrome:latest", func(context.Context) error { return errors.New("no chromium for you") })

	s.client.On("ImageBuild", mock.Anything, s.containerDir, s.imageName).Return(nil)
	s.broadcaster.On("BroadcastImageBuildStatus", mock.Anything).Return()

	m.doRebuild(context.Background(), func() {}, func() {})

	st := m.Status()
	require.Equal(s.T(), "failed", st.State)
	require.Equal(s.T(), "no chromium for you", st.Error)
	s.client.AssertNotCalled(s.T(), "ImageInspectLabels", mock.Anything, mock.Anything)
}

// A manager with no sidecar wired is the daemon before the browser feature is
// configured, and must rebuild the agent image exactly as it always did.
func (s *LifecycleSuite) TestRebuildSidecar_NoneWired() {
	m := s.newManager(func() string { return "" })
	m.mu.Lock()
	m.status = ImageBuildStatus{State: "building", Phase: "building"}
	m.mu.Unlock()

	require.NoError(s.T(), m.rebuildSidecar(context.Background()))
	require.Equal(s.T(), "building", m.Status().Phase, "phase should be left alone")
	s.broadcaster.AssertNotCalled(s.T(), "BroadcastImageBuildStatus", mock.Anything)
}

// The sidecar phase keeps the start time the rebuild began with, so the UI
// reports one build rather than restarting its clock partway through.
func (s *LifecycleSuite) TestRebuildSidecar_KeepsStartedAt() {
	m := s.newManager(func() string { return "" })
	started := time.Now().Add(-time.Minute)
	m.mu.Lock()
	m.status = ImageBuildStatus{State: "building", Phase: "building", StartedAt: started}
	m.mu.Unlock()
	m.SetSidecarRebuilder("loop-chrome:latest", func(context.Context) error { return nil })
	s.broadcaster.On("BroadcastImageBuildStatus", mock.Anything).Return()

	require.NoError(s.T(), m.rebuildSidecar(context.Background()))
	require.Equal(s.T(), started, m.Status().StartedAt)
}

// The status lists the images being built, and changes to that list are
// broadcast: a project image built after the base image says "completed"
// still shows as building.
func (s *LifecycleSuite) TestBuildsInStatus() {
	m := s.newManager(func() string { return "" })
	m.mu.Lock()
	m.status = ImageBuildStatus{State: "completed"}
	m.mu.Unlock()
	var sent [][]string
	s.broadcaster.On("BroadcastImageBuildStatus", mock.Anything).Run(func(args mock.Arguments) {
		d := args.Get(0).(events.ImageBuildStatusData)
		require.Equal(s.T(), "completed", d.State)
		sent = append(sent, d.Images)
	}).Return()

	endA := m.BeginBuild("proj-a")
	endAAgain := m.BeginBuild("proj-a:latest") // already building: no event
	endB := m.BeginBuild("proj-b", "proj-a")   // proj-b begins
	require.Equal(s.T(), []string{"proj-a:latest", "proj-b:latest"}, m.Status().Images)
	endA()
	endAAgain() // proj-a is still held by endB
	endB()
	endB() // only the first call counts

	require.Equal(s.T(), [][]string{
		{"proj-a:latest"},
		{"proj-a:latest", "proj-b:latest"},
		nil,
	}, sent)
	require.Nil(s.T(), m.Status().Images)
}

// --- build gate ---

// waitBlocked reports whether WaitBuilds for images is still held after a
// short wait.
func (s *LifecycleSuite) waitBlocked(m *ImageLifecycleManager, images ...string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	return errors.Is(m.WaitBuilds(ctx, images, nil), context.DeadlineExceeded)
}

func (s *LifecycleSuite) TestWaitBuildsIgnoresOtherImages() {
	m := s.newManager(func() string { return "" })
	s.broadcaster.On("BroadcastImageBuildStatus", mock.Anything).Return()
	end := m.BeginBuild("proj-a:latest")
	defer end()
	called := false
	require.NoError(s.T(), m.WaitBuilds(context.Background(), []string{"proj-b:latest", "loop-agent:latest"}, func(string) { called = true }))
	require.False(s.T(), called, "another project's build must not hold this one")
}

func (s *LifecycleSuite) TestWaitBuildsWaitsForItsImages() {
	m := s.newManager(func() string { return "" })
	s.broadcaster.On("BroadcastImageBuildStatus", mock.Anything).Return()
	// Two builds of the base, one of them by its untagged name.
	endBase := m.BeginBuild("loop-agent:latest")
	endBaseUntagged := m.BeginBuild("loop-agent")

	waits := make(chan string, 4)
	done := make(chan error, 1)
	go func() {
		done <- m.WaitBuilds(context.Background(), []string{"proj:latest", "loop-agent:latest"}, func(image string) { waits <- image })
	}()
	require.Equal(s.T(), "loop-agent:latest", <-waits)

	// The cascade marks the project image, then the base builds end.
	endProj := m.BeginBuild("proj")
	endBase()
	endBase() // only the first call counts
	endBaseUntagged()
	require.Equal(s.T(), "proj:latest", <-waits, "the notice should move on to the project image")
	require.Never(s.T(), func() bool { return len(done) > 0 }, 50*time.Millisecond, 5*time.Millisecond)

	endProj()
	require.NoError(s.T(), <-done)
	require.Empty(s.T(), waits)
	require.NoError(s.T(), m.WaitBuilds(context.Background(), []string{"proj:latest"}, nil))
}

func (s *LifecycleSuite) TestWaitBuildsCanceled() {
	m := s.newManager(func() string { return "" })
	s.broadcaster.On("BroadcastImageBuildStatus", mock.Anything).Return()
	end := m.BeginBuild("loop-agent:latest")
	defer end()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(s.T(), m.WaitBuilds(ctx, []string{"loop-agent:latest"}, nil), context.Canceled)
}

// A rebuild holds each image only as long as it is being rebuilt: the sidecar
// image until its build is done, the base image until the child cascade has
// marked the project images it rebuilds, each of those until its own build.
func (s *LifecycleSuite) TestRebuildGatesEachImage() {
	m := s.newManager(func() string { return "" })
	baseBuilt := make(chan struct{})
	s.client.On("ImageBuild", mock.Anything, s.containerDir, s.imageName).
		Run(func(mock.Arguments) { <-baseBuilt }).Return(nil)
	s.client.On("ImageInspectLabels", mock.Anything, s.imageName).Return(map[string]string{"loop.version": "1.0.0"}, nil)
	s.broadcaster.On("BroadcastImageBuildStatus", mock.Anything).Return()
	m.SetSidecarRebuilder("loop-chrome:latest", func(context.Context) error { return nil })
	planned, childBuilt := make(chan struct{}), make(chan struct{})
	m.SetChildRebuilder(func(_ context.Context, handoff func()) {
		<-planned
		end := m.BeginBuild("proj:latest")
		handoff()
		<-childBuilt
		end()
	})

	require.NoError(s.T(), m.Rebuild(context.Background()))

	require.True(s.T(), s.waitBlocked(m, s.imageName))
	require.True(s.T(), s.waitBlocked(m, "loop-chrome:latest"))
	require.True(s.T(), s.waitBlocked(m, "proj:latest", s.imageName), "a project image waits for its base")
	require.False(s.T(), s.waitBlocked(m, "other:latest"))

	close(baseBuilt)
	require.NoError(s.T(), m.WaitBuilds(context.Background(), []string{"loop-chrome:latest"}, nil))
	require.True(s.T(), s.waitBlocked(m, s.imageName), "the base is held until the cascade takes over")

	close(planned)
	require.NoError(s.T(), m.WaitBuilds(context.Background(), []string{s.imageName}, nil))
	require.True(s.T(), s.waitBlocked(m, "proj:latest", s.imageName))

	close(childBuilt)
	require.NoError(s.T(), m.WaitBuilds(context.Background(), []string{"proj:latest", s.imageName}, nil))
}

// A failed rebuild releases what it held.
func (s *LifecycleSuite) TestRebuildFailureReleasesImages() {
	m := s.newManager(func() string { return "" })
	s.client.On("ImageBuild", mock.Anything, s.containerDir, s.imageName).Return(errors.New("boom"))
	s.broadcaster.On("BroadcastImageBuildStatus", mock.Anything).Return()
	m.SetSidecarRebuilder("loop-chrome:latest", func(context.Context) error { return nil })

	require.NoError(s.T(), m.Rebuild(context.Background()))
	require.NoError(s.T(), m.WaitBuilds(context.Background(), []string{s.imageName, "loop-chrome:latest"}, nil))
	require.Equal(s.T(), "failed", m.Status().State)
}

// --- failed project images ---

func (s *LifecycleSuite) TestRecordBuild() {
	m := s.newManager(nil)
	s.broadcaster.On("BroadcastImageBuildStatus", mock.Anything).Return()
	failed := func() []string {
		var images []string
		for _, f := range m.Status().Failed {
			images = append(images, f.Image)
		}
		return images
	}

	m.RecordBuild("b-agent", "/b", newImageBuildError([]byte("ERROR: no base\n"), errors.New("exit status 1")))
	m.RecordBuild("a-agent:latest", "/a", errUntrustedBuild)
	require.Equal(s.T(), []string{"a-agent:latest", "b-agent:latest"}, failed())

	a, b := m.Status().Failed[0], m.Status().Failed[1]
	require.Equal(s.T(), "/a", a.DirPath)
	require.True(s.T(), a.Untrusted)
	require.Equal(s.T(), errUntrustedBuild.Error(), a.Reason)
	require.False(s.T(), b.Untrusted)
	require.Equal(s.T(), "no base", b.Reason)
	require.WithinDuration(s.T(), time.Now(), b.FailedAt, time.Minute)
	require.Equal(s.T(), "no base", m.BuildFailure("b-agent"))
	log, ok := m.BuildLog("b-agent")
	require.True(s.T(), ok)
	require.Equal(s.T(), "ERROR: no base\nexit status 1", log)

	// One being built again isn't listed, but its failure is still known.
	end := m.BeginBuild("b-agent")
	require.Equal(s.T(), []string{"a-agent:latest"}, failed())
	require.Equal(s.T(), "no base", m.BuildFailure("b-agent"))
	m.RecordBuild("b-agent", "/b", nil)
	end()
	require.Equal(s.T(), []string{"a-agent:latest"}, failed())
	require.Empty(s.T(), m.BuildFailure("b-agent"))
	_, ok = m.BuildLog("b-agent")
	require.False(s.T(), ok)
	last := s.broadcaster.Calls[len(s.broadcaster.Calls)-1].Arguments.Get(0).(events.ImageBuildStatusData)
	require.Equal(s.T(), []events.ImageBuildFailure{a}, last.Failed)

	m.ForgetFailures()
	require.Empty(s.T(), failed())
}

func (s *LifecycleSuite) TestRebuildImage() {
	tests := []struct {
		name     string
		image    string
		building string
		unwired  bool
		wantErr  error
		want     []string
	}{
		{name: "a project image", image: "proj-agent", want: []string{"proj-agent"}},
		{name: "while another project's is built", image: "proj-agent", building: "other:latest", want: []string{"proj-agent"}},
		{name: "being built already", image: "proj-agent", building: "proj-agent:latest", wantErr: ErrBuildInProgress},
		{name: "while the agent image is built", image: "proj-agent", building: "loop-agent:latest", wantErr: ErrBuildInProgress},
		{name: "without a rebuilder", image: "proj-agent", unwired: true, wantErr: ErrNoProjectImage},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			s.SetupTest()
			s.broadcaster.On("BroadcastImageBuildStatus", mock.Anything).Return()
			m := s.newManager(nil)
			var got []string
			if !tc.unwired {
				m.SetProjectRebuilder(func(_ context.Context, image string) error {
					got = append(got, image)
					return nil
				})
			}
			if tc.building != "" {
				defer m.BeginBuild(tc.building)()
			}
			require.ErrorIs(s.T(), m.RebuildImage(context.Background(), tc.image), tc.wantErr)
			require.Equal(s.T(), tc.want, got)
		})
	}
}

func (s *LifecycleSuite) TestRebuildImage_AgentImage() {
	m := s.newManager(nil)
	m.status.State = "building"
	require.ErrorIs(s.T(), m.RebuildImage(context.Background(), "loop-agent"), ErrBuildInProgress)
}
