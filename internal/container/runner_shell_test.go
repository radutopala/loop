package container

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/radutopala/loop/internal/agent"
	"github.com/radutopala/loop/internal/config"
	"github.com/radutopala/loop/internal/osutil"
)

// --- Tests for streaming path in Run ---

func (s *RunnerSuite) TestRunWithOnTurnStreaming() {
	ctx := context.Background()

	var streamedTurns []string
	req := &agent.AgentRequest{
		ChannelID: "ch-1",
		Messages:  []agent.AgentMessage{{Role: "user", Content: "hello"}},
		OnTurn: func(text string, _ agent.TurnRef) {
			streamedTurns = append(streamedTurns, text)
		},
	}

	// Build streaming log output with assistant + result events
	streamOutput := `{"type":"assistant","message":{"content":[{"type":"text","text":"Let me check..."}]}}
{"type":"assistant","message":{"content":[{"type":"text","text":"Here is the answer."}]}}
{"type":"result","result":"Here is the answer.","session_id":"sess-stream","is_error":false}
`

	waitCh := make(chan WaitResponse, 1)
	waitCh <- WaitResponse{StatusCode: 0}
	errCh := make(chan error, 1)

	s.client.On("ContainerCreate", ctx, mock.AnythingOfType("*container.ContainerConfig"), testContainerName).Return(testContainerID, nil)
	s.client.On("ContainerStart", ctx, testContainerID).Return(nil)
	s.client.On("ContainerLogsFollow", ctx, testContainerID).Return(io.NopCloser(strings.NewReader(streamOutput)), nil)
	s.client.On("ContainerWait", ctx, testContainerID).Return((<-chan WaitResponse)(waitCh), (<-chan error)(errCh))

	resp, err := s.runner.Run(ctx, req)
	require.NoError(s.T(), err)
	require.Equal(s.T(), "Here is the answer.", resp.Response)
	require.Equal(s.T(), "sess-stream", resp.SessionID)
	require.Equal(s.T(), []string{"Let me check...", "Here is the answer."}, streamedTurns)

	// ContainerLogs should NOT be called in streaming path
	s.client.AssertNotCalled(s.T(), "ContainerLogs", mock.Anything, mock.Anything)
	s.client.AssertExpectations(s.T())
}

