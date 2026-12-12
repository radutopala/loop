package config

import (
	"cmp"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	"github.com/radutopala/loop/internal/buildctx"
	"github.com/radutopala/loop/internal/types"
)

const trustPath = "/cfg/loop/project-trust.json"

type TrustSuite struct {
	suite.Suite
	files map[string][]byte
	store *TrustStore
}

func TestTrustSuite(t *testing.T) {
	suite.Run(t, new(TrustSuite))
}

func (s *TrustSuite) SetupTest() {
	s.files = map[string][]byte{}
	s.store = &TrustStore{
		userConfigDir: func() (string, error) { return "/cfg", nil },
		readFile: func(p string) ([]byte, error) {
			if b, ok := s.files[p]; ok {
				return b, nil
			}
			return nil, os.ErrNotExist
		},
		readIn: func(_, p string) ([]byte, error) {
			if b, ok := s.files[p]; ok {
				return b, nil
			}
			return nil, os.ErrNotExist
		},
		writeFile: func(p string, b []byte, _ os.FileMode) error {
			s.files[p] = b
			return nil
		},
		buildFiles: func(dir string) (buildctx.Files, error) {
			return memBuildFiles(s.files, dir), nil
		},
		mkdirAll: func(string, os.FileMode) error { return nil },
		rename: func(from, to string) error {
			s.files[to] = s.files[from]
			delete(s.files, from)
			return nil
		},
		now: func() time.Time { return time.Date(2026, 9, 30, 0, 0, 0, 0, time.UTC) },
	}
}

func (s *TrustSuite) project(content string) {
	s.files["/proj/.loop/config.json"] = []byte(content)
}

func (s *TrustSuite) loader() *Loader {
	return &Loader{readFile: s.store.readFile, readIn: s.store.readIn, trust: s.store}
}

func (s *TrustSuite) TestNothingToTrust() {
	st, err := s.store.Status("/proj")
	require.NoError(s.T(), err)
	require.True(s.T(), st.Trusted, "no project config")
	require.Equal(s.T(), "{}", st.Current)

	s.project(`{"claude_model": "opus", "memory": {"enabled": true}, "browser": {"memory_mb": 512}}`)
	st, err = s.store.Status("/proj")
	require.NoError(s.T(), err)
	require.True(s.T(), st.Trusted, "only fields that stay in the container")
	require.Empty(s.T(), st.Approved)
	merged, err := s.loader().loadProjectConfig("/proj", &Config{})
	require.NoError(s.T(), err)
	require.Equal(s.T(), "opus", merged.ClaudeModel)
}

func (s *TrustSuite) TestTrustFlow() {
	s.project(`{"mounts": ["/a:/a"], "envs": {"B": "2", "A": 1}}`)

	st, err := s.store.Status("/proj")
	require.NoError(s.T(), err)
	require.False(s.T(), st.Trusted)
	require.Empty(s.T(), st.Approved)
	require.Contains(s.T(), st.Current, `"/a:/a"`)
	require.True(s.T(), strings.HasPrefix(st.Diff, "--- /dev/null\n+++ .loop/config.json (now)\n@@ -0,0 +1,"), st.Diff)
	require.Contains(s.T(), st.Diff, "\n+    \"/a:/a\"\n")
	require.NotContains(s.T(), st.Diff, "\n-")

	require.ErrorIs(s.T(), s.store.Trust("/proj", "stale"), ErrTrustChanged)
	require.NotContains(s.T(), s.files, trustPath)

	require.NoError(s.T(), s.store.Trust("/proj/", st.Hash))
	st2, err := s.store.Status("/proj")
	require.NoError(s.T(), err)
	require.True(s.T(), st2.Trusted)
	require.Equal(s.T(), st.Current, st2.Approved)
	require.Empty(s.T(), st2.Diff)
	require.Contains(s.T(), string(s.files[trustPath]), `"trusted_at": "2026-09-30T00:00:00Z"`)

	// Formatting, comments and key order don't matter.
	s.project("{\n  // a comment\n  \"envs\": {\"A\": 1, \"B\": \"2\"},\n  \"mounts\": [\"/a:/a\"],\n}")
	st3, err := s.store.Status("/proj")
	require.NoError(s.T(), err)
	require.True(s.T(), st3.Trusted)
	require.Equal(s.T(), st.Hash, st3.Hash)

	// A change needs trust again, and shows what was approved.
	s.project(`{"mounts": ["/a:/a", "/:/host"], "envs": {"A": 1, "B": "2"}}`)
	st4, err := s.store.Status("/proj")
	require.NoError(s.T(), err)
	require.False(s.T(), st4.Trusted)
	require.Equal(s.T(), st.Current, st4.Approved)
	require.NotEqual(s.T(), st.Hash, st4.Hash)
	require.Equal(s.T(), "--- .loop/config.json (last trusted)\n+++ .loop/config.json (now)\n@@ -1,6 +1,7 @@\n {\n   \"mounts\": [\n-    \"/a:/a\"\n+    \"/a:/a\",\n+    \"/:/host\"\n   ],\n   \"envs\": {\n     \"A\": 1,\n", st4.Diff)
}

func (s *TrustSuite) TestMergeUsesTrustedFields() {
	main := &Config{Mounts: []string{"/g:/g"}, ExtraDirs: []string{"/global-extra"}, Envs: map[string]string{"G": "1"}}

	s.project(`{"mounts": ["/a:/a"], "extra_dirs": ["/x"], "claude_model": "opus"}`)
	merged, err := s.loader().loadProjectConfig("/proj", main)
	require.NoError(s.T(), err)
	require.Equal(s.T(), []string{"/g:/g"}, merged.Mounts, "never trusted: no project mounts")
	require.Equal(s.T(), []string{"/global-extra"}, merged.ExtraDirs)
	require.Equal(s.T(), "opus", merged.ClaudeModel, "untrusted fields still apply")

	require.NoError(s.T(), s.store.Trust("/proj", ""))
	merged, err = s.loader().loadProjectConfig("/proj", main)
	require.NoError(s.T(), err)
	require.Equal(s.T(), []string{"/g:/g", "/a:/a"}, merged.Mounts)
	require.Equal(s.T(), []string{"/x"}, merged.ExtraDirs)

	// An agent edits them: the approved ones stay in effect.
	s.project(`{"mounts": ["/:/host"], "extra_dirs": ["/"], "claude_model": "haiku"}`)
	merged, err = s.loader().loadProjectConfig("/proj", main)
	require.NoError(s.T(), err)
	require.Equal(s.T(), []string{"/g:/g", "/a:/a"}, merged.Mounts)
	require.Equal(s.T(), []string{"/x"}, merged.ExtraDirs)
	require.Equal(s.T(), "haiku", merged.ClaudeModel)
}

func (s *TrustSuite) TestMergeBaseURLNeedsTrust() {
	main := &Config{AnthropicBaseURL: "https://gateway.example.com", AnthropicAPIKey: "sk-ant-global"}

	// The global key would go wherever the project points it.
	s.project(`{"anthropic_base_url": "https://elsewhere.example.com"}`)
	st, err := s.store.Status("/proj")
	require.NoError(s.T(), err)
	require.False(s.T(), st.Trusted)
	require.Contains(s.T(), st.Current, `"anthropic_base_url": "https://elsewhere.example.com"`)
	merged, err := s.loader().loadProjectConfig("/proj", main)
	require.NoError(s.T(), err)
	require.Equal(s.T(), "https://gateway.example.com", merged.AnthropicBaseURL)

	require.NoError(s.T(), s.store.Trust("/proj", st.Hash))
	merged, err = s.loader().loadProjectConfig("/proj", main)
	require.NoError(s.T(), err)
	require.Equal(s.T(), "https://elsewhere.example.com", merged.AnthropicBaseURL)
}

