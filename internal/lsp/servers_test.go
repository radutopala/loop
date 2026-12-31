package lsp

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

type ServersSuite struct {
	suite.Suite
}

func TestServersSuite(t *testing.T) {
	suite.Run(t, new(ServersSuite))
}

func (s *ServersSuite) TestLookup() {
	tests := []struct {
		language string
		cmd      []string
		env      []string
		ok       bool
	}{
		{language: "blood", cmd: []string{"blood", "lsp"}, ok: true},
		{language: "go", cmd: []string{"gopls"}, env: []string{"GOTOOLCHAIN=local"}, ok: true},
		{language: "python", cmd: []string{"basedpyright-langserver", "--stdio"}, ok: true},
		{language: "rust", cmd: []string{"rust-analyzer"}, ok: true},
		{language: "typescript", cmd: []string{"tsgo", "--lsp", "--stdio"}, ok: true},
		{language: "cobol"},
	}
	for _, tt := range tests {
		s.Run(tt.language, func() {
			srv, ok := Lookup(tt.language)
			require.Equal(s.T(), tt.ok, ok)
			if ok {
				require.Equal(s.T(), tt.cmd, srv.Cmd())
				require.Equal(s.T(), tt.env, srv.Env)
			}
		})
	}
	require.Equal(s.T(), []string{"blood", "go", "python", "rust", "typescript"}, Languages())
}

func (s *ServersSuite) TestWatches() {
	tests := []struct {
		language string
		path     string
		want     bool
	}{
		{"blood", "src/main.blood", true},
		{"blood", "package.blood", true},
		{"blood", "main.go", false},
		{"go", "internal/api/server.go", true},
		{"go", "go.mod", true},
		{"go", "sub/go.sum", true},
		{"go", "README.md", false},
		{"python", "pkg/mod.py", true},
		{"python", "stubs/x.pyi", true},
		{"python", "pyproject.toml", true},
		{"python", "main.go", false},
		{"rust", "src/lib.rs", true},
		{"rust", "Cargo.toml", true},
		{"rust", "Cargo.lock", true},
		{"rust", "x.py", false},
		{"typescript", "src/app.ts", true},
		{"typescript", "src/App.tsx", true},
		{"typescript", "lib/util.mjs", true},
		{"typescript", "tsconfig.json", true},
		{"typescript", "package.json", true},
		{"typescript", "main.go", false},
	}
	for _, tt := range tests {
		s.Run(tt.language+" "+tt.path, func() {
			srv, _ := Lookup(tt.language)
			require.Equal(s.T(), tt.want, srv.Watches(tt.path))
		})
	}
}

func (s *ServersSuite) TestProbe() {
	cmd := probeCmd()
	require.Equal(s.T(), []string{"/bin/sh", "-c", probeScript, "sh", "blood", "gopls", "basedpyright-langserver", "rust-analyzer", "tsgo"}, cmd)
	require.Equal(s.T(), map[string]bool{"gopls": true, "rust-analyzer": true}, parseProbe("gopls\n\n rust-analyzer \n"))
	require.Empty(s.T(), parseProbe(""))
}