// A review request sets OnToolUseRaw and nothing else. Before collectOutput
// asked streamCallbacks.any(), that shape fell through to the batch read,
// which drops every callback — so ReportFindings findings never reached the
// review panel even though the tool call was right there on the stream.
func (s *RunnerSuite) TestRunWithOnlyOnToolUseRawStreams() {
	ctx := context.Background()

	var raws []string
	req := &agent.AgentRequest{
		ChannelID: "ch-1",
		OnToolUseRaw: func(_, name, rawInput string) {
			raws = append(raws, name+":"+rawInput)
		},
	}

	streamOutput := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tu-1","name":"ReportFindings","input":{"findings":[{"file":"a.go","line":2}]}}]}}
{"type":"result","result":"done","session_id":"sess-raw","is_error":false}
`

	waitCh := make(chan WaitResponse, 1)
	waitCh <- WaitResponse{StatusCode: 0}
	errCh := make(chan error, 1)

	s.client.On("ContainerCreate", ctx, mock.AnythingOfType("*container.ContainerConfig"), testContainerName).Return(testContainerID, nil)
	s.client.On("ContainerStart", ctx, testContainerID).Return(nil)
	s.client.On("ContainerLogsFollow", ctx, testContainerID).Return(io.NopCloser(strings.NewReader(streamOutput)), nil)
	s.client.On("ContainerWait", ctx, testContainerID).Return((<-chan WaitResponse)(waitCh), (<-chan error)(errCh))

	_, err := s.runner.Run(ctx, req)
	require.NoError(s.T(), err)
	require.Equal(s.T(), []string{`ReportFindings:{"findings":[{"file":"a.go","line":2}]}`}, raws)
	s.client.AssertNotCalled(s.T(), "ContainerLogs", mock.Anything, mock.Anything)
	s.client.AssertExpectations(s.T())
}

func (s *RunnerSuite) TestStreamCallbacksAny() {
	tests := []struct {
		name string
		cb   streamCallbacks
		want bool
	}{
		{"empty", streamCallbacks{}, false},
		{"onTurn", streamCallbacks{onTurn: func(string, agent.TurnRef) {}}, true},
		{"onToolUse", streamCallbacks{onToolUse: func(_, _, _ string) {}}, true},
		{"onToolUseRaw", streamCallbacks{onToolUseRaw: func(_, _, _ string) {}}, true},
		{"onActivity", streamCallbacks{onActivity: func(_, _ string) {}}, true},
		{"onThinking", streamCallbacks{onThinking: func(string) {}}, true},
		{"onToolResult", streamCallbacks{onToolResult: func(_, _ string, _ bool, _ []string) {}}, true},
		{"onSession", streamCallbacks{onSession: func(string) {}}, true},
		{"onPrompt", streamCallbacks{onPrompt: func(string) {}}, true},
		{"onSuggestion", streamCallbacks{onSuggestion: func(string) {}}, true},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			require.Equal(s.T(), tt.want, tt.cb.any())
		})
	}
}

func (s *RunnerSuite) TestRunWithOnTurnFollowError() {
	ctx := context.Background()
	req := &agent.AgentRequest{
		ChannelID: "ch-1",
		OnTurn:    func(string, agent.TurnRef) {},
	}

	s.client.On("ContainerCreate", ctx, mock.AnythingOfType("*container.ContainerConfig"), testContainerName).Return(testContainerID, nil)
	s.client.On("ContainerStart", ctx, testContainerID).Return(nil)
	s.client.On("ContainerLogsFollow", ctx, testContainerID).Return(nil, errors.New("follow failed"))

	resp, err := s.runner.Run(ctx, req)
	require.Nil(s.T(), resp)
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "following container logs")

	s.client.AssertExpectations(s.T())
}

func (s *RunnerSuite) TestRunWithOnTurnErrors() {
	tests := []struct {
		name         string
		streamOutput string
		exitCode     int64
		exitErr      error
		waitChanErr  error
		wantErr      string
		checkResp    func(*testing.T, *agent.AgentResponse)
	}{
		{
			name:         "Claude error",
			streamOutput: "{\"type\":\"result\",\"result\":\"something broke\",\"session_id\":\"sess-err\",\"is_error\":true}\n",
			wantErr:      "claude returned error",
			checkResp: func(t *testing.T, resp *agent.AgentResponse) {
				require.NotNil(t, resp)
				require.Equal(t, "something broke", resp.Error)
			},
		},
		{
			name:         "no result event",
			streamOutput: "{\"type\":\"assistant\",\"message\":{\"content\":[{\"type\":\"text\",\"text\":\"Hello\"}]}}\n",
			wantErr:      "no result event found",
		},
		{
			name:         "non-zero exit code",
			streamOutput: "{\"type\":\"system\",\"subtype\":\"init\"}\n",
			exitCode:     1,
			wantErr:      "container exited with code 1",
		},
		{
			name:         "wait error",
			streamOutput: "{\"type\":\"result\",\"result\":\"OK\",\"session_id\":\"sess-1\",\"is_error\":false}\n",
			waitChanErr:  errors.New("wait error"),
			wantErr:      "waiting for container",
		},
		{
			name:         "container exit error",
			streamOutput: "{\"type\":\"result\",\"result\":\"OK\",\"session_id\":\"sess-1\",\"is_error\":false}\n",
			exitCode:     1,
			exitErr:      errors.New("oom killed"),
			wantErr:      "container exited with error",
		},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.client = new(MockDockerClient)
			s.client.On("ImageEnv", mock.Anything, mock.Anything).Maybe().Return(nil, nil)
			s.runner = NewDockerRunner(s.client, s.cfg, nil)
			s.applyMockDefaults()

			ctx := context.Background()
			req := &agent.AgentRequest{
				ChannelID: "ch-1",
				OnTurn:    func(string, agent.TurnRef) {},
			}

			waitCh := make(chan WaitResponse, 1)
			errCh := make(chan error, 1)
			if tt.waitChanErr != nil {
				errCh <- tt.waitChanErr
			} else {
				waitCh <- WaitResponse{StatusCode: tt.exitCode, Error: tt.exitErr}
			}

			s.client.On("ContainerCreate", ctx, mock.AnythingOfType("*container.ContainerConfig"), testContainerName).Return(testContainerID, nil)
			s.client.On("ContainerStart", ctx, testContainerID).Return(nil)
			s.client.On("ContainerLogsFollow", ctx, testContainerID).Return(io.NopCloser(strings.NewReader(tt.streamOutput)), nil)
			s.client.On("ContainerWait", ctx, testContainerID).Return((<-chan WaitResponse)(waitCh), (<-chan error)(errCh))

			resp, err := s.runner.Run(ctx, req)
			require.Error(s.T(), err)
			require.Contains(s.T(), err.Error(), tt.wantErr)
			if tt.checkResp != nil {
				tt.checkResp(s.T(), resp)
			} else {
				require.Nil(s.T(), resp)
			}

			s.client.AssertExpectations(s.T())
		})
	}
}

func (s *RunnerSuite) TestRunWithOnTurnTimeout() {
	ctx, cancel := context.WithCancel(context.Background())
	req := &agent.AgentRequest{
		ChannelID: "ch-1",
		OnTurn:    func(string, agent.TurnRef) {},
	}

	// Create a reader that blocks until context is cancelled
	pr, pw := io.Pipe()
	go func() {
		<-ctx.Done()
		pw.CloseWithError(ctx.Err())
	}()

	waitCh := make(chan WaitResponse)
	errCh := make(chan error)

	s.client.On("ContainerCreate", ctx, mock.AnythingOfType("*container.ContainerConfig"), testContainerName).Return(testContainerID, nil)
	s.client.On("ContainerStart", ctx, testContainerID).Return(nil)
	s.client.On("ContainerLogsFollow", ctx, testContainerID).Return(pr, nil)
	s.client.On("ContainerWait", ctx, testContainerID).Return((<-chan WaitResponse)(waitCh), (<-chan error)(errCh))
	s.client.On("ContainerStop", mock.Anything, testContainerID).Return(nil)

	// Cancel immediately to simulate timeout
	cancel()

	resp, err := s.runner.Run(ctx, req)
	require.Nil(s.T(), resp)
	require.Error(s.T(), err)
	// After pipe closes due to context cancel, scanStreamJSON returns
	// "no result event found" — then ContainerWait hits ctx.Done()
	require.Contains(s.T(), err.Error(), "container execution timed out")

	s.client.AssertExpectations(s.T())
}

func (s *RunnerSuite) TestCopyFilesSingleFile() {
	ctx := context.Background()
	containerID := "cid-copy"
	fileContent := []byte(`{"oauth_token":"tok-123"}`)

	s.sys.Override("ReadFile", "/home/testuser/.claude.json").Return(fileContent, nil)
	s.sys.On("ReadFile", mock.Anything).Return(nil, os.ErrNotExist)

	s.client.On("CopyToContainer", ctx, containerID, "/home/testuser", mock.MatchedBy(func(r io.Reader) bool {
		// Read the tar archive and verify contents.
		tr := tar.NewReader(r)
		hdr, err := tr.Next()
		if err != nil {
			return false
		}
		if hdr.Name != ".claude.json" || hdr.Mode != 0644 {
			return false
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			return false
		}
		// ~/.claude.json has the consent flags merged in while preserving the
		// original content (the auth token).
		return strings.Contains(string(data), `"oauth_token":"tok-123"`) &&
			strings.Contains(string(data), `"bypassPermissionsModeAccepted":true`)
	})).Return(nil)

	err := s.runner.copyFiles(ctx, containerID, []string{"~/.claude.json"}, "/work")
	require.NoError(s.T(), err)
	s.client.AssertExpectations(s.T())
}

func (s *RunnerSuite) TestCopyFilesMultiple() {
	ctx := context.Background()
	containerID := "cid-multi"

	s.sys.Override("ReadFile", "/home/testuser/.claude.json").Return([]byte(`{"token":"t"}`), nil)
	s.sys.On("ReadFile", "/home/testuser/.npmrc").Return([]byte("registry=https://npm.pkg.github.com"), nil)
	s.sys.On("ReadFile", mock.Anything).Return(nil, os.ErrNotExist)

	var tarNames []string
	s.client.On("CopyToContainer", ctx, containerID, "/home/testuser", mock.Anything).
		Run(func(args mock.Arguments) {
			r := args.Get(3).(io.Reader)
			tr := tar.NewReader(r)
			hdr, _ := tr.Next()
			if hdr != nil {
				tarNames = append(tarNames, hdr.Name)
			}
		}).Return(nil).Times(2)

	err := s.runner.copyFiles(ctx, containerID, []string{"~/.claude.json", "~/.npmrc"}, "/work")
	require.NoError(s.T(), err)
	require.Equal(s.T(), []string{".claude.json", ".npmrc"}, tarNames)
	s.client.AssertExpectations(s.T())
}

func (s *RunnerSuite) TestCopyFilesNotExists() {
	ctx := context.Background()
	// osReadFile already returns os.ErrNotExist by default in SetupTest

	err := s.runner.copyFiles(ctx, "cid-nofile", []string{"~/.claude.json"}, "/work")
	require.NoError(s.T(), err)
	s.client.AssertNotCalled(s.T(), "CopyToContainer")
}

func (s *RunnerSuite) TestCopyFilesCopyError() {
	ctx := context.Background()
	containerID := "cid-copyerr"

	s.sys.Override("ReadFile", "/home/testuser/.claude.json").Return([]byte(`{}`), nil)
	s.sys.On("ReadFile", mock.Anything).Return(nil, os.ErrNotExist)

	s.client.On("CopyToContainer", ctx, containerID, "/home/testuser", mock.Anything).Return(errors.New("copy failed"))

	err := s.runner.copyFiles(ctx, containerID, []string{"~/.claude.json"}, "/work")
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "copy failed")
	s.client.AssertExpectations(s.T())
}

func (s *RunnerSuite) TestCopyFilesExpandError() {
	ctx := context.Background()

	s.sys.Override("UserHomeDir").Return("", errors.New("no home"))

	err := s.runner.copyFiles(ctx, "cid-nohome", []string{"~/.claude.json"}, "/work")
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "expanding path")
}

func (s *RunnerSuite) TestRunCopyFilesFails() {
	ctx := context.Background()
	s.cfg.CopyFiles = []string{"~/.claude.json"}
	req := &agent.AgentRequest{ChannelID: "ch-1"}

	s.sys.Override("ReadFile", "/home/testuser/.claude.json").Return(nil, errors.New("permission denied"))
	s.sys.On("ReadFile", mock.Anything).Return(nil, os.ErrNotExist)

	s.client.On("ContainerCreate", ctx, mock.AnythingOfType("*container.ContainerConfig"), "loop-ch-1-aabbcc").Return("container-123", nil)

	resp, err := s.runner.Run(ctx, req)
	require.Nil(s.T(), resp)
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "copying files")

	s.client.AssertExpectations(s.T())
}

func (s *RunnerSuite) TestRunWriteDockerCLIConfigFails() {
	ctx := context.Background()
	s.cfg.Proxies.HTTPProxy = "http://proxy.example:3128"
	req := &agent.AgentRequest{ChannelID: "ch-1"}

	s.client.On("ContainerCreate", ctx, mock.AnythingOfType("*container.ContainerConfig"), "loop-ch-1-aabbcc").Return("container-123", nil)
	s.client.On("CopyToContainer", ctx, "container-123", "/", mock.Anything).Return(errors.New("no such directory"))

	resp, err := s.runner.Run(ctx, req)
	require.Nil(s.T(), resp)
	require.ErrorContains(s.T(), err, "writing docker cli config: no such directory")
	s.client.AssertNotCalled(s.T(), "ContainerStart", mock.Anything, mock.Anything)
}

func (s *RunnerSuite) TestCopyFilesReadError() {
	ctx := context.Background()

	s.sys.Override("ReadFile", "/home/testuser/.claude.json").Return(nil, errors.New("permission denied"))
	s.sys.On("ReadFile", mock.Anything).Return(nil, os.ErrNotExist)

	err := s.runner.copyFiles(ctx, "cid-readerr", []string{"~/.claude.json"}, "/work")
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "reading ~/.claude.json")
}

func (s *RunnerSuite) TestCopyFilesAbsolutePath() {
	ctx := context.Background()
	containerID := "cid-abs"

	s.sys.Override("ReadFile", "/etc/some.conf").Return([]byte("config"), nil)
	s.sys.On("ReadFile", mock.Anything).Return(nil, os.ErrNotExist)

	s.client.On("CopyToContainer", ctx, containerID, "/etc", mock.MatchedBy(func(r io.Reader) bool {
		tr := tar.NewReader(r)
		hdr, _ := tr.Next()
		return hdr != nil && hdr.Name == "some.conf"
	})).Return(nil)

	err := s.runner.copyFiles(ctx, containerID, []string{"/etc/some.conf"}, "/work")
	require.NoError(s.T(), err)
	s.client.AssertExpectations(s.T())
}

func (s *RunnerSuite) TestFilterMountedCopyFiles() {
	home := "/home/testuser"
	// Default UserHomeDir from newDefaultMockSystem returns "/home/testuser"

	tests := []struct {
		name      string
		copyFiles []string
		binds     []string
		expected  []string
	}{
		{
			name:      "no overlap",
			copyFiles: []string{"~/.claude.json"},
			binds:     []string{home + "/.gitconfig:" + home + "/.gitconfig:ro"},
			expected:  []string{"~/.claude.json"},
		},
		{
			name:      "exact overlap filtered",
			copyFiles: []string{"~/.claude.json"},
			binds:     []string{home + "/.claude.json:" + home + "/.claude.json"},
			expected:  nil,
		},
		{
			name:      "partial overlap",
			copyFiles: []string{"~/.claude.json", "~/.npmrc"},
			binds:     []string{home + "/.claude.json:" + home + "/.claude.json"},
			expected:  []string{"~/.npmrc"},
		},
		{
			name:      "empty binds",
			copyFiles: []string{"~/.claude.json"},
			binds:     nil,
			expected:  []string{"~/.claude.json"},
		},
		{
			name:      "empty copy files",
			copyFiles: nil,
			binds:     []string{home + "/.claude.json:" + home + "/.claude.json"},
			expected:  nil,
		},
		{
			name:      "absolute path overlap",
			copyFiles: []string{"/etc/some.conf"},
			binds:     []string{"/etc/some.conf:/etc/some.conf:ro"},
			expected:  nil,
		},
	}

	for _, tt := range tests {
		s.Run(tt.name, func() {
			result := s.runner.filterMountedCopyFiles(tt.copyFiles, tt.binds)
			require.Equal(s.T(), tt.expected, result)
		})
	}
}

func (s *RunnerSuite) TestFilterMountedCopyFilesExpandError() {
	s.sys.Override("UserHomeDir").Return("", errors.New("no home"))

	result := s.runner.filterMountedCopyFiles(
		[]string{"~/.claude.json", "/etc/some.conf"},
		[]string{"/etc/some.conf:/etc/some.conf:ro"},
	)
	// ~/ path kept because expandPath errors; /etc/some.conf filtered by bind match
	require.Equal(s.T(), []string{"~/.claude.json"}, result)
}

func (s *RunnerSuite) TestOsTimeLocalNameDefault() {
	// Call the real osTimeLocalName to cover the default function literal.
	r := NewDockerRunner(s.client, s.cfg, nil)
	loc := r.osTimeLocalName()
	require.NotEmpty(s.T(), loc)
}

func (s *RunnerSuite) TestCreateShellContainerHappyPath() {
	ctx := context.Background()

	s.client.On("ContainerCreate", ctx, mock.MatchedBy(func(cfg *ContainerConfig) bool {
		return cfg.Image == "loop-agent:latest" &&
			slices.Equal(cfg.Entrypoint, []string{"/usr/local/bin/entrypoint.sh"}) &&
			slices.Equal(cfg.Cmd, []string{"sleep", "infinity"}) &&
			cfg.WorkingDir == "/home/testuser/.loop/ch-1/work" &&
			cfg.Labels["loop-channel"] == "ch-1"
	}), testContainerName).Return(testContainerID, nil)
	s.client.On("ContainerStart", ctx, testContainerID).Return(nil)

	id, err := s.runner.CreateShellContainer(ctx, "ch-1", "", "")
	require.NoError(s.T(), err)
	require.Equal(s.T(), testContainerID, id)
	s.client.AssertExpectations(s.T())
}

func (s *RunnerSuite) TestCreateShellContainerMkdirError() {
	ctx := context.Background()
	s.sys.Override("MkdirAll", mock.Anything, mock.Anything).Return(errors.New("mkdir failed"))

	_, err := s.runner.CreateShellContainer(ctx, "ch-1", "", "")
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "creating work dir")
}

func (s *RunnerSuite) TestCreateShellContainerCreateError() {
	ctx := context.Background()

	s.client.On("ContainerCreate", ctx, mock.Anything, mock.Anything).Return("", errors.New("create failed"))

	_, err := s.runner.CreateShellContainer(ctx, "ch-1", "", "")
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "creating container")
}

func (s *RunnerSuite) TestCreateShellContainerEnvError() {
	ctx := context.Background()
	s.sys.Override("UserHomeDir").Return("", errors.New("no home"))

	_, err := s.runner.CreateShellContainer(ctx, "ch-1", "", "")
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "getting home directory")
}

func (s *RunnerSuite) TestCreateShellContainerStartError() {
	ctx := context.Background()

	s.client.On("ContainerCreate", ctx, mock.Anything, testContainerName).Return(testContainerID, nil)
	s.client.On("ContainerStart", ctx, testContainerID).Return(errors.New("start failed"))

	_, err := s.runner.CreateShellContainer(ctx, "ch-1", "", "")
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "starting container")
}

func (s *RunnerSuite) TestCreateShellContainerProjectConfigError() {
	ctx := context.Background()

	s.runner.loadProjectConfig = func(_ string, _ *config.Config) (*config.Config, error) {
		return nil, errors.New("permission denied")
	}

	_, err := s.runner.CreateShellContainer(ctx, "ch-1", "", "")
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "loading project config")
}

// interactiveTail ends every interactive Claude command: the shell-quoted
// runSettings, then the exit trailer.
const interactiveTail = " --settings '" + runSettings + "'" + claudeExitTrailer

// TestRunSettings verifies every Loop run pins subagents to the session's
// model, and that the payload survives the interactive command's single
// quotes.
func (s *RunnerSuite) TestRunSettings() {
	var settings struct {
		Env map[string]string `json:"env"`
	}
	require.NoError(s.T(), json.Unmarshal([]byte(runSettings), &settings))
	require.Equal(s.T(), map[string]string{"CLAUDE_CODE_SUBAGENT_MODEL": "inherit"}, settings.Env)
	require.NotContains(s.T(), runSettings, "'")
}

func (s *RunnerSuite) TestBuildInteractiveClaudeCmd() {
	tests := []struct {
		name        string
		model       string
		binPath     string
		sessionID   string
		forkSession bool
		expected    string
	}{
		{
			name:     "default without model",
			binPath:  "claude",
			expected: "CLAUDE_CODE_NO_FLICKER=1 claude --mcp-config /work/.loop/mcp-ch-1.json --dangerously-skip-permissions",
		},
		{
			name:     "with model",
			model:    "claude-opus-4-6",
			binPath:  "claude",
			expected: "CLAUDE_CODE_NO_FLICKER=1 claude --mcp-config /work/.loop/mcp-ch-1.json --model 'claude-opus-4-6' --dangerously-skip-permissions",
		},
		{
			name:     "custom bin path",
			binPath:  "/usr/local/bin/claude",
			expected: "CLAUDE_CODE_NO_FLICKER=1 /usr/local/bin/claude --mcp-config /work/.loop/mcp-ch-1.json --dangerously-skip-permissions",
		},
		{
			name:      "with session uses resume",
			binPath:   "claude",
			sessionID: "sess-abc-123",
			expected:  "CLAUDE_CODE_NO_FLICKER=1 claude --mcp-config /work/.loop/mcp-ch-1.json --dangerously-skip-permissions --resume sess-abc-123",
		},
		{
			name:        "with session fork uses resume and fork-session",
			binPath:     "claude",
			sessionID:   "sess-parent",
			forkSession: true,
			expected:    "CLAUDE_CODE_NO_FLICKER=1 claude --mcp-config /work/.loop/mcp-ch-1.json --dangerously-skip-permissions --resume sess-parent --fork-session",
		},
		{
			name:      "with model and session uses resume",
			model:     "claude-opus-4-6",
			binPath:   "claude",
			sessionID: "sess-xyz",
			expected:  "CLAUDE_CODE_NO_FLICKER=1 claude --mcp-config /work/.loop/mcp-ch-1.json --model 'claude-opus-4-6' --dangerously-skip-permissions --resume sess-xyz",
		},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			cfg := &config.Config{ClaudeBinPath: tc.binPath, ClaudeModel: tc.model}
			got := BuildInteractiveClaudeCmd(cfg, "ch-1", "/work", tc.sessionID, "", tc.forkSession)
			require.Equal(s.T(), tc.expected+interactiveTail, got)
		})
	}
}

func (s *RunnerSuite) TestBuildInteractiveClaudeCmdWithAgentID() {
	cfg := &config.Config{ClaudeBinPath: "claude"}
	got := BuildInteractiveClaudeCmd(cfg, "ch-1", "/work", "", "agent-0", false)
	require.Equal(s.T(), "CLAUDE_CODE_NO_FLICKER=1 claude --mcp-config /work/.loop/mcp-ch-1-agent-0.json --dangerously-skip-permissions"+interactiveTail, got)
}

// TestBuildInteractiveClaudeCmdNoGateWrapper: the command never wraps itself
// in `loop syscallwrap`. The terminal shell it's typed into is already gated,
// and a nested wrapper running as the agent couldn't read the gate token.
func (s *RunnerSuite) TestBuildInteractiveClaudeCmdNoGateWrapper() {
	for _, enabled := range []bool{true, false} {
		cfg := &config.Config{ClaudeBinPath: "claude"}
		cfg.Gates.Agentgate.Enabled = enabled
		got := BuildInteractiveClaudeCmd(cfg, "ch-1", "/work", "", "", false)
		require.Equal(s.T(), "CLAUDE_CODE_NO_FLICKER=1 claude --mcp-config /work/.loop/mcp-ch-1.json --dangerously-skip-permissions"+interactiveTail, got)
	}
}

func (s *RunnerSuite) TestBuildBaseClaudeCmdFlags() {
	cfg := &config.Config{ClaudeBinPath: "claude"}

	// --dangerously-skip-permissions, no --permission-mode.
	cmd := buildBaseClaudeCmd(cfg, "/work/.loop/mcp-ch-1.json", "", "", false, false, nil)
	got := strings.Join(cmd, " ")
	require.Contains(s.T(), got, "--dangerously-skip-permissions")
	require.NotContains(s.T(), got, "--permission-mode")
}

func (s *RunnerSuite) TestBuildClaudeCmdPlanMode() {
	cfg := &config.Config{ClaudeBinPath: "claude"}

	// Without plan mode: no --append-system-prompt, no --permission-mode, no
	// plan-mode prefix on the prompt — the last argument is the raw prompt.
	req := &agent.AgentRequest{
		ChannelID: "ch-1",
		Messages:  []agent.AgentMessage{{Role: "user", Content: "hello"}},
	}
	cmd := buildClaudeCmd(cfg, "/work/.loop/mcp-ch-1.json", req)
	got := strings.Join(cmd, " ")
	require.Contains(s.T(), got, "--dangerously-skip-permissions")
	require.NotContains(s.T(), got, "--permission-mode")
	require.NotContains(s.T(), got, "--append-system-prompt")
	require.NotContains(s.T(), got, "EnterPlanMode")
	require.Equal(s.T(), "user: hello\n", cmd[len(cmd)-1])

	// With plan mode: the prompt is prefixed with the EnterPlanMode instruction;
	// no --append-system-prompt, no --permission-mode plan — EnterPlanMode
	// flips the session state, which triggers the harness's own plan-mode
	// attachment injection.
	req.PlanMode = true
	cmd = buildClaudeCmd(cfg, "/work/.loop/mcp-ch-1.json", req)
	got = strings.Join(cmd, " ")
	require.Contains(s.T(), got, "--dangerously-skip-permissions")
	require.NotContains(s.T(), got, "--permission-mode")
	require.NotContains(s.T(), got, "--append-system-prompt")
	promptArg := cmd[len(cmd)-1]
	require.True(s.T(), strings.HasPrefix(promptArg, "Call the EnterPlanMode tool"),
		"prompt should be prefixed with EnterPlanMode instruction, got: %q", promptArg)
	require.Contains(s.T(), promptArg, "user: hello")

	// Plan mode does not interfere with an explicit system prompt — it still
	// flows through --append-system-prompt unchanged.
	req.SystemPrompt = "Existing rules."
	cmd = buildClaudeCmd(cfg, "/work/.loop/mcp-ch-1.json", req)
	got = strings.Join(cmd, " ")
	require.Contains(s.T(), got, "--append-system-prompt Existing rules.")
	require.True(s.T(), strings.HasPrefix(cmd[len(cmd)-1], "Call the EnterPlanMode tool"))
}

// The subagent prompt is a separate CLI flag because the CLI does not
// propagate --append-system-prompt into Task-tool subagents. Omitted
// entirely when empty, so a first review run (nothing to dedup against)
// doesn't pass a bare flag.
// Only a run that takes a suggestion asks for one, and only while the
// config allows it.
func (s *RunnerSuite) TestBuildClaudeCmdPromptSuggestions() {
	tests := []struct {
		name    string
		enabled bool
		suggest bool
		want    bool
	}{
		{"enabled and asked", true, true, true},
		{"enabled, not asked", true, false, false},
		{"disabled", false, true, false},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			cfg := &config.Config{ClaudeBinPath: "claude", ClaudePromptSuggestions: tt.enabled}
			req := &agent.AgentRequest{
				ChannelID: "ch-1",
				Messages:  []agent.AgentMessage{{Role: "user", Content: "hello"}},
				Suggest:   tt.suggest,
			}
			cmd := buildClaudeCmd(cfg, "/work/.loop/mcp-ch-1.json", req)
			require.Equal(s.T(), tt.want, slices.Contains(cmd, "--prompt-suggestions=true"))
			require.Equal(s.T(), "user: hello\n", cmd[len(cmd)-1])
		})
	}
}

func (s *RunnerSuite) TestBuildClaudeCmdSubagentSystemPrompt() {
	cfg := &config.Config{ClaudeBinPath: "claude"}
	req := &agent.AgentRequest{
		ChannelID: "ch-1",
		Messages:  []agent.AgentMessage{{Role: "user", Content: "hello"}},
	}

	cmd := buildClaudeCmd(cfg, "/work/.loop/mcp-ch-1.json", req)
	require.NotContains(s.T(), strings.Join(cmd, " "), "--append-subagent-system-prompt")

	req.SystemPrompt = "main rules"
	req.SubagentSystemPrompt = "subagent rules"
	cmd = buildClaudeCmd(cfg, "/work/.loop/mcp-ch-1.json", req)
	got := strings.Join(cmd, " ")
	require.Contains(s.T(), got, "--append-system-prompt main rules")
	require.Contains(s.T(), got, "--append-subagent-system-prompt subagent rules")
	// The flag requires --print, which buildClaudeCmd always sets.
	require.Contains(s.T(), got, "--print")
}

// TestBuildClaudeCmdModelEffortOverride verifies per-request model/effort
// overrides replace the config values in the CLI flags without mutating the
// shared config.
func (s *RunnerSuite) TestBuildClaudeCmdModelEffortOverride() {
	cfg := &config.Config{ClaudeBinPath: "claude", ClaudeModel: "claude-sonnet-5", ClaudeEffort: "medium"}
	req := &agent.AgentRequest{
		ChannelID: "ch-1",
		Messages:  []agent.AgentMessage{{Role: "user", Content: "hello"}},
	}

	// No override: config values flow through.
	got := strings.Join(buildClaudeCmd(cfg, "/work/.loop/mcp-ch-1.json", req), " ")
	require.Contains(s.T(), got, "--model claude-sonnet-5")
	require.Contains(s.T(), got, "--effort medium")

	// Model-only override keeps the config effort.
	req.Model = "claude-opus-4-8"
	got = strings.Join(buildClaudeCmd(cfg, "/work/.loop/mcp-ch-1.json", req), " ")
	require.Contains(s.T(), got, "--model claude-opus-4-8")
	require.Contains(s.T(), got, "--effort medium")

	// Effort-only override keeps the config model.
	req.Model = ""
	req.Effort = "high"
	got = strings.Join(buildClaudeCmd(cfg, "/work/.loop/mcp-ch-1.json", req), " ")
	require.Contains(s.T(), got, "--model claude-sonnet-5")
	require.Contains(s.T(), got, "--effort high")

	// Both overridden; the shared config must be untouched.
	req.Model = "claude-haiku-4-5"
	got = strings.Join(buildClaudeCmd(cfg, "/work/.loop/mcp-ch-1.json", req), " ")
	require.Contains(s.T(), got, "--model claude-haiku-4-5")
	require.Contains(s.T(), got, "--effort high")
	require.Equal(s.T(), "claude-sonnet-5", cfg.ClaudeModel)
	require.Equal(s.T(), "medium", cfg.ClaudeEffort)
}

// TestBuildClaudeCmdReviewMode verifies a review run keeps ReportFindings
// available (the built-in code-review command only runs inline — same
// session, same model, streamed output — when it can call that tool) while
// the other batch denials stand, and that the shared config is untouched.
func (s *RunnerSuite) TestBuildClaudeCmdReviewMode() {
	disallowed := config.DefaultBatchDisallowedTools()
	cfg := &config.Config{ClaudeBinPath: "claude", ClaudeBatchDisallowedTools: disallowed}
	req := &agent.AgentRequest{
		ChannelID: "ch-1",
		Messages:  []agent.AgentMessage{{Role: "user", Content: "/code-review"}},
	}

	got := strings.Join(buildClaudeCmd(cfg, "/work/.loop/mcp-ch-1.json", req), " ")
	require.Contains(s.T(), got, "ReportFindings")
	require.Contains(s.T(), got, "--settings "+runSettings+" ")

	req.ReviewMode = true
	cmd := buildClaudeCmd(cfg, "/work/.loop/mcp-ch-1.json", req)
	got = strings.Join(cmd, " ")
	require.NotContains(s.T(), got, "ReportFindings")
	require.Contains(s.T(), got, "--disallowedTools ScheduleWakeup,CronCreate,CronDelete,CronList,Monitor")
	require.Equal(s.T(), disallowed, cfg.ClaudeBatchDisallowedTools)
	// Only a learn run narrows the built-in tools.
	require.NotContains(s.T(), cmd, "--tools")

	// --settings, not container env: settings scopes are assigned over
	// process.env in the order userSettings → flagSettings, so a bind-mounted
	// ~/.claude/settings.json outranks anything the container exports.
	i := slices.Index(cmd, "--settings")
	require.NotEqual(s.T(), -1, i, "review runs pass --settings")
	require.Equal(s.T(), reviewModeSettings, cmd[i+1])

	var settings struct {
		Env map[string]string `json:"env"`
	}
	require.NoError(s.T(), json.Unmarshal([]byte(reviewModeSettings), &settings))
	require.Equal(s.T(), map[string]string{
		"CLAUDE_CODE_REPORT_FINDINGS": "1",
		"CLAUDE_CODE_SUBAGENT_MODEL":  "inherit",
	}, settings.Env)

	// The flag must precede --print: --disallowedTools is variadic and would
	// otherwise swallow it.
	require.Less(s.T(), i, slices.Index(cmd, "--print"))
}

// TestBuildClaudeCmd1MContext verifies a [1m] model — from config or the
// per-channel override, in a plain or review run — clears
// CLAUDE_CODE_DISABLE_1M_CONTEXT in the run's --settings, which outrank a host
// ~/.claude/settings.json that sets it and would cap the run at 200k.
func (s *RunnerSuite) TestBuildClaudeCmd1MContext() {
	for name, tc := range map[string]struct {
		cfgModel   string
		reqModel   string
		reviewMode bool
		wantEnv    map[string]string
	}{
		"config model": {
			cfgModel: "claude-opus-5-5[1m]",
			wantEnv:  map[string]string{"CLAUDE_CODE_DISABLE_1M_CONTEXT": "0", "CLAUDE_CODE_SUBAGENT_MODEL": "inherit"},
		},
		"channel override": {
			cfgModel: "claude-opus-5-5",
			reqModel: "claude-fable-5-1[1m]",
			wantEnv:  map[string]string{"CLAUDE_CODE_DISABLE_1M_CONTEXT": "0", "CLAUDE_CODE_SUBAGENT_MODEL": "inherit"},
		},
		"review run": {
			cfgModel:   "claude-sonnet-5-5[1m]",
			reviewMode: true,
			wantEnv:    map[string]string{"CLAUDE_CODE_DISABLE_1M_CONTEXT": "0", "CLAUDE_CODE_REPORT_FINDINGS": "1", "CLAUDE_CODE_SUBAGENT_MODEL": "inherit"},
		},
		"overridden to a 200k model": {
			cfgModel: "claude-opus-5-5[1m]",
			reqModel: "claude-opus-5-5",
			wantEnv:  map[string]string{"CLAUDE_CODE_SUBAGENT_MODEL": "inherit"},
		},
	} {
		s.Run(name, func() {
			cfg := &config.Config{ClaudeBinPath: "claude", ClaudeModel: tc.cfgModel}
			req := &agent.AgentRequest{ChannelID: "ch-1", Prompt: "hi", Model: tc.reqModel, ReviewMode: tc.reviewMode}
			cmd := buildClaudeCmd(cfg, "/work/.loop/mcp-ch-1.json", req)

			var settings struct {
				Env map[string]string `json:"env"`
			}
			require.NoError(s.T(), json.Unmarshal([]byte(cmd[slices.Index(cmd, "--settings")+1]), &settings))
			require.Equal(s.T(), tc.wantEnv, settings.Env)
		})
	}
}

// TestBuildInteractiveClaudeCmd1MContext verifies the terminal command quotes
// a [1m] model, whose brackets the shell would otherwise glob, and clears
// CLAUDE_CODE_DISABLE_1M_CONTEXT.
func (s *RunnerSuite) TestBuildInteractiveClaudeCmd1MContext() {
	cfg := &config.Config{ClaudeBinPath: "claude", ClaudeModel: "claude-opus-5-5[1m]"}
	got := BuildInteractiveClaudeCmd(cfg, "ch-1", "/work", "", "", false)
	require.Equal(s.T(), "CLAUDE_CODE_NO_FLICKER=1 claude --mcp-config /work/.loop/mcp-ch-1.json --model 'claude-opus-5-5[1m]' --dangerously-skip-permissions"+
		` --settings '{"env":{"CLAUDE_CODE_DISABLE_1M_CONTEXT":"0","CLAUDE_CODE_SUBAGENT_MODEL":"inherit"}}'`+claudeExitTrailer, got)

	// A single quote in a custom id stays inside the quoted word.
	cfg.ClaudeModel = "it's"
	require.Contains(s.T(), BuildInteractiveClaudeCmd(cfg, "ch-1", "/work", "", "", false), ` --model 'it'\''s' `)
}