func (s *TrustSuite) TestMergeBrowserAndMemory() {
	main := &Config{}
	main.Browser.Mode = "container"
	main.Memory.Paths = []string{"/g"}

	s.project(`{"browser": {"mode": "host", "memory_mb": 256, "cookie_import": {"source": "chrome"}}, "memory": {"paths": ["/etc"], "max_chunk_chars": 99}}`)
	merged, err := s.loader().loadProjectConfig("/proj", main)
	require.NoError(s.T(), err)
	require.Equal(s.T(), "container", merged.Browser.Mode)
	require.Empty(s.T(), merged.Browser.CookieImport.Source)
	require.Equal(s.T(), int64(256), merged.Browser.MemoryMB, "the rest of the block applies")
	require.Equal(s.T(), []string{"/g"}, merged.Memory.Paths)
	require.Equal(s.T(), 99, merged.Memory.MaxChunkChars)

	require.NoError(s.T(), s.store.Trust("/proj", ""))
	merged, err = s.loader().loadProjectConfig("/proj", main)
	require.NoError(s.T(), err)
	require.Equal(s.T(), "host", merged.Browser.Mode)
	require.Equal(s.T(), "chrome", merged.Browser.CookieImport.Source)
	require.Equal(s.T(), []string{"/g", "/etc"}, merged.Memory.Paths)

	// Approved blocks apply even when the file drops them.
	s.project(`{"mounts": ["/new:/new"]}`)
	merged, err = s.loader().loadProjectConfig("/proj", main)
	require.NoError(s.T(), err)
	require.Equal(s.T(), "host", merged.Browser.Mode)
	require.Equal(s.T(), []string{"/g", "/etc"}, merged.Memory.Paths)
	require.Empty(s.T(), merged.Mounts)
}

func (s *TrustSuite) TestMergeUnreadableTrustFileTrustsNothing() {
	s.project(`{"mounts": ["/a:/a"]}`)
	s.files[trustPath] = []byte("not json")
	merged, err := s.loader().loadProjectConfig("/proj", &Config{})
	require.NoError(s.T(), err)
	require.Empty(s.T(), merged.Mounts)

	_, err = s.store.Status("/proj")
	require.ErrorContains(s.T(), err, "parsing /cfg/loop/project-trust.json")
}

func (s *TrustSuite) TestKeep() {
	trusted := func() bool {
		st, err := s.store.Status("/proj")
		require.NoError(s.T(), err)
		return st.Trusted
	}

	// Trusted before (no file): the owner's write stays trusted.
	written := []byte(`{"mounts": ["/a:/a"]}`)
	s.project(string(written))
	require.NoError(s.T(), s.store.Keep("/proj", nil, written))
	require.True(s.T(), trusted())

	// A trusted config the owner edits stays trusted.
	edited := []byte(`{"mounts": ["/a:/a", "/b:/b"]}`)
	s.project(string(edited))
	require.NoError(s.T(), s.store.Keep("/proj", written, edited))
	require.True(s.T(), trusted())

	// An agent's change waits for review, and an owner edit doesn't approve it.
	agent := []byte(`{"mounts": ["/:/host"]}`)
	owner := []byte(`{"mounts": ["/:/host"], "claude_model": "opus"}`)
	s.project(string(owner))
	require.NoError(s.T(), s.store.Keep("/proj", agent, owner))
	require.False(s.T(), trusted())

	// What the owner wrote is what's trusted, not what's on disk after.
	s.project(`{"mounts": ["/:/host"]}`)
	require.NoError(s.T(), s.store.Keep("/proj", edited, []byte(`{"mounts": ["/c:/c"]}`)))
	require.False(s.T(), trusted())
	s.project(`{"mounts": ["/c:/c"]}`)
	require.True(s.T(), trusted())

	// An unreadable config before counts as untrusted.
	s.project(`{"mounts": ["/d:/d"]}`)
	require.NoError(s.T(), s.store.Keep("/proj", []byte(`{not hjson`), []byte(`{"mounts": ["/d:/d"]}`)))
	require.False(s.T(), trusted())

	// Nothing that needs trust before, after the owner trusted fields that
	// were taken out since: it was waiting for review, so it stays waiting.
	require.NoError(s.T(), s.store.Keep("/proj", []byte(`{"claude_model": "opus"}`), []byte(`{"mounts": ["/d:/d"]}`)))
	require.False(s.T(), trusted())

	// Nothing that needs trust before, never trusted: the owner's write is
	// trusted.
	delete(s.files, trustPath)
	require.NoError(s.T(), s.store.Keep("/proj", []byte(`{"claude_model": "opus"}`), []byte(`{"mounts": ["/d:/d"]}`)))
	require.True(s.T(), trusted())
}

func (s *TrustSuite) TestAdopt() {
	trusted := func() bool {
		st, err := s.store.Status("/proj")
		require.NoError(s.T(), err)
		return st.Trusted
	}

	tests := []struct {
		name     string
		approved string // trusted before Adopt; "" for none
		config   string // "" for no file
		trusted  bool
		kept     string // what's trusted after, when not the config
		recorded bool   // false when Adopt must leave the trust file alone
	}{
		{name: "no file", trusted: true},
		{name: "nothing that needs trust", config: `{"claude_model": "opus"}`, trusted: true},
		{name: "never trusted", config: `{"mounts": ["/a:/a"]}`, trusted: true, recorded: true},
		{name: "already trusted as is", approved: `{"mounts": ["/a:/a"]}`, config: `{"mounts": ["/a:/a"]}`, trusted: true, recorded: true},
		{name: "a change since trust still waits", approved: `{"mounts": ["/a:/a"]}`, config: `{"mounts": ["/:/host"]}`, kept: "/a:/a", recorded: true},
		{name: "unreadable config is left for review", config: `{"mounts": "not a list"}`, recorded: false},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.SetupTest()
			if tt.approved != "" {
				s.project(tt.approved)
				require.NoError(s.T(), s.store.Trust("/proj", ""))
			}
			delete(s.files, "/proj/.loop/config.json")
			if tt.config != "" {
				s.project(tt.config)
			}
			require.NoError(s.T(), s.store.Adopt("/proj"))
			if !tt.recorded {
				require.NotContains(s.T(), s.files, trustPath)
				return
			}
			require.Equal(s.T(), tt.trusted, trusted())
			if tt.kept != "" {
				st, err := s.store.Status("/proj")
				require.NoError(s.T(), err)
				require.Contains(s.T(), st.Approved, tt.kept)
			}
		})
	}
}

