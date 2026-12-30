// trust.go holds project config trust: the fields of a project's
// .loop/config.json that reach past the container take effect only once the
// owner has approved them, like direnv's `direnv allow`.
package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/radutopala/loop/internal/buildctx"
	"github.com/radutopala/loop/internal/osutil"
	"github.com/radutopala/loop/internal/unidiff"
	"github.com/tailscale/hujson"
)

// ErrTrustChanged is returned when the project config changed after the
// owner looked at it: what they approved is no longer what's on disk.
var ErrTrustChanged = errors.New("the project config changed; review it again")

// trustedFields are the project config fields that reach past the
// container, or run on the host: an agent can write the project config, so
// these wait for the owner. Everything else in the project config only
// shapes the agent's own container and prompts.
type trustedFields struct {
	Mounts        []string               `json:"mounts,omitempty"`
	InheritMounts *bool                  `json:"inherit_mounts,omitempty"`
	ExtraDirs     []string               `json:"extra_dirs,omitempty"`
	CopyFiles     []string               `json:"copy_files,omitempty"`
	Envs          map[string]any         `json:"envs,omitempty"`
	Permissions   *jsonPermissionsConfig `json:"permissions,omitempty"`
	Gates         *jsonGatesConfig       `json:"gates,omitempty"`
	BashShortcuts []BashShortcut         `json:"bash_shortcuts,omitempty"`
	// Workflows run bash nodes on the host under workflow_bash_local, and a
	// project workflow replaces the global one of the same name.
	Workflows []WorkflowDef   `json:"workflows,omitempty"`
	Browser   *trustedBrowser `json:"browser,omitempty"`
	Memory    *trustedMemory  `json:"memory,omitempty"`
	// AnthropicBaseURL is where the global credentials are sent.
	AnthropicBaseURL string `json:"anthropic_base_url,omitempty"`
	// Plugins is which plugins the project turns on or off: a plugin runs
	// with the capabilities the owner approved, against the project.
	Plugins map[string]bool `json:"plugins,omitempty"`
	// PluginSchedules is the scheduled tasks the project asks of plugins,
	// each run of which can start an agent.
	PluginSchedules map[string]map[string]PluginSchedule `json:"plugin_schedules,omitempty"`
	// GitHub and GitLab are the CLI config mounts, which hand the host's
	// gh/glab credentials to the agent, and the glab config dir the daemon
	// reads them from.
	GitHub *trustedGitHub `json:"github,omitempty"`
	GitLab *trustedGitLab `json:"gitlab,omitempty"`
	// CI decides whether a failing check sends the agent a prompt, which
	// starts a run unattended, and how the owner's "merge when ready"
	// merges.
	PR *jsonPRConfig `json:"pr,omitempty"`
	// Editor is the formatters, commands that run on the host over every
	// file the editor saves.
	Editor *trustedEditor `json:"editor,omitempty"`
	// ContainerImage and ContainerImageAutobuild pick the image the agent
	// runs in, built from the project's .loop/container when autobuild is
	// on. The gate and the docker proxy run from inside that image, and the
	// container gets the host's docker socket for the proxy, so an image of
	// the agent's choosing could start without them.
	ContainerImage          string `json:"container_image,omitempty"`
	ContainerImageAutobuild *bool  `json:"container_image_autobuild,omitempty"`
	// ContainerBuild is the fingerprint of the files in .loop/container,
	// the build context of the project image. It isn't in the config file:
	// it's read from the project dir along with it, and the image is only
	// built from the trusted version (see ChildImageManager).
	ContainerBuild buildctx.Files `json:"container_build,omitempty"`
}

type trustedEditor struct {
	Formatters []Formatter `json:"formatters,omitempty"`
}

type trustedGitHub struct {
	MountGHConfig *bool `json:"mount_gh_config,omitempty"`
}

type trustedGitLab struct {
	GlabConfigDir   string `json:"glab_config_dir,omitempty"`
	MountGlabConfig *bool  `json:"mount_glab_config,omitempty"`
}