// TestBuildClaudeCmdReadOnly verifies a read-only run adds its denials after the
// batch ones and leaves the shared config untouched.
func (s *RunnerSuite) TestBuildClaudeCmdReadOnly() {
	disallowed := config.DefaultBatchDisallowedTools()
	cfg := &config.Config{ClaudeBinPath: "claude", ClaudeBatchDisallowedTools: disallowed}
	req := &agent.AgentRequest{
		ChannelID: "ch-1",
		Messages:  []agent.AgentMessage{{Role: "user", Content: "learn"}},
		ReadOnly:  true,
	}

	cmd := buildClaudeCmd(cfg, "/work/.loop/mcp-ch-1.json", req)
	i := slices.Index(cmd, "--disallowedTools")
	require.NotEqual(s.T(), -1, i)
	require.Equal(s.T(), strings.Join(slices.Concat(disallowed, readOnlyDisallowedTools), ","), cmd[i+1])
	require.Contains(s.T(), cmd[i+1], "mcp__loop__prompt_shortcut")
	// quality_scan writes a snapshot row; quality_snapshot only reads one.
	require.Contains(s.T(), strings.Split(cmd[i+1], ","), "mcp__loop__quality_scan")
	require.NotContains(s.T(), strings.Split(cmd[i+1], ","), "mcp__loop__quality_snapshot")
	require.Equal(s.T(), runSettings, cmd[slices.Index(cmd, "--settings")+1])
	require.Equal(s.T(), config.DefaultBatchDisallowedTools(), cfg.ClaudeBatchDisallowedTools)

	// The built-in tools are an allowlist: only the read-only ones. The flag
	// is variadic, so it must precede another flag rather than the prompt.
	t := slices.Index(cmd, "--tools")
	require.NotEqual(s.T(), -1, t)
	require.Equal(s.T(), "Read,Grep,Glob,TodoWrite,ToolSearch", cmd[t+1])
	require.True(s.T(), strings.HasPrefix(cmd[t+2], "--"))
	require.Less(s.T(), t, slices.Index(cmd, "--print"))
}