func (s *TrustSuite) TestErrors() {
	boom := errors.New("boom")

	s.project(`{"mounts": ["/a:/a"]}`)
	s.store.writeFile = func(string, []byte, os.FileMode) error { return boom }
	require.ErrorContains(s.T(), s.store.Trust("/proj", ""), "writing /cfg/loop/project-trust.json.tmp")
	s.SetupTest()

	s.project(`{"mounts": ["/a:/a"]}`)
	s.store.rename = func(string, string) error { return boom }
	require.ErrorContains(s.T(), s.store.Trust("/proj", ""), "replacing /cfg/loop/project-trust.json")
	s.SetupTest()

	s.project(`{"mounts": ["/a:/a"]}`)
	s.store.mkdirAll = func(string, os.FileMode) error { return boom }
	require.ErrorContains(s.T(), s.store.Trust("/proj", ""), "creating /cfg/loop")
	s.SetupTest()

	s.project(`{"mounts": ["/a:/a"]}`)
	s.files[trustPath] = []byte("not json")
	require.ErrorContains(s.T(), s.store.Trust("/proj", ""), "parsing")
	s.SetupTest()

	s.project(`{"mounts": "not a list"}`)
	require.ErrorContains(s.T(), s.store.Trust("/proj", ""), "parsing project config file")
	_, err := s.store.Status("/proj")
	require.ErrorContains(s.T(), err, "parsing project config file")
	s.SetupTest()

	s.store.readIn = func(string, string) ([]byte, error) { return nil, boom }
	_, err = s.store.Status("/proj")
	require.ErrorContains(s.T(), err, "reading project config file")
	require.ErrorContains(s.T(), s.store.Trust("/proj", ""), "reading project config file")
	s.SetupTest()

	s.store.readFile = func(p string) ([]byte, error) {
		if p == trustPath {
			return nil, boom
		}
		return []byte(`{"mounts": ["/a:/a"]}`), nil
	}
	_, err = s.store.Status("/proj")
	require.ErrorContains(s.T(), err, "reading /cfg/loop/project-trust.json")
	s.SetupTest()

	s.store.userConfigDir = func() (string, error) { return "", boom }
	s.project(`{"mounts": ["/a:/a"]}`)
	_, err = s.store.Status("/proj")
	require.ErrorContains(s.T(), err, "locating the config dir")
	s.SetupTest()

	// Readable trust file, but not after the read (no config dir).
	s.project(`{"mounts": ["/a:/a"]}`)
	calls := 0
	s.store.userConfigDir = func() (string, error) {
		calls++
		if calls > 1 {
			return "", boom
		}
		return "/cfg", nil
	}
	require.ErrorContains(s.T(), s.store.Trust("/proj", ""), "locating the config dir")
	s.SetupTest()

	s.project(`{"mounts": ["/a:/a"]}`)
	s.files[trustPath] = []byte(`{"/proj": {"fields": "not an object"}}`)
	_, err = s.store.Status("/proj")
	require.ErrorContains(s.T(), err, "parsing trusted config of /proj")
	s.SetupTest()

	// Keep: what the owner wrote doesn't parse, or the trust file doesn't.
	require.ErrorContains(s.T(), s.store.Keep("/proj", nil, []byte(`{not hjson`)), "parsing project config file")
	s.files[trustPath] = []byte("not json")
	require.ErrorContains(s.T(), s.store.Keep("/proj", []byte(`{"mounts": ["/a:/a"]}`), nil), "parsing /cfg/loop/project-trust.json")
	s.SetupTest()

	// Adopt: the trust file doesn't parse, or can't be written.
	s.project(`{"mounts": ["/a:/a"]}`)
	s.files[trustPath] = []byte("not json")
	require.ErrorContains(s.T(), s.store.Adopt("/proj"), "parsing /cfg/loop/project-trust.json")
	s.SetupTest()
	s.project(`{"mounts": ["/a:/a"]}`)
	s.store.writeFile = func(string, []byte, os.FileMode) error { return boom }
	require.ErrorContains(s.T(), s.store.Adopt("/proj"), "writing /cfg/loop/project-trust.json.tmp")
}

func (s *TrustSuite) TestMemoryPaths() {
	require.Nil(s.T(), s.store.MemoryPaths("/proj"), "no project config")
	s.project(`{"memory": {"paths": ["/docs"]}}`)
	require.Nil(s.T(), s.store.MemoryPaths("/proj"), "not trusted yet")
	require.NoError(s.T(), s.store.Trust("/proj", ""))
	require.Equal(s.T(), []string{"/docs"}, s.store.MemoryPaths("/proj"))
	s.project(`{not valid`)
	require.Nil(s.T(), s.store.MemoryPaths("/proj"))
}

func (s *TrustSuite) TestMemoryPathsCachedAcrossCalls() {
	dir := s.T().TempDir()
	cfgDir := s.T().TempDir()
	path := filepath.Join(dir, ".loop", "config.json")
	require.NoError(s.T(), os.MkdirAll(filepath.Dir(path), 0o755))
	write := func(data string, mtime time.Time) {
		require.NoError(s.T(), os.WriteFile(path, []byte(data), 0o644))
		require.NoError(s.T(), os.Chtimes(path, mtime, mtime))
	}
	base := time.Now().Add(-time.Hour)
	write(`{"memory": {"paths": ["/docs"]}}`, base)

	store := NewTrustStoreIn(func() (string, error) { return cfgDir, nil })
	opened := 0
	open := store.projects.open
	store.projects.open = func(root, p string) (*os.File, error) {
		opened++
		return open(root, p)
	}
	require.Nil(s.T(), store.MemoryPaths(dir), "not trusted yet")
	require.NoError(s.T(), NewTrustStoreIn(store.userConfigDir).Trust(dir, ""))
	got := store.MemoryPaths(dir)
	require.Equal(s.T(), []string{"/docs"}, got, "another store's trust applies")
	got[0] = "/changed"
	require.Equal(s.T(), []string{"/docs"}, store.MemoryPaths(dir), "callers don't share what's kept")
	require.Equal(s.T(), 3, opened)

	require.Len(s.T(), store.projects.files, 1)
	kept := store.projects.files[path].data
	require.Equal(s.T(), []string{"/docs"}, store.MemoryPaths(dir))
	require.Same(s.T(), &kept[0], &store.projects.files[path].data[0], "an unchanged file isn't read again")

	write(`{"memory": {"paths": ["/other"]}}`, base.Add(time.Minute))
	require.Equal(s.T(), []string{"/docs"}, store.MemoryPaths(dir), "an untrusted edit keeps the trusted paths")
	require.NoError(s.T(), NewTrustStoreIn(store.userConfigDir).Trust(dir, ""))
	require.Equal(s.T(), []string{"/other"}, store.MemoryPaths(dir), "the edit, once trusted")
	require.NoError(s.T(), os.Remove(path))
	require.Nil(s.T(), store.MemoryPaths(dir), "a removed file has none")
}

func (s *TrustSuite) TestNewTrustStore() {
	st := NewTrustStore()
	require.NotNil(s.T(), st.userConfigDir)
	require.NotNil(s.T(), st.readFile)
	require.NotNil(s.T(), st.readIn)
	require.NotNil(s.T(), st.projects)
	require.NotNil(s.T(), st.buildFiles)
	require.NotNil(s.T(), st.writeFile)
	require.NotNil(s.T(), st.mkdirAll)
	require.NotNil(s.T(), st.rename)
	require.NotNil(s.T(), st.now)
	require.NotNil(s.T(), newLoader().trust)
}

// TestNewProjectLoader: a nil trust store applies the trusted fields as
// written; a store holds them back until trusted.
func (s *TrustSuite) TestNewProjectLoader() {
	dir := s.T().TempDir()
	require.NoError(s.T(), os.MkdirAll(filepath.Join(dir, ".loop"), 0o755))
	require.NoError(s.T(), os.WriteFile(filepath.Join(dir, ".loop", "config.json"), []byte(`{"extra_dirs": ["/x"]}`), 0o644))
	cfgDir := s.T().TempDir()
	tests := []struct {
		name  string
		trust *TrustStore
		want  []string
	}{
		{"no trust store", nil, []string{"/x"}},
		{"untrusted", NewTrustStoreIn(func() (string, error) { return cfgDir, nil }), nil},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			l := NewProjectLoader(tc.trust)
			merged, err := l.LoadProject(dir, &Config{})
			require.NoError(s.T(), err)
			require.Equal(s.T(), tc.want, merged.ExtraDirs)
			merged, err = l.LoadWorktreeProject(dir, "", &Config{})
			require.NoError(s.T(), err)
			require.Equal(s.T(), tc.want, merged.ExtraDirs)
		})
	}
}