// trustedBrowser is the part of the browser block that reaches the host:
// driving the user's own Chrome, loading extensions from host paths, importing
// the host browser's cookies, and letting the agent read cookie values.
type trustedBrowser struct {
	Mode        string `json:"mode,omitempty"`
	HostCDPPort *int   `json:"host_cdp_port,omitempty"`
	DevTools    *bool  `json:"devtools,omitempty"`
	// Extensions is a pointer so an empty list, which replaces the global
	// one and runs Chrome without extensions, stays apart from an unset one
	// in canonical(): omitempty drops both alike.
	Extensions   *[]string               `json:"extensions,omitempty"`
	CookieImport *jsonCookieImportConfig `json:"cookie_import,omitempty"`
}

// trustedMemory is the part of the memory block that reaches the host: the
// daemon indexes these paths, and agents can search what it indexed.
type trustedMemory struct {
	Paths []string `json:"paths,omitempty"`
}

// trustedFieldsOf returns the fields of pc that need trust.
func trustedFieldsOf(pc *projectConfig) trustedFields {
	t := trustedFields{
		Mounts:        pc.Mounts,
		InheritMounts: pc.InheritMounts,
		ExtraDirs:     pc.ExtraDirs,
		CopyFiles:     pc.CopyFiles,
		Envs:          pc.Envs,
		Permissions:   pc.Permissions,
		Gates:         pc.Gates,
		BashShortcuts: pc.BashShortcuts,
		Workflows:     pc.Workflows,
	}
	t.AnthropicBaseURL = pc.AnthropicBaseURL
	t.ContainerImage, t.ContainerImageAutobuild = pc.ContainerImage, pc.ContainerImageAutobuild
	if b := pc.Browser; b != nil && (b.Mode != "" || b.HostCDPPort != nil || b.DevTools != nil || b.Extensions != nil || b.CookieImport != nil) {
		t.Browser = &trustedBrowser{Mode: b.Mode, HostCDPPort: b.HostCDPPort, DevTools: b.DevTools, CookieImport: b.CookieImport}
		if ext := b.Extensions; ext != nil {
			t.Browser.Extensions = &ext
		}
	}
	if m := pc.Memory; m != nil && len(m.Paths) > 0 {
		t.Memory = &trustedMemory{Paths: m.Paths}
	}
	if g := pc.GitHub; g != nil && g.MountGHConfig != nil {
		t.GitHub = &trustedGitHub{MountGHConfig: g.MountGHConfig}
	}
	if g := pc.GitLab; g != nil && (g.GlabConfigDir != "" || g.MountGlabConfig != nil) {
		t.GitLab = &trustedGitLab{GlabConfigDir: g.GlabConfigDir, MountGlabConfig: g.MountGlabConfig}
	}
	if c := pc.PR; c != nil && *c != (jsonPRConfig{}) {
		t.PR = c
	}
	if e := pc.Editor; e != nil && len(e.Formatters) > 0 {
		t.Editor = &trustedEditor{Formatters: e.Formatters}
	}
	if pc.Plugins != nil {
		for id, c := range pc.Plugins.ByID {
			if c.Enabled != nil {
				if t.Plugins == nil {
					t.Plugins = map[string]bool{}
				}
				t.Plugins[id] = *c.Enabled
			}
			if len(c.Schedules) > 0 {
				if t.PluginSchedules == nil {
					t.PluginSchedules = map[string]map[string]PluginSchedule{}
				}
				t.PluginSchedules[id] = c.Schedules
			}
		}
	}
	return t
}

