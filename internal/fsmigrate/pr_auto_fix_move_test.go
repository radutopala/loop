package fsmigrate

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/stretchr/testify/require"
)

// --- pr_auto_fix_move_test covers the migration that moves pr.auto_fix to
// pr.events.checks_failed.enabled.

func (s *FSMigrateSuite) TestMovePRAutoFix() {
	tests := []struct {
		name     string
		config   string
		expected string
	}{
		{
			name: "in place, with its comments",
			config: `{
  "pr": {
    // fix my own failures
    "auto_fix": false, // for now
    "poll_sec": 10
  }
}`,
			expected: `{
  "pr": {
    // fix my own failures
    "events": {"checks_failed": {"enabled": false}}, // for now
    "poll_sec": 10
  }
}`,
		},
		{
			name:     "joins an events object",
			config:   `{"pr": {"auto_fix": true, "events": {"conflict": {"enabled": true}}}}`,
			expected: `{"pr": { "events": {"conflict": {"enabled": true}, "checks_failed": {"enabled": true}}}}`,
		},
		{
			name: "joins a multi-line checks_failed object",
			config: `{"pr": {"auto_fix": false, "events": {
  "checks_failed": {
    "prompt": "fix it"
  }
}}}`,
			expected: `{"pr": { "events": {
  "checks_failed": {
    "prompt": "fix it",
    "enabled": false
  }
}}}`,
		},
		{
			name:     "the new key set already wins",
			config:   `{"pr": {"auto_fix": false, "events": {"checks_failed": {"enabled": true}}}}`,
			expected: `{"pr": { "events": {"checks_failed": {"enabled": true}}}}`,
		},
		{
			name:     "checks_failed isn't an object",
			config:   `{"pr": {"auto_fix": false, "events": {"checks_failed": true}}}`,
			expected: `{"pr": { "events": {"checks_failed": true}}}`,
		},
		{
			name:     "events isn't an object",
			config:   `{"pr": {"auto_fix": false, "events": 1}}`,
			expected: `{"pr": { "events": 1}}`,
		},
		{
			name:     "key given twice",
			config:   `{"pr": {"auto_fix": false, "auto_fix": true}}`,
			expected: `{"pr": {"events": {"checks_failed": {"enabled": false}}}}`,
		},
		{
			name: "commented-out copy from the example config",
			config: `{
  "api_addr": ":8222",
  //"pr": {
  //  "auto_fix": false,
  //  "merge_method": "rebase"
  //},
  "log_level": "debug"
}`,
			expected: `{
  "api_addr": ":8222",
  //"pr": {
  //  "events": {"checks_failed": {"enabled": false}},
  //  "merge_method": "rebase"
  //},
  "log_level": "debug"
}`,
		},
		{
			name: "commented-out copy inside the pr block",
			config: `{"pr": {
  //"auto_fix" : true
  "poll_sec": 5
}}`,
			expected: `{"pr": {
  //"events" : {"checks_failed": {"enabled": true}}
  "poll_sec": 5
}}`,
		},
		{
			name: "commented-out copy in an array",
			config: `{"x": [
  // "auto_fix": true
  1
]}`,
			expected: `{"x": [
  // "events": {"checks_failed": {"enabled": true}}
  1
]}`,
		},
	}

	for _, tt := range tests {
		s.Run(tt.name, func() {
			sys := newFakeSystem()
			configPath := filepath.Join("/loop", "config.json")
			sys.files[configPath] = []byte(tt.config)

			require.NoError(s.T(), movePRAutoFix(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"}))
			require.Equal(s.T(), tt.expected, string(sys.files[configPath]))
		})
	}
}

func (s *FSMigrateSuite) TestMovePRAutoFixMigratesProjectsAndTrust() {
	sys := newFakeSystem()
	globalPath := "/loop/config.json"
	projectPath := filepath.Join("/work/project", ".loop", "config.json")
	sys.files[globalPath] = []byte(`{"pr": {"poll_sec": 30}}`)
	sys.files[projectPath] = []byte(`{"pr": {"auto_fix": false}}`)

	var moved []string
	err := movePRAutoFix(context.Background(), &Ctx{
		Sys:         sys,
		LoopDir:     "/loop",
		ProjectDirs: []string{"/work/project", "/work/no-config"},
		RenameTrustedField: func(from, to string) error {
			moved = append(moved, from+"->"+to)
			return nil
		},
	})
	require.NoError(s.T(), err)
	require.Equal(s.T(), `{"pr": {"poll_sec": 30}}`, string(sys.files[globalPath]))
	require.Equal(s.T(), `{"pr": {"events": {"checks_failed": {"enabled": false}}}}`, string(sys.files[projectPath]))
	require.Equal(s.T(), []string{"pr.auto_fix->pr.events.checks_failed.enabled"}, moved)
}

func (s *FSMigrateSuite) TestMovePRAutoFixNoOps() {
	tests := []struct {
		name   string
		config string
		absent bool
	}{
		{name: "config is missing", absent: true},
		{name: "no pr block", config: `{"api_addr": ":8222"}`},
		{name: "pr isn't an object", config: `{"pr": true}`},
		{name: "key only elsewhere", config: `{"review": {"auto_fix": true}}`},
		{name: "comment mentions it unquoted", config: `{
  // auto_fix is an event now
  "api_addr": ":8222"
}`},
	}

	for _, tt := range tests {
		s.Run(tt.name, func() {
			sys := newFakeSystem()
			configPath := "/loop/config.json"
			if !tt.absent {
				sys.files[configPath] = []byte(tt.config)
			}
			// A write of any kind would be a change the migration had no
			// business making.
			sys.writeErr[configPath+".tmp"] = errors.New("must not write")

			require.NoError(s.T(), movePRAutoFix(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"}))
			if !tt.absent {
				require.Equal(s.T(), tt.config, string(sys.files[configPath]))
			}
		})
	}
}

func (s *FSMigrateSuite) TestMovePRAutoFixErrors() {
	configPath := "/loop/config.json"
	tests := []struct {
		name    string
		setup   func(*fakeSystem)
		trust   error
		wantErr string
	}{
		{
			name:    "config cannot be read",
			setup:   func(f *fakeSystem) { f.readErr[configPath] = errors.New("permission denied") },
			wantErr: "reading /loop/config.json",
		},
		{
			name:    "config is not an object",
			setup:   func(f *fakeSystem) { f.files[configPath] = []byte(`[true]`) },
			wantErr: "expected JSON object at top level",
		},
		{
			name: "moved config cannot be written",
			setup: func(f *fakeSystem) {
				f.files[configPath] = []byte(`{"pr": {"auto_fix": true}}`)
				f.writeErr[configPath+".tmp"] = errors.New("read-only file system")
			},
			wantErr: "writing /loop/config.json",
		},
		{
			name:    "trust cannot be moved",
			setup:   func(*fakeSystem) {},
			trust:   errors.New("trust file locked"),
			wantErr: "trust file locked",
		},
	}

	for _, tt := range tests {
		s.Run(tt.name, func() {
			sys := newFakeSystem()
			tt.setup(sys)

			err := movePRAutoFix(context.Background(), &Ctx{
				Sys:                sys,
				LoopDir:            "/loop",
				RenameTrustedField: func(string, string) error { return tt.trust },
			})
			require.ErrorContains(s.T(), err, tt.wantErr)
		})
	}
}