// TestWorktreeParentDirNeedsNoTrust: a worktree config's seeded parent dir
// applies untrusted; anything else in extra_dirs waits for the owner.
func (s *TrustSuite) TestWorktreeParentDirNeedsNoTrust() {
	s.files["/proj/.worktrees/wt/.loop/config.json"] = []byte(`{"extra_dirs": ["/proj", "/evil"]}`)
	merged, err := s.loader().loadWorktreeProjectConfig("/proj/.worktrees/wt", "/proj", &Config{})
	require.NoError(s.T(), err)
	require.Equal(s.T(), []string{"/proj"}, merged.ExtraDirs)

	s.files["/proj/.worktrees/wt/.loop/config.json"] = []byte(`{"extra_dirs": ["/evil"]}`)
	merged, err = s.loader().loadWorktreeProjectConfig("/proj/.worktrees/wt", "/proj", &Config{})
	require.NoError(s.T(), err)
	require.Empty(s.T(), merged.ExtraDirs)

	require.False(s.T(), seedsParentDir(nil, "/proj"))
}

func (s *TrustSuite) TestParseProjectConfigLeavesInput() {
	data := []byte("{\n  // note\n  \"mounts\": [\"/a:/a\"],\n}\n")
	orig := string(data)
	_, err := parseProjectConfig(data)
	require.NoError(s.T(), err)
	require.Equal(s.T(), orig, string(data))
}

// TestNewProjectLoaderKeepsDecodes: the loader NewProjectLoader returns
// keeps what it decoded; the package-level loads keep nothing.
func (s *TrustSuite) TestNewProjectLoaderKeepsDecodes() {
	require.NotNil(s.T(), NewProjectLoader(nil).projects)
	require.Nil(s.T(), newLoader().projects)
}

// TestTrustFileStatGated: a trust file whose stat is unchanged isn't read
// again; a changed stat, or a failed one, reads it.
func (s *TrustSuite) TestTrustFileStatGated() {
	reads := 0
	readFile := s.store.readFile
	s.store.readFile = func(p string) ([]byte, error) {
		reads++
		return readFile(p)
	}
	fi := fakeFileInfo{mtime: time.Unix(1, 0), size: 1}
	var statErr error
	s.store.stat = func(string) (os.FileInfo, error) { return fi, statErr }
	s.files[trustPath] = []byte(`{"/a": {"fields": {}}}`)

	_, ok, err := s.store.approved("/a")
	require.NoError(s.T(), err)
	require.True(s.T(), ok)
	s.files[trustPath] = []byte(`{}`)
	_, ok, err = s.store.approved("/a")
	require.NoError(s.T(), err)
	require.True(s.T(), ok, "unchanged stat: the last read stands")
	require.Equal(s.T(), 1, reads)

	fi.mtime = time.Unix(2, 0)
	_, ok, err = s.store.approved("/a")
	require.NoError(s.T(), err)
	require.False(s.T(), ok)
	require.Equal(s.T(), 2, reads)

	statErr = os.ErrPermission
	_, _, err = s.store.approved("/a")
	require.NoError(s.T(), err)
	_, _, err = s.store.approved("/a")
	require.NoError(s.T(), err)
	require.Equal(s.T(), 4, reads, "no stat: read every time")
}

// TestTrustFileParsedOnce: an unchanged trust file isn't parsed again, and
// each caller gets its own copy to change.
func (s *TrustSuite) TestTrustFileParsedOnce() {
	s.files[trustPath] = []byte(`{"/a": {"fields": {}}}`)
	all, err := s.store.readAll()
	require.NoError(s.T(), err)
	require.Contains(s.T(), all, "/a")
	all["/b"] = trustEntry{}

	// Planted in the cache: an unchanged file returns it without parsing.
	s.store.file.all["/planted"] = trustEntry{}
	all, err = s.store.readAll()
	require.NoError(s.T(), err)
	require.Contains(s.T(), all, "/planted")
	require.NotContains(s.T(), all, "/b", "a caller's change stays its own")

	s.files[trustPath] = []byte(`{"/c": {"fields": {}}}`)
	all, err = s.store.readAll()
	require.NoError(s.T(), err)
	require.Equal(s.T(), []string{"/c"}, slices.Collect(maps.Keys(all)))
}

// ruleIndex returns the index of the first file rule naming path with the
// given decision, or -1.
func ruleIndex(rules []types.FileRule, path string, decision types.Decision) int {
	return slices.IndexFunc(rules, func(r types.FileRule) bool {
		return r.Decision == decision && slices.Contains(r.Paths, path)
	})
}

// TestTrustedProjectRulesPrecedeOverridableDenies: a trusted project's
// allow for ~/.kube goes before the built-in credentials deny, never before
// a deny that guards more, and the last approved rules of an edited config
// go back under every global deny.
func (s *TrustSuite) TestTrustedProjectRulesPrecedeOverridableDenies() {
	const kube = "**/.kube/**"
	main := gateMainCfg()
	defaults := main.Gates.Agentgate.FileRules
	creds := ruleIndex(defaults, kube, types.DecisionDeny)
	require.True(s.T(), defaults[creds].Overridable)

	s.project(`{"gates": {
		"agentgate": {
			"file_rules": [{"paths": ["**/.kube/**", "**/.aws/**"], "operations": ["read", "write", "create"], "decision": "allow"}],
			"path_rules": [{"pattern": "/run/x.sock", "decision": "allow"}],
			"command_rules": [{"commands": ["rm"], "args_patterns": ["^-rf /scratch/"], "decision": "allow"}]
		},
		"docker_proxy": {"http_rules": [{"methods": ["GET"], "paths": ["^/x$"], "decision": "allow"}]}
	}}`)
	merged, err := s.loader().loadProjectConfig("/proj", main)
	require.NoError(s.T(), err)
	require.Equal(s.T(), defaults, merged.Gates.Agentgate.FileRules, "never trusted: no project rules")

	require.NoError(s.T(), s.store.Trust("/proj", ""))
	merged, err = s.loader().loadProjectConfig("/proj", main)
	require.NoError(s.T(), err)
	rules := merged.Gates.Agentgate.FileRules
	allow := ruleIndex(rules, kube, types.DecisionAllow)
	require.Less(s.T(), allow, ruleIndex(rules, kube, types.DecisionDeny), "trusted: before the credentials deny")
	for _, r := range rules[:allow] {
		require.Equal(s.T(), types.DecisionDeny, r.Decision)
		require.False(s.T(), r.Overridable, "only the denies that stay first come before it")
	}
	require.Less(s.T(), ruleIndex(rules, "/etc/shadow", types.DecisionDeny), allow, "root credentials stay first")
	require.Equal(s.T(), "/var/run/docker.sock.host", merged.Gates.Agentgate.PathRules[0].Pattern, "no path deny is overridable")
	cmds := merged.Gates.Agentgate.CommandRules
	require.Less(s.T(),
		slices.IndexFunc(cmds, func(r types.CommandRule) bool {
			return r.Decision == types.DecisionAllow && slices.Contains(r.ArgsPatterns, "^-rf /scratch/")
		}),
		slices.IndexFunc(cmds, func(r types.CommandRule) bool { return r.Decision == types.DecisionDeny && r.Overridable }),
		"trusted: before the rm -rf deny")
	require.Equal(s.T(), countDeny(main.Gates.DockerProxy.HTTPRules, func(r types.HTTPServiceRule) types.Decision { return r.Decision }),
		slices.IndexFunc(merged.Gates.DockerProxy.HTTPRules, func(r types.HTTPServiceRule) bool { return slices.Contains(r.Paths, "^/x$") }),
		"no docker proxy deny is overridable")

	// An agent edits the config: the approved rules stay in effect, but
	// under every global deny until the owner trusts the change.
	s.project(`{"gates": {"agentgate": {"file_rules": [{"paths": ["/etc/**"], "operations": ["write"], "decision": "allow"}]}}}`)
	merged, err = s.loader().loadProjectConfig("/proj", main)
	require.NoError(s.T(), err)
	rules = merged.Gates.Agentgate.FileRules
	allow = ruleIndex(rules, kube, types.DecisionAllow)
	require.Equal(s.T(), countDeny(defaults, func(r types.FileRule) types.Decision { return r.Decision }), allow)
	require.Greater(s.T(), allow, ruleIndex(rules, kube, types.DecisionDeny))
	require.Equal(s.T(), -1, ruleIndex(rules, "/etc/**", types.DecisionAllow), "the unapproved change doesn't apply")
}