// apply replaces pc's trusted fields with t.
func (t trustedFields) apply(pc *projectConfig) {
	pc.Mounts = t.Mounts
	pc.InheritMounts = t.InheritMounts
	pc.ExtraDirs = t.ExtraDirs
	pc.CopyFiles = t.CopyFiles
	pc.Envs = t.Envs
	pc.Permissions = t.Permissions
	pc.Gates = t.Gates
	pc.BashShortcuts = t.BashShortcuts
	pc.Workflows = t.Workflows
	pc.AnthropicBaseURL = t.AnthropicBaseURL
	pc.ContainerImage, pc.ContainerImageAutobuild = t.ContainerImage, t.ContainerImageAutobuild
	if pc.Browser != nil || t.Browser != nil {
		if pc.Browser == nil {
			pc.Browser = &jsonBrowserConfig{}
		}
		b := t.Browser
		if b == nil {
			b = &trustedBrowser{}
		}
		pc.Browser.Mode, pc.Browser.HostCDPPort, pc.Browser.Extensions, pc.Browser.CookieImport = b.Mode, b.HostCDPPort, nil, b.CookieImport
		pc.Browser.DevTools = b.DevTools
		if b.Extensions != nil {
			pc.Browser.Extensions = *b.Extensions
		}
	}
	if pc.Memory != nil || t.Memory != nil {
		if pc.Memory == nil {
			pc.Memory = &jsonMemoryConfig{}
		}
		pc.Memory.Paths = nil
		if t.Memory != nil {
			pc.Memory.Paths = t.Memory.Paths
		}
	}
	if pc.GitHub != nil || t.GitHub != nil {
		if pc.GitHub == nil {
			pc.GitHub = &projectGitHubConfig{}
		}
		pc.GitHub.MountGHConfig = nil
		if t.GitHub != nil {
			pc.GitHub.MountGHConfig = t.GitHub.MountGHConfig
		}
	}
	if pc.GitLab != nil || t.GitLab != nil {
		g := t.GitLab
		if g == nil {
			g = &trustedGitLab{}
		}
		pc.GitLab = &projectGitLabConfig{GlabConfigDir: g.GlabConfigDir, MountGlabConfig: g.MountGlabConfig}
	}
	pc.PR = t.PR
	if pc.Editor != nil || t.Editor != nil {
		if pc.Editor == nil {
			pc.Editor = &jsonEditorConfig{}
		}
		pc.Editor.Formatters = nil
		if t.Editor != nil {
			pc.Editor.Formatters = t.Editor.Formatters
		}
	}
	if pc.Plugins != nil || t.Plugins != nil || t.PluginSchedules != nil {
		if pc.Plugins == nil {
			pc.Plugins = &PluginsConfig{}
		}
		byID := map[string]PluginConfig{}
		for id, c := range pc.Plugins.ByID {
			c.Enabled, c.Schedules = nil, nil
			byID[id] = c
		}
		for id, on := range t.Plugins {
			c := byID[id]
			c.Enabled = &on
			byID[id] = c
		}
		for id, sch := range t.PluginSchedules {
			c := byID[id]
			c.Schedules = sch
			byID[id] = c
		}
		pc.Plugins.ByID = byID
	}
}

// canonical returns t as canonical JSON: fixed field order, sorted map
// keys, no whitespace. Two configs that mean the same thing compare equal
// however they're formatted.
func (t trustedFields) canonical() []byte {
	b, _ := json.Marshal(t) // plain data decoded from JSON always encodes
	return b
}

// TrustStatus is where a project config stands.
type TrustStatus struct {
	// Trusted is whether the fields that need trust take effect as written.
	Trusted bool `json:"trusted"`
	// Current is those fields as the file has them now, as indented JSON.
	Current string `json:"current"`
	// Approved is the version the owner last trusted, as indented JSON, or
	// "" when they never did. It's what applies while Trusted is false.
	Approved string `json:"approved"`
	// Diff is the change from Approved to Current as a unified diff, from
	// /dev/null when nothing was ever trusted, or "" while Trusted.
	Diff string `json:"diff"`
	// Hash identifies Current; trusting it takes this back, so what the
	// owner looked at is what gets trusted.
	Hash string `json:"hash"`
}

// trustEntry is one project's approved fields in the trust file.
type trustEntry struct {
	Fields    json.RawMessage `json:"fields"`
	TrustedAt time.Time       `json:"trusted_at"`
}

// trustMu serializes this process's read-modify-write of the trust file.
var trustMu sync.Mutex