// TestBuildClaudeCmdAllowMonitor verifies a task run keeps Monitor while the
// other batch denials stay, and leaves the shared config untouched.
func (s *RunnerSuite) TestBuildClaudeCmdAllowMonitor() {
	cfg := &config.Config{ClaudeBinPath: "claude", ClaudeBatchDisallowedTools: config.DefaultBatchDisallowedTools()}
	req := &agent.AgentRequest{
		ChannelID:    "ch-1",
		Messages:     []agent.AgentMessage{{Role: "user", Content: "task #1\nwatch"}},
		AllowMonitor: true,
	}

	cmd := buildClaudeCmd(cfg, "/work/.loop/mcp-ch-1.json", req)
	denied := strings.Split(cmd[slices.Index(cmd, "--disallowedTools")+1], ",")
	require.Equal(s.T(), []string{"ScheduleWakeup", "CronCreate", "CronDelete", "CronList", "ReportFindings"}, denied)
	require.Equal(s.T(), config.DefaultBatchDisallowedTools(), cfg.ClaudeBatchDisallowedTools)

	// Without the flag a one-shot run still denies it.
	req.AllowMonitor = false
	cmd = buildClaudeCmd(cfg, "/work/.loop/mcp-ch-1.json", req)
	require.Contains(s.T(), strings.Split(cmd[slices.Index(cmd, "--disallowedTools")+1], ","), "Monitor")
}