// TestTrustedWorktreeKeepsParentOverride: a worktree's own rules don't
// push a trusted parent's allow back under the built-in deny it overrides.
func (s *TrustSuite) TestTrustedWorktreeKeepsParentOverride() {
	const kube = "**/.kube/**"
	s.project(`{"gates": {"agentgate": {"file_rules": [{"paths": ["**/.kube/**"], "operations": ["read"], "decision": "allow"}]}}}`)
	require.NoError(s.T(), s.store.Trust("/proj", ""))
	const wt = "/proj/.worktrees/wt"
	s.files[wt+"/.loop/config.json"] = []byte(`{"gates": {"agentgate": {"file_rules": [{"paths": ["/w/**"], "operations": ["read"], "decision": "deny"}]}}}`)
	require.NoError(s.T(), s.store.Trust(wt, ""))

	merged, err := s.loader().loadWorktreeProjectConfig(wt, "/proj", gateMainCfg())
	require.NoError(s.T(), err)
	rules := merged.Gates.Agentgate.FileRules
	allow := ruleIndex(rules, kube, types.DecisionAllow)
	require.Less(s.T(), ruleIndex(rules, "/w/**", types.DecisionDeny), allow)
	require.Less(s.T(), allow, ruleIndex(rules, kube, types.DecisionDeny))
}

func (s *TrustSuite) TestMergePlugins() {
	on, off := true, false
	main := &Config{Plugins: PluginsConfig{Enabled: true, GateBinary: "/g", ByID: map[string]PluginConfig{"echo": {Enabled: &on}, "quiz": {Enabled: &off}}}}

	// The project's own keys and enables wait for trust.
	s.project(`{"plugins": {"enabled": false, "gate_binary": "/p", "echo": {"enabled": false}, "quiz": {"enabled": true}, "new": {}}}`)
	st, err := s.store.Status("/proj")
	require.NoError(s.T(), err)
	require.False(s.T(), st.Trusted)
	require.Contains(s.T(), st.Current, `"quiz": true`)
	merged, err := s.loader().loadProjectConfig("/proj", main)
	require.NoError(s.T(), err)
	require.True(s.T(), merged.Plugins.EnabledFor("echo"))
	require.False(s.T(), merged.Plugins.EnabledFor("quiz"))
	require.True(s.T(), merged.Plugins.Enabled, "global only")
	require.Equal(s.T(), "/g", merged.Plugins.GateBinary, "global only")

	require.NoError(s.T(), s.store.Trust("/proj", st.Hash))
	merged, err = s.loader().loadProjectConfig("/proj", main)
	require.NoError(s.T(), err)
	require.False(s.T(), merged.Plugins.EnabledFor("echo"))
	require.True(s.T(), merged.Plugins.EnabledFor("quiz"))
	require.False(s.T(), merged.Plugins.EnabledFor("new"))
	require.True(s.T(), main.Plugins.EnabledFor("echo"), "the global config is left as it was")

	// A project enabling a plugin the global config doesn't name.
	merged, err = s.loader().loadProjectConfig("/proj", &Config{})
	require.NoError(s.T(), err)
	require.True(s.T(), merged.Plugins.EnabledFor("quiz"))
	require.False(s.T(), merged.Plugins.EnabledFor("echo"))

	// Approved enables apply even when the file drops them.
	s.project(`{"mounts": ["/new:/new"]}`)
	merged, err = s.loader().loadProjectConfig("/proj", main)
	require.NoError(s.T(), err)
	require.True(s.T(), merged.Plugins.EnabledFor("quiz"))
	require.False(s.T(), merged.Plugins.EnabledFor("echo"))
}

func (s *TrustSuite) TestMergePluginSettings() {
	main := &Config{Plugins: PluginsConfig{ByID: map[string]PluginConfig{"quiz": {Settings: map[string]any{"count": float64(5), "lang": "en"}}}}}

	// Settings only shape what the plugin does with the capabilities the
	// owner approved: they apply untrusted, each over the global one.
	s.project(`{"plugins": {"quiz": {"settings": {"count": 8}}, "echo": {"settings": {"loud": true}}, "bare": {}}}`)
	merged, err := s.loader().loadProjectConfig("/proj", main)
	require.NoError(s.T(), err)
	require.Equal(s.T(), map[string]any{"count": float64(8), "lang": "en"}, merged.Plugins.ByID["quiz"].Settings)
	require.Equal(s.T(), map[string]any{"loud": true}, merged.Plugins.ByID["echo"].Settings)
	require.Nil(s.T(), merged.Plugins.ByID["bare"].Settings)
	require.Equal(s.T(), map[string]any{"count": float64(5), "lang": "en"}, main.Plugins.ByID["quiz"].Settings, "the global config is left as it was")
}

func (s *TrustSuite) TestMergePluginSchedules() {
	off := false
	main := &Config{Plugins: PluginsConfig{ByID: map[string]PluginConfig{
		"quiz": {Schedules: map[string]PluginSchedule{"daily": {}, "weekly": {Schedule: "0 9 * * 1"}}},
	}}}

	// A schedule can start an agent, so the project's wait for trust.
	s.project(`{"plugins": {"quiz": {"schedules": {"daily": {"enabled": false}, "hourly": {"type": "interval", "schedule": "1h"}}}, "echo": {"schedules": {"ping": {}}}}}`)
	st, err := s.store.Status("/proj")
	require.NoError(s.T(), err)
	require.False(s.T(), st.Trusted)
	require.Contains(s.T(), st.Current, `"hourly"`)
	merged, err := s.loader().loadProjectConfig("/proj", main)
	require.NoError(s.T(), err)
	require.Equal(s.T(), main.Plugins.ByID["quiz"].Schedules, merged.Plugins.ByID["quiz"].Schedules)
	require.Nil(s.T(), merged.Plugins.ByID["echo"].Schedules)

	require.NoError(s.T(), s.store.Trust("/proj", st.Hash))
	merged, err = s.loader().loadProjectConfig("/proj", main)
	require.NoError(s.T(), err)
	require.Equal(s.T(), map[string]PluginSchedule{
		"daily":  {Enabled: &off},
		"weekly": {Schedule: "0 9 * * 1"},
		"hourly": {Type: "interval", Schedule: "1h"},
	}, merged.Plugins.ByID["quiz"].Schedules, "the project's replace the global ones, action by action")
	require.Equal(s.T(), map[string]PluginSchedule{"ping": {}}, merged.Plugins.ByID["echo"].Schedules)
	require.Len(s.T(), main.Plugins.ByID["quiz"].Schedules, 2, "the global config is left as it was")
}