// TrustStore records which project configs the owner trusts. It lives next
// to the owner API token, in a dir that's never mounted into a container and
// never a channel dir, so an agent can neither read nor forge it.
type TrustStore struct {
	userConfigDir func() (string, error)
	readFile      func(string) ([]byte, error)
	// stat stats the trust file, so an unchanged one isn't read again; nil
	// reads it every time.
	stat func(string) (os.FileInfo, error)
	// readIn reads a project config without following a symlink out of
	// the project.
	readIn func(root, path string) ([]byte, error)
	// projects keeps the project configs MemoryPaths decoded, so an unchanged
	// one isn't read or decoded again; nil reads each through readIn.
	projects *projectCache
	// buildFiles fingerprints the build context of the project in dir,
	// nil when it has none.
	buildFiles func(dir string) (buildctx.Files, error)
	writeFile  func(string, []byte, os.FileMode) error
	mkdirAll   func(string, os.FileMode) error
	rename     func(string, string) error
	now        func() time.Time

	// file is the trust file as last parsed: every project config load
	// checks it, and it changes only when the owner trusts something.
	file trustFile
}

// trustFile is the trust file's content, what it parsed to, and what its
// stat said when it was read.
type trustFile struct {
	mu      sync.Mutex
	stamp   osutil.FileStamp
	stamped bool
	data    []byte
	all     map[string]trustEntry
}

// NewTrustStore returns the TrustStore of this machine's user.
func NewTrustStore() *TrustStore {
	return NewTrustStoreIn(os.UserConfigDir)
}

// NewTrustStoreIn returns a TrustStore that keeps its file under the dir
// userConfigDir returns.
func NewTrustStoreIn(userConfigDir func() (string, error)) *TrustStore {
	// Each status check fingerprints the build context; the cache saves
	// reading its files again while they stay as they are.
	builds := &buildctx.Cache{}
	return &TrustStore{
		userConfigDir: userConfigDir,
		readFile:      os.ReadFile,
		stat:          os.Stat,
		readIn:        osutil.ReadFileIn,
		projects:      newProjectCache(),
		buildFiles:    func(dir string) (buildctx.Files, error) { return projectBuildFiles(builds, dir) },
		writeFile:     os.WriteFile,
		mkdirAll:      os.MkdirAll,
		rename:        os.Rename,
		now:           time.Now,
	}
}

func (s *TrustStore) path() (string, error) {
	dir, err := s.userConfigDir()
	if err != nil {
		return "", fmt.Errorf("locating the config dir: %w", err)
	}
	return filepath.Join(dir, "loop", "project-trust.json"), nil
}

// readAll returns the trust file's entries, a copy callers can add to and
// write back.
func (s *TrustStore) readAll() (map[string]trustEntry, error) {
	s.file.mu.Lock()
	defer s.file.mu.Unlock()
	all, err := s.entries()
	if err != nil {
		return nil, err
	}
	return maps.Clone(all), nil
}