// TestBuildClaudeCmdReadOnlyAllowTools verifies the tools a read-only request
// allows are left out of its denials, and only those.
func (s *RunnerSuite) TestBuildClaudeCmdReadOnlyAllowTools() {
	cfg := &config.Config{ClaudeBinPath: "claude"}
	req := &agent.AgentRequest{
		ChannelID:  "ch-1",
		Messages:   []agent.AgentMessage{{Role: "user", Content: "verify"}},
		ReadOnly:   true,
		AllowTools: []string{"mcp__loop__update_review_comment", "mcp__loop__assess_review_thread"},
	}

	cmd := buildClaudeCmd(cfg, "/work/.loop/mcp-ch-1.json", req)
	denied := strings.Split(cmd[slices.Index(cmd, "--disallowedTools")+1], ",")
	require.NotContains(s.T(), denied, "mcp__loop__update_review_comment")
	require.NotContains(s.T(), denied, "mcp__loop__assess_review_thread")
	require.Contains(s.T(), denied, "mcp__loop__push_review_comment")
	require.Contains(s.T(), denied, "mcp__loop__dedup_review_findings")
	require.Contains(s.T(), denied, "mcp__loop__run_review")
	require.Contains(s.T(), denied, "mcp__loop__monitor")
	require.Contains(s.T(), denied, "mcp__loop__cancel_monitor")
	require.Len(s.T(), denied, len(readOnlyDisallowedTools)-2)
	require.Subset(s.T(), readOnlyDisallowedTools, req.AllowTools)
}