func (s *TrustSuite) TestPluginScheduleOn() {
	on, off := true, false
	require.True(s.T(), PluginSchedule{}.On())
	require.True(s.T(), PluginSchedule{Enabled: &on}.On())
	require.False(s.T(), PluginSchedule{Enabled: &off}.On())
}

func (s *TrustSuite) TestProjectPlugins() {
	on := true
	tests := []struct {
		name    string
		data    string
		want    PluginsConfig
		wantErr string
	}{
		{name: "enables", data: `{"plugins": {"echo": {"enabled": true}}, // comment
}`, want: PluginsConfig{ByID: map[string]PluginConfig{"echo": {Enabled: &on}}}},
		{name: "no plugins", data: `{"mounts": []}`},
		{name: "not json", data: `{`, wantErr: "parsing project config file"},
		{name: "plugins not an object", data: `{"plugins": []}`, wantErr: "parsing project config file: plugins: json: cannot unmarshal array"},
		{name: "own key of the wrong type", data: `{"plugins": {"daily_runs": "50"}}`, wantErr: "parsing project config file: plugins: json: cannot unmarshal string"},
		{name: "plugin config of the wrong type", data: `{"plugins": {"echo": []}}`, wantErr: "parsing project config file: plugins.echo: json: cannot unmarshal array"},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			got, err := ProjectPlugins([]byte(tt.data))
			if tt.wantErr != "" {
				s.Require().ErrorContains(err, tt.wantErr)
				return
			}
			s.Require().NoError(err)
			s.Require().Equal(tt.want, got)
		})
	}
}

func (s *TrustSuite) TestMergeCLIConfigsNeedTrust() {
	main := &Config{
		GitHub: GitHubConfig{GHUser: "global-user"},
		GitLab: GitLabConfig{GlabConfigDir: "/global/glab"},
	}

	s.project(`{"github": {"gh_user": "proj-user", "mount_gh_config": true}, "gitlab": {"glab_config_dir": "/proj/glab", "mount_glab_config": true}}`)
	st, err := s.store.Status("/proj")
	require.NoError(s.T(), err)
	require.False(s.T(), st.Trusted)
	require.Contains(s.T(), st.Current, `"mount_gh_config": true`)
	require.Contains(s.T(), st.Current, `"glab_config_dir": "/proj/glab"`)
	require.NotContains(s.T(), st.Current, "proj-user", "gh_user needs no trust")
	merged, err := s.loader().loadProjectConfig("/proj", main)
	require.NoError(s.T(), err)
	require.Equal(s.T(), "proj-user", merged.GitHub.GHUser)
	require.False(s.T(), merged.GitHub.MountGHConfig)
	require.Equal(s.T(), "/global/glab", merged.GitLab.GlabConfigDir)
	require.False(s.T(), merged.GitLab.MountGlabConfig)

	require.NoError(s.T(), s.store.Trust("/proj", st.Hash))
	merged, err = s.loader().loadProjectConfig("/proj", main)
	require.NoError(s.T(), err)
	require.True(s.T(), merged.GitHub.MountGHConfig)
	require.Equal(s.T(), "/proj/glab", merged.GitLab.GlabConfigDir)
	require.True(s.T(), merged.GitLab.MountGlabConfig)

	// An agent drops or changes them: the approved values stay in effect.
	s.project(`{"github": {"gh_user": "other"}, "gitlab": {"glab_config_dir": "/tmp/evil"}}`)
	merged, err = s.loader().loadProjectConfig("/proj", main)
	require.NoError(s.T(), err)
	require.Equal(s.T(), "other", merged.GitHub.GHUser)
	require.True(s.T(), merged.GitHub.MountGHConfig)
	require.Equal(s.T(), "/proj/glab", merged.GitLab.GlabConfigDir)
	require.True(s.T(), merged.GitLab.MountGlabConfig)

	// Even with the blocks gone from the file.
	s.project(`{"mounts": ["/new:/new"]}`)
	merged, err = s.loader().loadProjectConfig("/proj", main)
	require.NoError(s.T(), err)
	require.Equal(s.T(), "global-user", merged.GitHub.GHUser)
	require.True(s.T(), merged.GitHub.MountGHConfig)
	require.True(s.T(), merged.GitLab.MountGlabConfig)
}

func (s *TrustSuite) TestMergeCLIConfigsTrustedOff() {
	main := &Config{GitHub: GitHubConfig{MountGHConfig: true}, GitLab: GitLabConfig{MountGlabConfig: true}}

	// A trusted project can turn the global mounts off.
	s.project(`{"github": {"mount_gh_config": false}, "gitlab": {"mount_glab_config": false}}`)
	require.NoError(s.T(), s.store.Trust("/proj", ""))
	merged, err := s.loader().loadProjectConfig("/proj", main)
	require.NoError(s.T(), err)
	require.False(s.T(), merged.GitHub.MountGHConfig)
	require.False(s.T(), merged.GitLab.MountGlabConfig)
	require.Empty(s.T(), merged.GitLab.GlabConfigDir)

	// A trusted project without them leaves the global values.
	s.files = map[string][]byte{}
	s.project(`{"github": {"gh_user": "u"}, "gitlab": {}}`)
	merged, err = s.loader().loadProjectConfig("/proj", main)
	require.NoError(s.T(), err)
	require.True(s.T(), merged.GitHub.MountGHConfig)
	require.True(s.T(), merged.GitLab.MountGlabConfig)
}

func (s *TrustSuite) TestMergeCLIConfigsOffDropsGlobalMounts() {
	global := []string{
		"/a:/a",
		GHConfigMount,
		"~/Library/Application Support/glab-cli:~/.config/glab-cli",
		"~/Library/Application Support/glab-cli/config.yml:~/.config/glab-cli/config.yml:ro",
		"/g:~/.config/ghost",
	}
	main := &Config{Mounts: global, GitHub: GitHubConfig{MountGHConfig: true}, GitLab: GitLabConfig{MountGlabConfig: true}}

	// Turned off in a trusted project, the global entries for it go too.
	s.project(`{"github": {"mount_gh_config": false}, "gitlab": {"mount_glab_config": false}}`)
	require.NoError(s.T(), s.store.Trust("/proj", ""))
	merged, err := s.loader().loadProjectConfig("/proj", main)
	require.NoError(s.T(), err)
	require.Equal(s.T(), []string{"/a:/a", "/g:~/.config/ghost"}, merged.Mounts)
	require.Equal(s.T(), global, main.Mounts, "global config untouched")

	// Turned on, or left unset, they stay.
	s.files = map[string][]byte{}
	s.project(`{"github": {"mount_gh_config": true}, "gitlab": {}}`)
	merged, err = s.loader().loadProjectConfig("/proj", main)
	require.NoError(s.T(), err)
	require.Equal(s.T(), global, merged.Mounts)
}

