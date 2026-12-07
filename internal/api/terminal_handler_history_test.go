package api

import (
	"errors"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/radutopala/loop/internal/config"
	"github.com/radutopala/loop/internal/db"
	"github.com/radutopala/loop/internal/shellhistory"
	"github.com/radutopala/loop/internal/terminal"
	"github.com/radutopala/loop/internal/testutil"
)

func (s *TerminalHandlerSuite) TestCreateHostSessionHistory() {
	const loopDir = "/loop"
	project := "/home/user/proj"
	channelEnv := []string{
		shellhistory.EnvChannel + "=ch-1",
		terminal.EnvHistoryShim + "=/loop/zsh",
		shellhistory.EnvBin + "=/usr/local/bin/loop",
	}
	cfg500 := func() (*config.Config, error) {
		return &config.Config{ShellHistory: config.ShellHistoryConfig{Docker: true, Host: true, Size: 500}}, nil
	}

	tests := []struct {
		name      string
		channelID string
		loopDir   string
		load      func() (*config.Config, error)
		exeErr    error
		wantDir   string
		wantEnv   []string
	}{
		{
			name:      "a channel's shell shares its history",
			channelID: "ch-1",
			loopDir:   loopDir,
			load:      cfg500,
			wantDir:   project,
			wantEnv:   channelEnv,
		},
		{
			name:      "without its own binary the shell runs the loop on its PATH",
			channelID: "ch-1",
			loopDir:   loopDir,
			load:      cfg500,
			exeErr:    errors.New("no exe"),
			wantDir:   project,
			wantEnv:   channelEnv[:2],
		},
		{
			name:    "a shell outside a channel keeps its own",
			loopDir: loopDir,
			load:    cfg500,
			wantDir: "/home/user",
		},
		{
			name:      "no history size leaves the shell's own",
			channelID: "ch-1",
			loopDir:   loopDir,
			load:      func() (*config.Config, error) { return &config.Config{}, nil },
			wantDir:   project,
		},
		{
			name:      "host shells' history off leaves the shell's own",
			channelID: "ch-1",
			loopDir:   loopDir,
			load: func() (*config.Config, error) {
				return &config.Config{ShellHistory: config.ShellHistoryConfig{Docker: true, Size: 500}}, nil
			},
			wantDir: project,
		},
		{
			name:      "an unreadable config leaves the shell's own",
			channelID: "ch-1",
			loopDir:   loopDir,
			load:      func() (*config.Config, error) { return nil, errors.New("bad config") },
			wantDir:   project,
		},
		{
			name:      "no loop dir leaves the shell's own",
			channelID: "ch-1",
			load:      cfg500,
			wantDir:   project,
		},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.SetupTest()
			s.T().Setenv("HOME", "/home/user")
			hostMgr := new(MockTerminalManager)
			s.srv.SetHostTerminalManager(hostMgr)
			s.srv.loopDir = tt.loopDir
			s.srv.configs.load = tt.load
			sys := new(testutil.MockSystem)
			sys.On("Executable").Return("/usr/local/bin/loop", tt.exeErr).Maybe()
			s.srv.sys = sys

			store := new(MockChannelLister)
			store.On("GetChannel", mock.Anything, "ch-1").Return(&db.Channel{ChannelID: "ch-1", DirPath: project}, nil).Maybe()
			s.srv.store = store

			outCh := make(chan []byte, 1)
			doneCh := make(chan struct{})
			defer close(doneCh)
			hostMgr.On("CreateSessionWithEnv", mock.Anything, tt.wantDir, []string(nil), tt.wantEnv).
				Return("host-1", (<-chan []byte)(outCh), []byte(nil), (<-chan struct{})(doneCh), nil)
			hostMgr.On("DetachSession", mock.Anything, mock.Anything).Return(nil).Maybe()

			conn, ts := s.dialWS()
			defer ts.Close()
			defer conn.Close()

			sendControl(s.T(), conn, wsControlMessage{Type: "create", ChannelID: tt.channelID, Target: "host"})

			require.Equal(s.T(), "created", readStatusMsg(s.T(), conn).Type)
			hostMgr.AssertExpectations(s.T())
		})
	}
}

func (s *TerminalHandlerSuite) TestShellHistoryEnvWithoutSource() {
	require.Nil(s.T(), (&terminalWSConn{}).shellHistoryEnv("ch-1"))
}