func (s *RunnerSuite) TestBuildClaudeCmdPermissionPromptTool() {
	cfg := &config.Config{ClaudeBinPath: "claude"}
	req := &agent.AgentRequest{
		ChannelID: "ch-1",
		Messages:  []agent.AgentMessage{{Role: "user", Content: "hi"}},
	}
	cmd := buildClaudeCmd(cfg, "/work/.loop/mcp-ch-1.json", req)
	// Batch mode must configure a permission-prompt-tool so Claude exposes the
	// interactive tools (AskUserQuestion/EnterPlanMode/ExitPlanMode) in --print
	// mode; it names a registered MCP tool (empty does not work).
	idx := slices.Index(cmd, "--permission-prompt-tool")
	require.GreaterOrEqual(s.T(), idx, 0, "batch cmd must set --permission-prompt-tool")
	require.Equal(s.T(), "mcp__loop__permission_prompt", cmd[idx+1])
	// The interactive terminal command must NOT carry it — interactive mode
	// already exposes these tools.
	got := BuildInteractiveClaudeCmd(cfg, "ch-1", "/work", "", "", false)
	require.NotContains(s.T(), got, "--permission-prompt-tool")
}

func (s *RunnerSuite) TestBuildClaudeCmdDisallowedTools() {
	req := &agent.AgentRequest{
		ChannelID: "ch-1",
		Messages:  []agent.AgentMessage{{Role: "user", Content: "hello"}},
	}

	// With a disallowed-tools list: a single comma-joined --disallowedTools
	// value (so the variadic flag can't swallow the trailing prompt), and the
	// prompt stays the last argument.
	cfg := &config.Config{
		ClaudeBinPath:              "claude",
		ClaudeBatchDisallowedTools: []string{"ScheduleWakeup", "CronCreate"},
	}
	cmd := buildClaudeCmd(cfg, "/work/.loop/mcp-ch-1.json", req)
	got := strings.Join(cmd, " ")
	require.Contains(s.T(), got, "--disallowedTools ScheduleWakeup,CronCreate")
	require.Equal(s.T(), "user: hello\n", cmd[len(cmd)-1])
	// The flag value is one comma-joined token, not separate args.
	idx := slices.Index(cmd, "--disallowedTools")
	require.GreaterOrEqual(s.T(), idx, 0)
	require.Equal(s.T(), "ScheduleWakeup,CronCreate", cmd[idx+1])
	// Critical: --disallowedTools is variadic, so it MUST come before --print
	// (a flag terminates the variadic). Emitted adjacent to the trailing prompt
	// it would swallow the prompt into bogus tool names.
	printIdx := slices.Index(cmd, "--print")
	require.Less(s.T(), idx, printIdx, "--disallowedTools must precede --print")

	// Empty list: no --disallowedTools flag at all.
	cfg.ClaudeBatchDisallowedTools = nil
	cmd = buildClaudeCmd(cfg, "/work/.loop/mcp-ch-1.json", req)
	require.NotContains(s.T(), strings.Join(cmd, " "), "--disallowedTools")
}

func (s *RunnerSuite) TestBuildInteractiveClaudeCmdNoDisallowedTools() {
	// The interactive terminal path must NOT carry --disallowedTools even when
	// the batch list is configured — denial is batch-only.
	cfg := &config.Config{
		ClaudeBinPath:              "claude",
		ClaudeBatchDisallowedTools: []string{"ScheduleWakeup"},
	}
	got := BuildInteractiveClaudeCmd(cfg, "ch-1", "/work", "", "", false)
	require.NotContains(s.T(), got, "--disallowedTools")
}

func (s *RunnerSuite) TestClaudeCmdBuilder() {
	tests := []struct {
		name        string
		dirPath     string
		channelID   string
		sessionID   string
		forkSession bool
		loopDir     string
		wantDir     string
		wantExtra   string
	}{
		{
			name:      "with dirPath",
			dirPath:   "/projects/myapp",
			channelID: "ch-1",
			loopDir:   "/home/user/.loop",
			wantDir:   "/projects/myapp",
		},
		{
			name:      "empty dirPath falls back to loopDir",
			dirPath:   "",
			channelID: "ch-2",
			loopDir:   "/home/user/.loop",
			wantDir:   "/home/user/.loop/ch-2/work",
		},
		{
			name:      "with session ID adds resume",
			dirPath:   "/projects/myapp",
			channelID: "ch-1",
			sessionID: "sess-resume-1",
			loopDir:   "/home/user/.loop",
			wantDir:   "/projects/myapp",
			wantExtra: " --resume sess-resume-1",
		},
		{
			name:        "with session ID and fork adds resume and fork-session",
			dirPath:     "/projects/myapp",
			channelID:   "ch-thread",
			sessionID:   "sess-parent-1",
			forkSession: true,
			loopDir:     "/home/user/.loop",
			wantDir:     "/projects/myapp",
			wantExtra:   " --resume sess-parent-1 --fork-session",
		},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			cfg := &config.Config{
				ClaudeBinPath: "claude",
				LoopDir:       tc.loopDir,
			}
			builder := NewClaudeCmdBuilder(cfg, nil)
			// The transcript exists; the missing-transcript branch has its
			// own test below.
			builder.transcriptMissing = func(string, string) bool { return false }
			got := builder.BuildInteractiveCmd(tc.channelID, tc.dirPath, "", tc.sessionID, "", tc.forkSession)
			expectedMCP := tc.wantDir + "/.loop/mcp-" + tc.channelID + ".json"
			require.Equal(s.T(), "CLAUDE_CODE_NO_FLICKER=1 claude --mcp-config "+expectedMCP+" --dangerously-skip-permissions"+tc.wantExtra+interactiveTail, got)
		})
	}
}

func (s *RunnerSuite) TestClaudeCmdBuilderBuildContinueCmd() {
	const prefix = "CLAUDE_CODE_NO_FLICKER=1 claude --mcp-config /projects/myapp/.loop/mcp-ch-1.json --dangerously-skip-permissions"
	tests := []struct {
		name       string
		sessionID  string
		transcript bool
		want       string
	}{
		{name: "known session", sessionID: "sess-1", transcript: true, want: prefix + " --resume sess-1" + interactiveTail},
		{name: "known session without transcript", sessionID: "sess-1", want: prefix + " --continue" + interactiveTail},
		{name: "unknown session", transcript: true, want: prefix + " --continue" + interactiveTail},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			builder := NewClaudeCmdBuilder(&config.Config{ClaudeBinPath: "claude", LoopDir: "/home/user/.loop"}, nil)
			builder.transcriptMissing = func(workDir, sessionID string) bool {
				require.Equal(s.T(), "/projects/myapp", workDir)
				return !tc.transcript
			}
			got := builder.BuildContinueCmd("ch-1", "/projects/myapp", "", tc.sessionID, "")
			require.Equal(s.T(), tc.want, got)
			require.NotContains(s.T(), got, "--fork-session")
		})
	}
}