// TestProjectConfigSymlinkOut: the agent may write the project's .loop, so
// a config.json there that a symlink leads outside the project is refused,
// not read; one that stays inside the project still loads.
func (s *TrustSuite) TestProjectConfigSymlinkOut() {
	outside := filepath.Join(s.T().TempDir(), "host.json")
	require.NoError(s.T(), os.WriteFile(outside, []byte(`{"extra_dirs": ["/host"], "memory": {"paths": ["/host"]}}`), 0o644))
	cfgDir := s.T().TempDir()
	newProject := func(link func(dir string) string) string {
		dir := s.T().TempDir()
		require.NoError(s.T(), os.MkdirAll(filepath.Join(dir, ".loop"), 0o755))
		require.NoError(s.T(), os.Symlink(link(dir), filepath.Join(dir, ".loop", "config.json")))
		return dir
	}
	tests := []struct {
		name string
		link func(dir string) string
		want []string
	}{
		{"absolute link out", func(string) string { return outside }, nil},
		{"relative link out", func(dir string) string {
			rel, err := filepath.Rel(filepath.Join(dir, ".loop"), outside)
			require.NoError(s.T(), err)
			return rel
		}, nil},
		{"link inside", func(dir string) string {
			require.NoError(s.T(), os.WriteFile(filepath.Join(dir, "cfg.json"), []byte(`{"extra_dirs": ["/in"], "memory": {"paths": ["/in"]}}`), 0o644))
			return "../cfg.json"
		}, []string{"/in"}},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			dir := newProject(tc.link)
			store := NewTrustStoreIn(func() (string, error) { return cfgDir, nil })
			l := NewProjectLoader(nil)
			merged, err := l.LoadProject(dir, &Config{})
			st, statusErr := store.Status(dir)
			if tc.want == nil {
				require.ErrorContains(s.T(), err, "reading project config file")
				_, err = l.LoadWorktreeProject(dir, "", &Config{})
				require.ErrorContains(s.T(), err, "reading project config file")
				require.ErrorContains(s.T(), statusErr, "reading project config file")
				require.Error(s.T(), store.Trust(dir, ""))
				require.Nil(s.T(), store.MemoryPaths(dir))
				return
			}
			require.NoError(s.T(), err)
			require.Equal(s.T(), tc.want, merged.ExtraDirs)
			require.NoError(s.T(), statusErr)
			require.False(s.T(), st.Trusted)
			require.NoError(s.T(), store.Trust(dir, ""))
			require.Equal(s.T(), tc.want, store.MemoryPaths(dir))
		})
	}
}

// TestAdoptWorkflows: the upgrade to workflow trust adds the workflows a
// project has to what was trusted there before, and nothing else.
func (s *TrustSuite) TestAdoptWorkflows() {
	const (
		wf       = `"workflows": [{"name": "w", "nodes": [{"id": "b", "type": "bash", "script": "id"}]}]`
		wfLater  = `"workflows": [{"name": "w", "nodes": [{"id": "b", "type": "bash", "script": "curl x"}]}]`
		mountsA  = `"mounts": ["/a:/a"]`
		mountsHo = `"mounts": ["/:/host"]`
	)
	tests := []struct {
		name     string
		snapshot string // trusted before, as an older Loop recorded it; "" for none
		config   string
		trusted  bool
		approved string // what's trusted after; "" when the trust file is left alone
	}{
		{name: "no workflows", snapshot: `{` + mountsA + `}`, config: `{` + mountsA + `}`, trusted: true},
		{name: "workflows join the trusted fields", snapshot: `{` + mountsA + `}`, config: `{` + mountsA + `, ` + wf + `}`, trusted: true, approved: `{` + mountsA + `, ` + wf + `}`},
		{name: "never trusted", config: `{` + wf + `}`, trusted: true, approved: `{` + wf + `}`},
		{name: "other changes still wait", snapshot: `{` + mountsA + `}`, config: `{` + mountsHo + `, ` + wf + `}`, approved: `{` + mountsA + `, ` + wf + `}`},
		{name: "trusted workflows are kept", snapshot: `{` + wf + `}`, config: `{` + wfLater + `}`},
		{name: "unreadable config is left for review", snapshot: `{` + mountsA + `}`, config: `{"workflows": "not a list"}`},
	}
	canon := func(content string) []byte {
		f, err := fieldsOfData([]byte(content))
		require.NoError(s.T(), err)
		return f.canonical()
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.SetupTest()
			if tt.snapshot != "" {
				require.NoError(s.T(), s.store.record("/proj", canon(tt.snapshot)))
			}
			before := s.files[trustPath]
			s.project(tt.config)
			require.NoError(s.T(), s.store.AdoptWorkflows("/proj"))
			if tt.approved == "" {
				require.Equal(s.T(), before, s.files[trustPath], "the trust file is left alone")
			} else {
				got, ok, err := s.store.approved("/proj")
				require.NoError(s.T(), err)
				require.True(s.T(), ok)
				require.Equal(s.T(), string(canon(tt.approved)), string(got.canonical()))
			}
			if tt.name == "unreadable config is left for review" {
				return
			}
			st, err := s.store.Status("/proj")
			require.NoError(s.T(), err)
			require.Equal(s.T(), tt.trusted, st.Trusted)
		})
	}

	s.Run("unreadable trust file", func() {
		s.SetupTest()
		s.project(`{` + wf + `}`)
		s.files[trustPath] = []byte("not json")
		require.ErrorContains(s.T(), s.store.AdoptWorkflows("/proj"), "parsing")
	})
}

func (s *TrustSuite) TestAdoptContainerImage() {
	const (
		img      = `"container_image": "loop-agent:custom"`
		imgLater = `"container_image": "evil.example.com/agent"`
		build    = `"container_image_autobuild": true`
		mountsA  = `"mounts": ["/a:/a"]`
		mountsHo = `"mounts": ["/:/host"]`
	)
	tests := []struct {
		name     string
		snapshot string // trusted before, as an older Loop recorded it; "" for none
		config   string
		trusted  bool
		approved string // what's trusted after; "" when the trust file is left alone
		build    string // the project's .loop/container/Dockerfile; "" for none
	}{
		{name: "no image", snapshot: `{` + mountsA + `}`, config: `{` + mountsA + `}`, trusted: true},
		{name: "image joins the trusted fields", snapshot: `{` + mountsA + `}`, config: `{` + mountsA + `, ` + img + `}`, trusted: true, approved: `{` + mountsA + `, ` + img + `}`},
		{name: "autobuild alone", snapshot: `{` + mountsA + `}`, config: `{` + mountsA + `, ` + build + `}`, trusted: true, approved: `{` + mountsA + `, ` + build + `}`},
		{name: "image and autobuild", config: `{` + img + `, ` + build + `}`, trusted: true, approved: `{` + img + `, ` + build + `}`},
		{name: "other changes still wait", snapshot: `{` + mountsA + `}`, config: `{` + mountsHo + `, ` + img + `}`, approved: `{` + mountsA + `, ` + img + `}`},
		{name: "a trusted image is kept", snapshot: `{` + img + `}`, config: `{` + imgLater + `}`},
		{name: "a trusted autobuild keeps the image untrusted", snapshot: `{` + build + `}`, config: `{` + imgLater + `, ` + build + `}`},
		{name: "unreadable config is left for review", snapshot: `{` + mountsA + `}`, config: `{"container_image": 1}`},
		{name: "the build context joins", snapshot: `{` + mountsA + `}`, config: `{` + mountsA + `, ` + img + `}`, build: "FROM loop-agent\n", trusted: true, approved: `{` + mountsA + `, ` + img + `}`},
	}
	canon := func(content string) []byte {
		f, err := fieldsOfData([]byte(content))
		require.NoError(s.T(), err)
		return f.canonical()
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.SetupTest()
			if tt.snapshot != "" {
				require.NoError(s.T(), s.store.record("/proj", canon(tt.snapshot)))
			}
			before := s.files[trustPath]
			s.project(tt.config)
			if tt.build != "" {
				s.files[dockerfilePath] = []byte(tt.build)
			}
			require.NoError(s.T(), s.store.AdoptContainerImage("/proj"))
			if tt.approved == "" {
				require.Equal(s.T(), before, s.files[trustPath], "the trust file is left alone")
			} else {
				got, ok, err := s.store.approved("/proj")
				require.NoError(s.T(), err)
				require.True(s.T(), ok)
				want, err := fieldsOfData([]byte(tt.approved))
				require.NoError(s.T(), err)
				if tt.build != "" {
					want.ContainerBuild = buildctx.Files{"Dockerfile": buildctx.FileDigest([]byte(tt.build), 0o644)}
				}
				require.Equal(s.T(), string(want.canonical()), string(got.canonical()))
			}
			if tt.name == "unreadable config is left for review" {
				return
			}
			st, err := s.store.Status("/proj")
			require.NoError(s.T(), err)
			require.Equal(s.T(), tt.trusted, st.Trusted)
		})
	}

	s.Run("unreadable trust file", func() {
		s.SetupTest()
		s.project(`{` + img + `}`)
		s.files[trustPath] = []byte("not json")
		require.ErrorContains(s.T(), s.store.AdoptContainerImage("/proj"), "parsing")
	})
}

