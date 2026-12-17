package api

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/radutopala/loop/internal/db"
)

func (s *ServerSuite) TestGitStatusCode() {
	for _, tt := range []struct{ xy, want string }{
		{"??", "U"}, {"!!", "I"},
		{"UU", "C"}, {"AA", "C"}, {"DD", "C"}, {"AU", "C"}, {"UD", "C"},
		{"D ", "D"}, {" D", "D"}, {"MD", "D"},
		{"R ", "R"}, {"RM", "R"},
		{"A ", "A"}, {"AM", "A"}, {"C ", "A"},
		{" M", "M"}, {"M ", "M"}, {"MM", "M"}, {" T", "M"},
	} {
		s.Run(tt.xy, func() {
			require.Equal(s.T(), tt.want, gitStatusCode(tt.xy[0], tt.xy[1]))
		})
	}
}

func (s *ServerSuite) TestParseGitStatus() {
	files := map[string]string{}
	out := " M sub/a.txt\x00R  sub/c.txt\x00sub/b.txt\x00C  sub/d.txt\x00sub/a.txt\x00?? sub/deep/\x00!! sub/ign/\x00 M other/x\x00?? sub/\x00x\x00"
	parseGitStatus(out, "sub/", files)
	require.Equal(s.T(), map[string]string{
		"a.txt": "M", "c.txt": "R", "d.txt": "A", "deep/": "U", "ign/": "I",
	}, files)
}

func (s *ServerSuite) TestFilesGitStatus() {
	git := func(dir string, args ...string) {
		cmd := exec.Command("git", append([]string{"-c", "user.email=t@example.com", "-c", "user.name=t", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
		out, err := cmd.CombinedOutput()
		require.NoError(s.T(), err, string(out))
	}
	write := func(path, content string) {
		require.NoError(s.T(), os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(s.T(), os.WriteFile(path, []byte(content), 0o644))
	}
	repo := func() string {
		dir := s.T().TempDir()
		write(filepath.Join(dir, "sub", "a.txt"), "a")
		write(filepath.Join(dir, "sub", "b.txt"), "b")
		write(filepath.Join(dir, "top.txt"), "t")
		write(filepath.Join(dir, ".gitignore"), "*.log\n")
		git(dir, "init", "-q")
		git(dir, "add", "-A")
		git(dir, "commit", "-qm", "init")
		write(filepath.Join(dir, "sub", "a.txt"), "a2")
		write(filepath.Join(dir, "sub", "new", "n.txt"), "n")
		write(filepath.Join(dir, "sub", "x.log"), "l")
		write(filepath.Join(dir, "top.txt"), "t2")
		git(dir, "mv", "sub/b.txt", "sub/c.txt")
		return dir
	}
	tests := []struct {
		name string
		root func() string
		want map[string]string
	}{
		{name: "the whole repo", root: repo, want: map[string]string{
			"sub/a.txt": "M", "sub/c.txt": "R", "sub/new/": "U", "sub/x.log": "I", "top.txt": "M",
		}},
		{name: "a dir in the repo", root: func() string { return filepath.Join(repo(), "sub") }, want: map[string]string{
			"a.txt": "M", "c.txt": "R", "new/": "U", "x.log": "I",
		}},
		{name: "not a repo", root: func() string { return s.T().TempDir() }, want: map[string]string{}},
		{name: "a broken repo", root: func() string {
			dir := s.T().TempDir()
			write(filepath.Join(dir, ".git"), "gitdir: nowhere")
			return dir
		}, want: map[string]string{}},
		{name: "a broken index", root: func() string {
			dir := repo()
			write(filepath.Join(dir, ".git", "index"), "garbage")
			return dir
		}, want: map[string]string{}},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.SetupTest()
			dir := tt.root()
			s.store.On("GetChannel", mock.Anything, "ch-1").Return(&db.Channel{ChannelID: "ch-1", DirPath: dir}, nil)
			s.store.On("ListChannels", mock.Anything).Return(([]*db.Channel)(nil), nil)

			rec := s.testRequest("GET", "/api/channels/ch-1/files/git-status", "")
			require.Equal(s.T(), http.StatusOK, rec.Code, rec.Body.String())
			var got gitStatusResponse
			require.NoError(s.T(), json.Unmarshal(rec.Body.Bytes(), &got))
			require.Equal(s.T(), tt.want, got.Files)
		})
	}
}

func (s *ServerSuite) TestFilesGitStatus_BadRoot() {
	s.store.On("GetChannel", mock.Anything, "ch-1").Return(&db.Channel{ChannelID: "ch-1", DirPath: s.T().TempDir()}, nil)
	s.store.On("ListChannels", mock.Anything).Return(([]*db.Channel)(nil), nil)
	rec := s.testRequest("GET", "/api/channels/ch-1/files/git-status?root=5", "")
	require.Equal(s.T(), http.StatusBadRequest, rec.Code)
}

func (s *ServerSuite) TestFilesGitStatus_NotConfigured() {
	srv := nilServer()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/channels/{id}/files/git-status", srv.handleFilesGitStatus)

	req, _ := http.NewRequestWithContext(context.Background(), "GET", "/api/channels/ch-1/files/git-status", nil)
	rec := newRecorder()
	mux.ServeHTTP(rec, req)
	require.Equal(s.T(), http.StatusNotImplemented, rec.Code)
}