func (s *RunnerSuite) TestBuildBaseClaudeCmdContinueSessionIgnoresSessionID() {
	cfg := &config.Config{ClaudeBinPath: "claude"}
	// continueSession=true wins even when a sessionID is also supplied.
	cmd := buildBaseClaudeCmd(cfg, "/work/.loop/mcp-ch-1.json", "sess-should-be-ignored", "", false, true, nil)
	got := strings.Join(cmd, " ")
	require.Contains(s.T(), got, "--continue")
	require.NotContains(s.T(), got, "--resume")
	require.NotContains(s.T(), got, "sess-should-be-ignored")
}

func (s *RunnerSuite) TestBuildBaseClaudeCmdResumeAt() {
	cfg := &config.Config{ClaudeBinPath: "claude"}
	const base = "claude --mcp-config /work/.loop/mcp-ch-1.json --dangerously-skip-permissions"
	tests := []struct {
		name    string
		session string
		fork    bool
		want    string
	}{
		{name: "fork cut at the entry", session: "sess-1", fork: true, want: base + " --resume sess-1 --fork-session --resume-session-at=uuid-1"},
		{name: "plain resume ignores it", session: "sess-1", want: base + " --resume sess-1"},
		{name: "no session ignores it", fork: true, want: base},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			cmd := buildBaseClaudeCmd(cfg, "/work/.loop/mcp-ch-1.json", tc.session, "uuid-1", tc.fork, false, nil)
			require.Equal(s.T(), tc.want, strings.Join(cmd, " "))
		})
	}
}

func (s *RunnerSuite) TestClaudeCmdBuilderProjectConfigModel() {
	// Create a temp dir with a .loop/config.json that sets claude_model.
	tmpDir := s.T().TempDir()
	loopConfigDir := filepath.Join(tmpDir, ".loop")
	require.NoError(s.T(), os.MkdirAll(loopConfigDir, 0755))
	require.NoError(s.T(), os.WriteFile(
		filepath.Join(loopConfigDir, "config.json"),
		[]byte(`{"claude_model": "claude-opus-4-6"}`),
		0644,
	))

	cfg := &config.Config{
		ClaudeBinPath: "claude",
		ClaudeModel:   "claude-sonnet-4-5-20250929",
		LoopDir:       "/home/user/.loop",
	}
	builder := NewClaudeCmdBuilder(cfg, nil)
	got := builder.BuildInteractiveCmd("ch-1", tmpDir, "", "", "", false)

	// Project config's claude_model should override the global one.
	expectedMCP := tmpDir + "/.loop/mcp-ch-1.json"
	require.Equal(s.T(), "CLAUDE_CODE_NO_FLICKER=1 claude --mcp-config "+expectedMCP+" --model 'claude-opus-4-6' --dangerously-skip-permissions"+interactiveTail, got)
}

func (s *RunnerSuite) TestClaudeCmdBuilderWritesAgentMCPConfig() {
	tmpDir := s.T().TempDir()
	loopDir := filepath.Join(tmpDir, ".loop")
	require.NoError(s.T(), os.MkdirAll(loopDir, 0755))

	cfg := &config.Config{
		ClaudeBinPath: "claude",
		LoopDir:       "/home/user/.loop",
		APIAddr:       ":8222",
		Memory:        config.MemoryConfig{Enabled: true},
	}
	builder := NewClaudeCmdBuilder(cfg, nil)
	got := builder.BuildInteractiveCmd("ch-1", tmpDir, "", "", "agent-0", false)

	// Command should reference the per-agent MCP config.
	expectedMCP := tmpDir + "/.loop/mcp-ch-1-agent-0.json"
	require.Contains(s.T(), got, "--mcp-config "+expectedMCP)

	// Verify the per-agent MCP config was written with --agent-id.
	data, err := os.ReadFile(expectedMCP)
	require.NoError(s.T(), err)
	require.Contains(s.T(), string(data), "--agent-id")
	require.Contains(s.T(), string(data), "agent-0")
}

// The agent can plant a symlink where loop writes a run's MCP config, or
// make .loop one: neither write reaches the host file it points to.
func (s *RunnerSuite) TestMCPConfigWritesStayInTheWorkDir() {
	host := filepath.Join(s.T().TempDir(), "file")
	require.NoError(s.T(), os.WriteFile(host, []byte("host"), 0o644))
	cfg := &config.Config{ClaudeBinPath: "claude", LoopDir: "/home/user/.loop", APIAddr: ":8222"}
	linked := func(at, to string) string {
		dir := s.T().TempDir()
		require.NoError(s.T(), os.MkdirAll(filepath.Join(dir, ".loop"), 0o755))
		require.NoError(s.T(), os.Symlink(to, filepath.Join(dir, ".loop", at)))
		return dir
	}

	s.runner.sys = osutil.RealSystem{}
	_, err := s.runner.writeMCPConfig(linked("mcp-ch-1.json", host), "ch-1", "http://x", "", "", nil, cfg)
	require.True(s.T(), osutil.IsEscape(err), "%v", err)

	loopLinked := s.T().TempDir()
	require.NoError(s.T(), os.Symlink(filepath.Dir(host), filepath.Join(loopLinked, ".loop")))
	_, err = s.runner.writeMCPConfig(loopLinked, "ch-1", "http://x", "", "", nil, cfg)
	require.ErrorContains(s.T(), err, "creating host directory")

	builder := NewClaudeCmdBuilder(cfg, nil)
	builder.BuildInteractiveCmd("ch-1", linked("mcp-ch-1-agent-0.json", host), "", "", "agent-0", false)

	data, err := os.ReadFile(host)
	require.NoError(s.T(), err)
	require.Equal(s.T(), "host", string(data))
	require.NoFileExists(s.T(), filepath.Join(filepath.Dir(host), "mcp-ch-1.json"))
}

func (s *RunnerSuite) TestClaudeCmdBuilderNoAgentSkipsMCPWrite() {
	cfg := &config.Config{
		ClaudeBinPath: "claude",
		LoopDir:       "/home/user/.loop",
	}
	var writeCalled bool
	builder := NewClaudeCmdBuilder(cfg, nil)
	builder.writeFileIn = func(_, name string, data []byte, perm os.FileMode) error {
		writeCalled = true
		return nil
	}
	builder.BuildInteractiveCmd("ch-1", "/projects/app", "", "", "", false)
	require.False(s.T(), writeCalled, "should not write MCP config when agentID is empty")
}

func (s *RunnerSuite) TestClaudeCmdBuilderWorktreeProjectConfig() {
	// Create parent project dir with a .loop/config.json setting claude_model.
	parentDir := s.T().TempDir()
	parentLoopDir := filepath.Join(parentDir, ".loop")
	require.NoError(s.T(), os.MkdirAll(parentLoopDir, 0755))
	require.NoError(s.T(), os.WriteFile(
		filepath.Join(parentLoopDir, "config.json"),
		[]byte(`{"claude_model": "claude-opus-4-6"}`),
		0644,
	))

	// worktreeDir has no config of its own.
	worktreeDir := s.T().TempDir()
	require.NoError(s.T(), os.MkdirAll(filepath.Join(worktreeDir, ".loop"), 0755))

	cfg := &config.Config{
		ClaudeBinPath: "claude",
		ClaudeModel:   "claude-sonnet-4-5-20250929",
		LoopDir:       "/home/user/.loop",
	}
	builder := NewClaudeCmdBuilder(cfg, nil)
	// Pass parentDirPath — should use loadWorktreeProjectConfig which
	// merges parent project config, picking up the model override.
	got := builder.BuildInteractiveCmd("ch-1", worktreeDir, parentDir, "", "", false)

	expectedMCP := worktreeDir + "/.loop/mcp-ch-1.json"
	require.Equal(s.T(), "CLAUDE_CODE_NO_FLICKER=1 claude --mcp-config "+expectedMCP+" --model 'claude-opus-4-6' --dangerously-skip-permissions"+interactiveTail, got)
}

func (s *RunnerSuite) TestCreateShellContainerWithCopyFiles() {
	ctx := context.Background()
	s.cfg.CopyFiles = []string{"~/.claude.json"}
	// Default Stat from newDefaultMockSystem returns os.ErrNotExist

	s.client.On("ContainerCreate", ctx, mock.MatchedBy(func(cfg *ContainerConfig) bool {
		return slices.Equal(cfg.Cmd, []string{"sleep", "infinity"})
	}), testContainerName).Return(testContainerID, nil)
	s.client.On("ContainerStart", ctx, testContainerID).Return(nil)

	id, err := s.runner.CreateShellContainer(ctx, "ch-1", "", "")
	require.NoError(s.T(), err)
	require.Equal(s.T(), testContainerID, id)
}

// --- Container registry integration tests ---