// entries returns the trust file's entries as last parsed, read again only
// when its stat changed and parsed again only when its content did. The
// caller holds s.file.mu and doesn't change what it gets.
func (s *TrustStore) entries() (map[string]trustEntry, error) {
	path, err := s.path()
	if err != nil {
		return nil, err
	}
	var stamp osutil.FileStamp
	stamped := false
	if s.stat != nil {
		if fi, err := s.stat(path); err == nil {
			stamp, stamped = osutil.StampOf(fi), true
		}
	}
	if stamped && s.file.stamped && stamp == s.file.stamp {
		return s.file.all, nil
	}
	// Stat before the read: a write during it shows in the next stat.
	data, err := s.readFile(path)
	if os.IsNotExist(err) {
		return map[string]trustEntry{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	if s.file.all == nil || !bytes.Equal(data, s.file.data) {
		all := map[string]trustEntry{}
		if err := json.Unmarshal(data, &all); err != nil {
			return nil, fmt.Errorf("parsing %s: %w", path, err)
		}
		s.file.data, s.file.all = data, all
	}
	s.file.stamp, s.file.stamped = stamp, stamped
	return s.file.all, nil
}

func (s *TrustStore) writeAll(all map[string]trustEntry) error {
	path, err := s.path()
	if err != nil {
		return err
	}
	if err := s.mkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("creating %s: %w", filepath.Dir(path), err)
	}
	data, _ := json.MarshalIndent(all, "", "  ") // a map of raw JSON and times always encodes
	tmp := path + ".tmp"
	if err := s.writeFile(tmp, append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("writing %s: %w", tmp, err)
	}
	if err := s.rename(tmp, path); err != nil {
		return fmt.Errorf("replacing %s: %w", path, err)
	}
	return nil
}

// approved returns the fields the owner last trusted for dir.
func (s *TrustStore) approved(dir string) (trustedFields, bool, error) {
	s.file.mu.Lock()
	all, err := s.entries()
	e, ok := all[filepath.Clean(dir)]
	s.file.mu.Unlock()
	if err != nil {
		return trustedFields{}, false, err
	}
	if !ok {
		return trustedFields{}, false, nil
	}
	var t trustedFields
	if err := json.Unmarshal(e.Fields, &t); err != nil {
		return trustedFields{}, false, fmt.Errorf("parsing trusted config of %s: %w", dir, err)
	}
	return t, true, nil
}

// trustedAs reports whether a project config whose trusted fields are
// canon is trusted as it is: they're the ones the owner last trusted
// (approved, when ok), or the owner never trusted any and there are none.
// Taking the fields out is a change like any other: what an agent takes out
// can be a limit the owner put there, such as mount_gh_config: false.
func trustedAs(canon []byte, approved trustedFields, ok bool) bool {
	if !ok {
		return string(canon) == "{}"
	}
	return bytes.Equal(approved.canonical(), canon)
}

// resolve returns the fields of pc that apply for the project in dir: pc's
// own when they're trusted, else the last trusted ones, else none, and
// whether pc's own apply. A project with nothing that needs trust is trusted
// as is, unless the owner trusted a version that had some. An unreadable
// trust file trusts nothing.
func (s *TrustStore) resolve(dir string, pc *projectConfig) (trustedFields, bool) {
	cur := trustedFieldsOf(pc)
	approved, ok, err := s.approved(dir)
	if err != nil {
		return trustedFields{}, false
	}
	// The build context doesn't shape the config: the image builder checks
	// it against the trusted version itself, before every build.
	cur.ContainerBuild = approved.ContainerBuild
	if trustedAs(cur.canonical(), approved, ok) {
		return cur, true
	}
	return approved, false
}

// readProject returns the trusted fields of the project config in dir, as
// the file has them now. A missing file has none.
func (s *TrustStore) readProject(dir string) (trustedFields, error) {
	data, err := s.readIn(dir, filepath.Join(dir, ".loop", "config.json"))
	if err != nil && !os.IsNotExist(err) {
		return trustedFields{}, fmt.Errorf("reading project config file: %w", err)
	}
	f, err := fieldsOfData(data)
	if err != nil {
		return trustedFields{}, err
	}
	return f, s.withBuild(dir, &f)
}

// withBuild sets f's ContainerBuild to the build context in dir as it is.
func (s *TrustStore) withBuild(dir string, f *trustedFields) error {
	files, err := s.buildFiles(dir)
	if err != nil {
		return fmt.Errorf("reading the project's %s: %w", buildContextRel, err)
	}
	f.ContainerBuild = files
	return nil
}

// buildContextRel is the project image's build context, in the project dir.
var buildContextRel = filepath.Join(".loop", "container")

// projectBuildFiles fingerprints the build context of the project in dir
// through c, without following a link out of it. A project without one has
// none.
func projectBuildFiles(c *buildctx.Cache, dir string) (buildctx.Files, error) {
	r, err := osutil.OpenRootIn(dir, filepath.Join(dir, buildContextRel))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer r.Close()
	files, err := c.Digest(r)
	if len(files) == 0 {
		return nil, err
	}
	return files, err
}

// MemoryPaths returns the project's memory paths that apply: the trusted
// ones. An unreadable project config has none.
func (s *TrustStore) MemoryPaths(dir string) []string {
	pc, err := s.projectConfig(dir)
	if err != nil {
		return nil
	}
	if f, _ := s.resolve(dir, pc); f.Memory != nil {
		return f.Memory.Paths
	}
	return nil
}

// projectConfig decodes the project config in dir.
func (s *TrustStore) projectConfig(dir string) (*projectConfig, error) {
	path := filepath.Join(dir, ".loop", "config.json")
	if s.projects != nil {
		return s.projects.read(dir, path)
	}
	data, err := s.readIn(dir, path)
	if err != nil {
		return nil, err
	}
	return parseProjectConfig(data)
}

// Status reports whether the project config in dir is trusted.
func (s *TrustStore) Status(dir string) (TrustStatus, error) {
	cur, err := s.readProject(dir)
	if err != nil {
		return TrustStatus{}, err
	}
	approved, ok, err := s.approved(dir)
	if err != nil {
		return TrustStatus{}, err
	}
	canon := cur.canonical()
	st := TrustStatus{
		Current: indentJSON(canon),
		Hash:    hashFields(canon),
		Trusted: trustedAs(canon, approved, ok),
	}
	if ok {
		st.Approved = indentJSON(approved.canonical())
	}
	if !st.Trusted {
		st.Diff = trustDiff(st.Approved, st.Current, ok)
	}
	return st, nil
}

// trustDiff renders what changed since the owner last trusted the project
// config as a unified diff, from /dev/null when they never did.
func trustDiff(approved, current string, ok bool) string {
	from := ".loop/config.json (last trusted)"
	if !ok {
		from, approved = "/dev/null", ""
	}
	return unidiff.Diff(from, ".loop/config.json (now)", approved, current)
}

// Trust records the project config in dir as trusted. hash is the Hash of
// the Status the owner reviewed; when the file changed since, Trust returns
// ErrTrustChanged and trusts nothing. An empty hash trusts what's there.
func (s *TrustStore) Trust(dir, hash string) error {
	trustMu.Lock()
	defer trustMu.Unlock()
	cur, err := s.readProject(dir)
	if err != nil {
		return err
	}
	canon := cur.canonical()
	if hash != "" && hash != hashFields(canon) {
		return ErrTrustChanged
	}
	return s.record(dir, canon)
}

// Adopt trusts the project config in dir as it is when dir has no trusted
// version yet: the one-time upgrade to trust, for projects set up before
// Loop asked. A dir already trusted keeps what the owner approved, and a
// config Adopt can't read is left for the owner to review.
func (s *TrustStore) Adopt(dir string) error {
	trustMu.Lock()
	defer trustMu.Unlock()
	cur, err := s.readProject(dir)
	if err != nil {
		return nil
	}
	canon := cur.canonical()
	if string(canon) == "{}" {
		return nil
	}
	_, ok, err := s.approved(dir)
	if err != nil || ok {
		return err
	}
	return s.record(dir, canon)
}

// AdoptWorkflows adds the workflows of the project config in dir, as they
// are now, to what the owner trusts there: the one-time upgrade for when
// workflows began to need trust, so projects that had them keep running
// them. The other trusted fields stay as the owner approved them. A dir
// whose trusted version has workflows already keeps them, and a config
// AdoptWorkflows can't read is left for the owner to review.
func (s *TrustStore) AdoptWorkflows(dir string) error {
	return s.adopt(dir,
		func(t trustedFields) bool { return len(t.Workflows) > 0 },
		func(dst *trustedFields, src trustedFields) { dst.Workflows = src.Workflows })
}

// AdoptContainerImage is AdoptWorkflows for container_image,
// container_image_autobuild and the build context in .loop/container, so
// projects keep running in, and building, their image.
func (s *TrustStore) AdoptContainerImage(dir string) error {
	return s.adopt(dir,
		func(t trustedFields) bool {
			return t.ContainerImage != "" || t.ContainerImageAutobuild != nil || t.ContainerBuild != nil
		},
		func(dst *trustedFields, src trustedFields) {
			dst.ContainerImage, dst.ContainerImageAutobuild = src.ContainerImage, src.ContainerImageAutobuild
			dst.ContainerBuild = src.ContainerBuild
		})
}

// RenameField moves the trusted field from to to in every project's
// trusted version, for a config key Loop renames or moves: the project
// config's key is moved too, and the trust it had carries over. Both are
// dotted paths ("pr.auto_fix"); an object left empty by the move goes
// with it. A trusted version that has both keeps to's. The trust file is
// untouched when none has from.
func (s *TrustStore) RenameField(from, to string) error {
	trustMu.Lock()
	defer trustMu.Unlock()
	all, err := s.readAll()
	if err != nil {
		return err
	}
	changed := false
	for dir, e := range all {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(e.Fields, &fields); err != nil {
			return fmt.Errorf("parsing the trusted config of %s: %w", dir, err)
		}
		v, ok, err := takeJSONPath(fields, strings.Split(from, "."))
		if err != nil {
			return fmt.Errorf("moving %s in the trusted config of %s: %w", from, dir, err)
		}
		if !ok {
			continue
		}
		if err := putJSONPath(fields, strings.Split(to, "."), v); err != nil {
			return fmt.Errorf("moving %s in the trusted config of %s: %w", from, dir, err)
		}
		e.Fields, _ = json.Marshal(fields) // a map of raw JSON always encodes
		all[dir] = e
		changed = true
	}
	if !changed {
		return nil
	}
	return s.writeAll(all)
}

// takeJSONPath removes the value at path from m and returns it, dropping
// the objects on the way that it leaves empty. Not found is not an error,
// a value on the way that isn't an object is.
func takeJSONPath(m map[string]json.RawMessage, path []string) (json.RawMessage, bool, error) {
	raw, ok := m[path[0]]
	if !ok {
		return nil, false, nil
	}
	if len(path) == 1 {
		delete(m, path[0])
		return raw, true, nil
	}
	var sub map[string]json.RawMessage
	if err := json.Unmarshal(raw, &sub); err != nil {
		return nil, false, fmt.Errorf("%s is not an object", path[0])
	}
	v, ok, err := takeJSONPath(sub, path[1:])
	if !ok || err != nil {
		return nil, false, err
	}
	if len(sub) == 0 {
		delete(m, path[0])
	} else {
		m[path[0]], _ = json.Marshal(sub) // a map of raw JSON always encodes
	}
	return v, true, nil
}

// putJSONPath sets path in m to v, making the objects on the way, unless
// m has a value there already.
func putJSONPath(m map[string]json.RawMessage, path []string, v json.RawMessage) error {
	raw, ok := m[path[0]]
	if len(path) == 1 {
		if !ok {
			m[path[0]] = v
		}
		return nil
	}
	sub := map[string]json.RawMessage{}
	if ok {
		if err := json.Unmarshal(raw, &sub); err != nil {
			return fmt.Errorf("%s is not an object", path[0])
		}
	}
	if err := putJSONPath(sub, path[1:], v); err != nil {
		return err
	}
	m[path[0]], _ = json.Marshal(sub) // a map of raw JSON always encodes
	return nil
}

// TrustedBuild returns the build context of the project in dir as the
// owner last trusted it, nil when that had none.
func (s *TrustStore) TrustedBuild(dir string) (buildctx.Files, error) {
	approved, _, err := s.approved(dir)
	return approved.ContainerBuild, err
}

// KeepBuild keeps the project in dir trusted across Loop writing the file
// rel of its build context with data and mode: when the project as it is
// now is the trusted version plus just that file (or, never trusted, just
// that file), the file joins the trusted version. Anything else that
// changed leaves the project for the owner to review, the file included.
func (s *TrustStore) KeepBuild(dir, rel string, data []byte, mode fs.FileMode) error {
	trustMu.Lock()
	defer trustMu.Unlock()
	cur, err := s.readProject(dir)
	if err != nil {
		return err
	}
	approved, _, err := s.approved(dir)
	if err != nil {
		return err
	}
	want := maps.Clone(approved.ContainerBuild)
	if want == nil {
		want = buildctx.Files{}
	}
	want[filepath.ToSlash(rel)] = buildctx.FileDigest(data, mode)
	approved.ContainerBuild = want
	if !bytes.Equal(approved.canonical(), cur.canonical()) {
		return nil
	}
	return s.record(dir, cur.canonical())
}

// adopt copies the fields set copies from the project config in dir into
// what the owner trusts there, when the config has them (has) and the
// trusted version doesn't yet. A config that can't be read is left for the
// owner to review.
func (s *TrustStore) adopt(dir string, has func(trustedFields) bool, set func(dst *trustedFields, src trustedFields)) error {
	trustMu.Lock()
	defer trustMu.Unlock()
	cur, err := s.readProject(dir)
	if err != nil || !has(cur) {
		return nil
	}
	approved, _, err := s.approved(dir)
	if err != nil || has(approved) {
		return err
	}
	set(&approved, cur)
	return s.record(dir, approved.canonical())
}

// Keep records an owner's change to the project config in dir, from the
// file content before to after (nil when there was no file), and keeps the
// project trusted when before was. The owner wrote the change, so it needs
// no second look; but a project that was waiting for review stays waiting,
// so an owner edit elsewhere in the file doesn't approve what an agent put
// there. Both sides are the bytes the owner's edit read and wrote, not
// what's on disk now, so an agent writing the file around the owner's edit
// gets neither version trusted.
func (s *TrustStore) Keep(dir string, before, after []byte) error {
	trustMu.Lock()
	defer trustMu.Unlock()
	prev, err := fieldsOfData(before)
	if err != nil {
		// Unreadable before the write (say, not valid HJSON): nothing to
		// keep.
		return nil
	}
	next, err := fieldsOfData(after)
	if err != nil {
		return err
	}
	// The owner's edit is to the config file; the build context is as it
	// is on both sides.
	if err := s.withBuild(dir, &prev); err != nil {
		return err
	}
	next.ContainerBuild = prev.ContainerBuild
	approved, ok, err := s.approved(dir)
	if err != nil {
		return err
	}
	if !trustedAs(prev.canonical(), approved, ok) {
		return nil
	}
	return s.record(dir, next.canonical())
}

// record stores canon as the trusted fields of dir. The caller holds
// trustMu.
func (s *TrustStore) record(dir string, canon []byte) error {
	all, err := s.readAll()
	if err != nil {
		return err
	}
	all[filepath.Clean(dir)] = trustEntry{Fields: canon, TrustedAt: s.now().UTC()}
	return s.writeAll(all)
}

// fieldsOfData returns the trusted fields of project config content; nil
// content, a missing file, has none.
func fieldsOfData(data []byte) (trustedFields, error) {
	if data == nil {
		return trustedFields{}, nil
	}
	pc, err := parseProjectConfig(data)
	if err != nil {
		return trustedFields{}, err
	}
	return trustedFieldsOf(pc), nil
}

func hashFields(canon []byte) string {
	sum := sha256.Sum256(canon)
	return hex.EncodeToString(sum[:])
}

func indentJSON(canon []byte) string {
	var buf bytes.Buffer
	_ = json.Indent(&buf, canon, "", "  ") // canon is valid JSON
	return buf.String()
}

// parseProjectConfig decodes a project config file. data is left as is
// (hujson.Standardize rewrites its input in place).
func parseProjectConfig(data []byte) (*projectConfig, error) {
	std, err := hujson.Standardize(bytes.Clone(data))
	if err != nil {
		return nil, fmt.Errorf("parsing project config file: %w", err)
	}
	var pc projectConfig
	if err := json.Unmarshal(std, &pc); err != nil {
		return nil, fmt.Errorf("parsing project config file: %w", err)
	}
	return &pc, nil
}

// ProjectPlugins returns the plugins settings of project config content as
// the file has them, whether or not the owner trusts them.
func ProjectPlugins(data []byte) (PluginsConfig, error) {
	pc, err := parseProjectConfig(data)
	if err != nil || pc.Plugins == nil {
		return PluginsConfig{}, err
	}
	return *pc.Plugins, nil
}