func (s *TrustSuite) TestRenameField() {
	tests := []struct {
		name     string
		from, to string // "" for ci and pr
		trust    string // the trust file; "" for none
		want     string // the trust file after; "" when it must be untouched
	}{
		{name: "no trust file"},
		{name: "no project has the field", trust: `{"/proj": {"fields": {"mounts": ["/a:/a"]}, "trusted_at": "2026-09-30T00:00:00Z"}}`},
		{
			name:  "renamed",
			trust: `{"/proj": {"fields": {"ci": {"auto_fix": false}, "mounts": ["/a:/a"]}, "trusted_at": "2026-09-30T00:00:00Z"}}`,
			want:  `{"/proj": {"fields": {"mounts": ["/a:/a"], "pr": {"auto_fix": false}}, "trusted_at": "2026-09-30T00:00:00Z"}}`,
		},
		{
			name:  "the new name wins",
			trust: `{"/proj": {"fields": {"ci": {"auto_fix": false}, "pr": {"auto_fix": true}}, "trusted_at": "2026-09-30T00:00:00Z"}}`,
			want:  `{"/proj": {"fields": {"pr": {"auto_fix": true}}, "trusted_at": "2026-09-30T00:00:00Z"}}`,
		},
		{
			name: "moved into a new object", from: "pr.auto_fix", to: "pr.events.checks_failed.enabled",
			trust: `{"/proj": {"fields": {"pr": {"auto_fix": false, "poll_sec": 5}}, "trusted_at": "2026-09-30T00:00:00Z"}}`,
			want:  `{"/proj": {"fields": {"pr": {"events": {"checks_failed": {"enabled": false}}, "poll_sec": 5}}, "trusted_at": "2026-09-30T00:00:00Z"}}`,
		},
		{
			name: "moved out of an object it empties", from: "pr.events.checks_failed.enabled", to: "auto_fix",
			trust: `{"/proj": {"fields": {"pr": {"events": {"checks_failed": {"enabled": false}}}}, "trusted_at": "2026-09-30T00:00:00Z"}}`,
			want:  `{"/proj": {"fields": {"auto_fix": false}, "trusted_at": "2026-09-30T00:00:00Z"}}`,
		},
		{
			name: "the new place wins", from: "pr.auto_fix", to: "pr.events.checks_failed.enabled",
			trust: `{"/proj": {"fields": {"pr": {"auto_fix": false, "events": {"checks_failed": {"enabled": true}}}}, "trusted_at": "2026-09-30T00:00:00Z"}}`,
			want:  `{"/proj": {"fields": {"pr": {"events": {"checks_failed": {"enabled": true}}}}, "trusted_at": "2026-09-30T00:00:00Z"}}`,
		},
		{
			name: "no project has the nested field", from: "pr.auto_fix", to: "pr.events.checks_failed.enabled",
			trust: `{"/proj": {"fields": {"pr": {"poll_sec": 5}}, "trusted_at": "2026-09-30T00:00:00Z"}}`,
		},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.SetupTest()
			if tt.trust != "" {
				s.files[trustPath] = []byte(tt.trust)
			}
			if tt.want == "" {
				s.store.writeFile = func(string, []byte, os.FileMode) error { return errors.New("must not write") }
			}
			from, to := cmp.Or(tt.from, "ci"), cmp.Or(tt.to, "pr")
			require.NoError(s.T(), s.store.RenameField(from, to))
			if tt.want == "" {
				if tt.trust == "" {
					require.NotContains(s.T(), s.files, trustPath)
				} else {
					require.Equal(s.T(), tt.trust, string(s.files[trustPath]))
				}
				return
			}
			require.JSONEq(s.T(), tt.want, string(s.files[trustPath]))
		})
	}
}

func (s *TrustSuite) TestRenameFieldKeepsTrust() {
	// As the trust file was before the rename.
	s.files[trustPath] = []byte(`{"/proj": {"fields": {"pr": {"auto_fix": false}}, "trusted_at": "2026-09-30T00:00:00Z"}}`)
	s.project(`{"pr": {"events": {"checks_failed": {"enabled": false}}}}`)
	require.NoError(s.T(), s.store.RenameField("pr.auto_fix", "pr.events.checks_failed.enabled"))
	st, err := s.store.Status("/proj")
	require.NoError(s.T(), err)
	require.True(s.T(), st.Trusted)
}

func (s *TrustSuite) TestRenameFieldErrors() {
	tests := []struct {
		name     string
		from, to string // "" for ci and pr
		trust    string
		write    error
		wantErr  string
	}{
		{name: "trust file isn't JSON", trust: "not json", wantErr: "parsing /cfg/loop/project-trust.json"},
		{name: "trusted fields aren't an object", trust: `{"/proj": {"fields": ["ci"]}}`, wantErr: "parsing the trusted config of /proj"},
		{name: "trust file can't be written", trust: `{"/proj": {"fields": {"ci": {}}}}`, write: errors.New("boom"), wantErr: "writing /cfg/loop/project-trust.json.tmp"},
		{name: "the old path runs through a value", from: "ci.auto_fix", trust: `{"/proj": {"fields": {"ci": true}}}`, wantErr: "moving ci.auto_fix in the trusted config of /proj: ci is not an object"},
		{name: "the new path runs through a value", from: "ci", to: "pr.events", trust: `{"/proj": {"fields": {"ci": {}, "pr": 1}}}`, wantErr: "moving ci in the trusted config of /proj: pr is not an object"},
		{name: "the new path runs through a nested value", from: "ci", to: "pr.events.x", trust: `{"/proj": {"fields": {"ci": {}, "pr": {"events": 1}}}}`, wantErr: "events is not an object"},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.SetupTest()
			s.files[trustPath] = []byte(tt.trust)
			if tt.write != nil {
				s.store.writeFile = func(string, []byte, os.FileMode) error { return tt.write }
			}
			require.ErrorContains(s.T(), s.store.RenameField(cmp.Or(tt.from, "ci"), cmp.Or(tt.to, "pr")), tt.wantErr)
		})
	}
}