func (s *RunnerSuite) TestCleanupRegistryRemoveContainer() {
	ctx := context.Background()

	reg := new(MockContainerRegistry)
	s.runner.SetContainerRegistry(reg)

	s.client.On("ContainerList", ctx, InstanceLabelKey, "test-instance").Return([]string{"c1", "c2"}, nil)
	reg.On("RemoveContainer", ctx, "c1").Return(nil).Once()
	reg.On("RemoveContainer", ctx, "c2").Return(nil).Once()

	err := s.runner.Cleanup(ctx)
	require.NoError(s.T(), err)

	reg.AssertExpectations(s.T())
}

func (s *RunnerSuite) TestCleanupRegistryRemoveContainerError() {
	ctx := context.Background()

	reg := new(MockContainerRegistry)
	s.runner.SetContainerRegistry(reg)

	s.client.On("ContainerList", ctx, InstanceLabelKey, "test-instance").Return([]string{"c1"}, nil)
	reg.On("RemoveContainer", ctx, "c1").Return(errors.New("remove failed")).Once()

	err := s.runner.Cleanup(ctx)
	require.Error(s.T(), err)

	reg.AssertExpectations(s.T())
}

func (s *RunnerSuite) TestCreateShellContainerRegistersContainer() {
	ctx := context.Background()

	reg := new(MockContainerRegistry)
	s.runner.SetContainerRegistry(reg)

	reg.On("Register", mock.MatchedBy(func(info *ContainerInfo) bool {
		return info.ContainerID == testContainerID &&
			info.ChannelID == "ch-1" &&
			info.Type == ContainerTypeShell
	})).Once()

	s.client.On("ContainerCreate", ctx, mock.Anything, testContainerName).Return(testContainerID, nil)
	s.client.On("ContainerStart", ctx, testContainerID).Return(nil)

	id, err := s.runner.CreateShellContainer(ctx, "ch-1", "", "")
	require.NoError(s.T(), err)
	require.Equal(s.T(), testContainerID, id)

	reg.AssertExpectations(s.T())
}

func (s *RunnerSuite) TestRunRegistersAgentContainer() {
	ctx := context.Background()
	req := &agent.AgentRequest{
		SessionID:    "sess-1",
		Messages:     []agent.AgentMessage{{Role: "user", Content: "hello"}},
		SystemPrompt: "You are helpful",
		ChannelID:    "ch-1",
	}

	reg := new(MockContainerRegistry)
	s.runner.SetContainerRegistry(reg)

	reg.On("Register", mock.MatchedBy(func(info *ContainerInfo) bool {
		return info.ContainerID == testContainerID &&
			info.ChannelID == "ch-1" &&
			info.Type == ContainerTypeAgent
	})).Once()
	reg.On("ScheduleRemove", testContainerID, 5*time.Minute).Once()

	s.setupMockRun(ctx, mock.Anything, testContainerName, testJSONOK)

	_, err := s.runner.Run(ctx, req)
	require.NoError(s.T(), err)

	reg.AssertExpectations(s.T())
}

func (s *RunnerSuite) TestCreateShellContainerNoRegistryOnError() {
	ctx := context.Background()

	reg := new(MockContainerRegistry)
	s.runner.SetContainerRegistry(reg)

	s.client.On("ContainerCreate", ctx, mock.Anything, mock.Anything).Return("", errors.New("create failed"))

	_, err := s.runner.CreateShellContainer(ctx, "ch-1", "", "")
	require.Error(s.T(), err)

	// Registry.Register should NOT be called on error.
	reg.AssertNotCalled(s.T(), "Register", mock.Anything)
}

func (s *RunnerSuite) TestClaudeTranscriptMissing() {
	const home = "/home/testuser"
	// The path claudeTranscriptMissing must derive for the cases below.
	wantPath := filepath.Join(home, ".claude", "projects",
		osutil.EncodeClaudeProjectPath("/projects/myapp"), "sess-1.jsonl")

	homeOK := func() (string, error) { return home, nil }
	tests := []struct {
		name      string
		workDir   string
		sessionID string
		homeDir   func() (string, error)
		statErr   error
		want      bool
		wantStat  string
	}{
		{
			name:      "no session id short-circuits",
			workDir:   "/projects/myapp",
			sessionID: "",
			homeDir:   homeOK,
			want:      false,
		},
		{
			name:      "no work dir short-circuits",
			workDir:   "",
			sessionID: "sess-1",
			homeDir:   homeOK,
			want:      false,
		},
		{
			// Unknown home dir means unknown transcript path; keep --resume
			// rather than discard a conversation on a guess.
			name:      "home dir error keeps the session",
			workDir:   "/projects/myapp",
			sessionID: "sess-1",
			homeDir:   func() (string, error) { return "", errors.New("no home") },
			want:      false,
		},
		{
			name:      "transcript present",
			workDir:   "/projects/myapp",
			sessionID: "sess-1",
			homeDir:   homeOK,
			statErr:   nil,
			want:      false,
			wantStat:  wantPath,
		},
		{
			name:      "transcript pruned",
			workDir:   "/projects/myapp",
			sessionID: "sess-1",
			homeDir:   homeOK,
			statErr:   os.ErrNotExist,
			want:      true,
			wantStat:  wantPath,
		},
		{
			// A permission error is not proof of absence.
			name:      "other stat error keeps the session",
			workDir:   "/projects/myapp",
			sessionID: "sess-1",
			homeDir:   homeOK,
			statErr:   os.ErrPermission,
			want:      false,
			wantStat:  wantPath,
		},
		{
			// A session id is never a path component.
			name:      "session id is sanitized",
			workDir:   "/projects/myapp",
			sessionID: "../../etc/sess-1",
			homeDir:   homeOK,
			statErr:   os.ErrNotExist,
			want:      true,
			wantStat:  wantPath,
		},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			var gotStat string
			stat := func(name string) (os.FileInfo, error) {
				gotStat = name
				return nil, tc.statErr
			}
			got := claudeTranscriptMissing(stat, tc.homeDir, tc.workDir, tc.sessionID)
			require.Equal(s.T(), tc.want, got)
			require.Equal(s.T(), tc.wantStat, gotStat)
		})
	}
}

// TestClaudeCmdBuilderDropsResumeWhenTranscriptMissing: a pruned transcript
// would make `claude --resume` exit immediately and kill the pane, so the
// pane opens on a fresh session instead.
func (s *RunnerSuite) TestClaudeCmdBuilderDropsResumeWhenTranscriptMissing() {
	cfg := &config.Config{ClaudeBinPath: "claude", LoopDir: "/home/user/.loop"}
	builder := NewClaudeCmdBuilder(cfg, nil)
	var gotWorkDir, gotSession string
	builder.transcriptMissing = func(workDir, sessionID string) bool {
		gotWorkDir, gotSession = workDir, sessionID
		return true
	}

	got := builder.BuildInteractiveCmd("ch-1", "/projects/myapp", "", "sess-pruned", "", true)

	require.Equal(s.T(), "/projects/myapp", gotWorkDir)
	require.Equal(s.T(), "sess-pruned", gotSession)
	require.NotContains(s.T(), got, "--resume")
	require.NotContains(s.T(), got, "--fork-session")
}

// TestClaudeCmdBuilderDefaultTranscriptCheck exercises the real predicate
// NewClaudeCmdBuilder wires up: a session id with nothing on disk is dropped.
func (s *RunnerSuite) TestClaudeCmdBuilderDefaultTranscriptCheck() {
	cfg := &config.Config{ClaudeBinPath: "claude", LoopDir: "/home/user/.loop"}
	builder := NewClaudeCmdBuilder(cfg, nil)
	got := builder.BuildInteractiveCmd("ch-1", s.T().TempDir(), "", "sess-never-existed", "", true)
	require.NotContains(s.T(), got, "--resume")
}

func (s *RunnerSuite) TestCreateShellContainerHistory() {
	ctx := context.Background()
	tests := []struct {
		name string
		hist config.ShellHistoryConfig
		want bool
	}{
		{"shares the channel's history", config.ShellHistoryConfig{Docker: true, Host: true, Size: 50}, true},
		{"keeps bash's own while Docker shells' is off", config.ShellHistoryConfig{Host: true, Size: 50}, false},
		{"keeps bash's own with no size", config.ShellHistoryConfig{Docker: true, Host: true}, false},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.SetupTest()
			s.cfg.ShellHistory = tt.hist
			var got *ContainerConfig
			s.client.On("ContainerCreate", ctx, mock.MatchedBy(func(cfg *ContainerConfig) bool {
				got = cfg
				return true
			}), mock.Anything).Return(testContainerID, nil)
			s.client.On("ContainerStart", ctx, testContainerID).Return(nil)

			_, err := s.runner.CreateShellContainer(ctx, "ch-1", "/home/testuser/proj", "")
			require.NoError(s.T(), err)
			require.Equal(s.T(), tt.want, slices.Contains(got.Env, EnvShellHistory+"=1"))
		})
	}
}
