package fsmigrate

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	"strings"

	containerimage "github.com/radutopala/loop/internal/container/image"
)

type FSMigrateSuite struct {
	suite.Suite
}

func TestFSMigrateSuite(t *testing.T) {
	suite.Run(t, new(FSMigrateSuite))
}

// fakeSystem is a minimal in-memory System for tests. Calls are recorded;
// individual operations may be configured to return errors.
type fakeSystem struct {
	files       map[string][]byte
	dirs        map[string]bool
	mkdirErr    error
	writeErr    map[string]error
	statErr     map[string]error
	readErr     map[string]error
	removeErr   error
	renameErr   map[string]error
	statMissing map[string]bool
}

func newFakeSystem() *fakeSystem {
	return &fakeSystem{
		files:       map[string][]byte{},
		dirs:        map[string]bool{},
		writeErr:    map[string]error{},
		statErr:     map[string]error{},
		readErr:     map[string]error{},
		renameErr:   map[string]error{},
		statMissing: map[string]bool{},
	}
}

func (f *fakeSystem) Stat(name string) (os.FileInfo, error) {
	if err, ok := f.statErr[name]; ok {
		return nil, err
	}
	if f.statMissing[name] {
		return nil, os.ErrNotExist
	}
	if _, ok := f.files[name]; ok {
		return nil, nil //nolint:nilnil // tests do not inspect the FileInfo
	}
	if f.dirs[name] {
		return nil, nil //nolint:nilnil
	}
	return nil, os.ErrNotExist
}

func (f *fakeSystem) MkdirAll(path string, _ os.FileMode) error {
	if f.mkdirErr != nil {
		return f.mkdirErr
	}
	f.dirs[path] = true
	return nil
}

func (f *fakeSystem) WriteFile(name string, data []byte, _ os.FileMode) error {
	if err, ok := f.writeErr[name]; ok {
		return err
	}
	f.files[name] = data
	return nil
}

func (f *fakeSystem) ReadFile(name string) ([]byte, error) {
	if err, ok := f.readErr[name]; ok {
		return nil, err
	}
	if data, ok := f.files[name]; ok {
		return data, nil
	}
	return nil, os.ErrNotExist
}

func (f *fakeSystem) Remove(name string) error {
	if f.removeErr != nil {
		return f.removeErr
	}
	delete(f.files, name)
	return nil
}

func (f *fakeSystem) Rename(oldpath, newpath string) error {
	if err, ok := f.renameErr[oldpath]; ok {
		return err
	}
	data, ok := f.files[oldpath]
	if !ok {
		return os.ErrNotExist
	}
	f.files[newpath] = data
	delete(f.files, oldpath)
	return nil
}

// --- Run tests ---

func (s *FSMigrateSuite) TestRunAllNew() {
	db, mock, err := sqlmock.New()
	require.NoError(s.T(), err)
	defer db.Close()

	mock.ExpectExec(`CREATE TABLE IF NOT EXISTS fs_migrations`).
		WillReturnResult(sqlmock.NewResult(0, 0))

	for i := 1; i < len(migrations); i++ {
		mock.ExpectQuery(`SELECT COUNT`).
			WithArgs(i).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mock.ExpectExec(`INSERT INTO fs_migrations`).
			WithArgs(i).
			WillReturnResult(sqlmock.NewResult(int64(i), 1))
	}

	sys := newFakeSystem()
	// Mark setup.sh as missing so refreshContainerFiles writes it.
	sys.statMissing[filepath.Join("/loop", "container", "setup.sh")] = true
	err = Run(context.Background(), db, &Ctx{Sys: sys, LoopDir: "/loop", Version: "v1"})
	require.NoError(s.T(), err)
	require.NoError(s.T(), mock.ExpectationsWereMet())

	// Verify the embedded files were written by migration 1.
	require.Equal(s.T(), containerimage.Dockerfile, sys.files[filepath.Join("/loop", "container", "Dockerfile")])
	require.Equal(s.T(), containerimage.AgentBashrc, sys.files[filepath.Join("/loop", "container", "agent-bashrc")])
	require.Equal(s.T(), containerimage.Setup, sys.files[filepath.Join("/loop", "container", "setup.sh")])
}

func (s *FSMigrateSuite) TestRunAlreadyApplied() {
	db, mock, err := sqlmock.New()
	require.NoError(s.T(), err)
	defer db.Close()

	mock.ExpectExec(`CREATE TABLE IF NOT EXISTS fs_migrations`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	for i := 1; i < len(migrations); i++ {
		mock.ExpectQuery(`SELECT COUNT`).
			WithArgs(i).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	}

	sys := newFakeSystem()
	err = Run(context.Background(), db, &Ctx{Sys: sys, LoopDir: "/loop", Version: "v1"})
	require.NoError(s.T(), err)
	require.NoError(s.T(), mock.ExpectationsWereMet())
	// No Apply should have run, so no files written.
	require.Empty(s.T(), sys.files)
	require.Empty(s.T(), sys.dirs)
}

func (s *FSMigrateSuite) TestRunBootstrapTableError() {
	db, mock, err := sqlmock.New()
	require.NoError(s.T(), err)
	defer db.Close()

	mock.ExpectExec(`CREATE TABLE IF NOT EXISTS fs_migrations`).
		WillReturnError(sql.ErrConnDone)

	err = Run(context.Background(), db, &Ctx{Sys: newFakeSystem(), LoopDir: "/loop"})
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "creating fs_migrations table")
}

func (s *FSMigrateSuite) TestRunCheckVersionError() {
	db, mock, err := sqlmock.New()
	require.NoError(s.T(), err)
	defer db.Close()

	mock.ExpectExec(`CREATE TABLE IF NOT EXISTS fs_migrations`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`SELECT COUNT`).
		WithArgs(1).
		WillReturnError(sql.ErrConnDone)

	err = Run(context.Background(), db, &Ctx{Sys: newFakeSystem(), LoopDir: "/loop"})
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "checking fs migration version")
}

func (s *FSMigrateSuite) TestRunApplyError() {
	db, mock, err := sqlmock.New()
	require.NoError(s.T(), err)
	defer db.Close()

	mock.ExpectExec(`CREATE TABLE IF NOT EXISTS fs_migrations`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`SELECT COUNT`).
		WithArgs(1).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))

	sys := newFakeSystem()
	sys.mkdirErr = errors.New("disk full")

	err = Run(context.Background(), db, &Ctx{Sys: sys, LoopDir: "/loop"})
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "applying fs migration 1")
	require.Contains(s.T(), err.Error(), "disk full")
}

func (s *FSMigrateSuite) TestRunRecordError() {
	db, mock, err := sqlmock.New()
	require.NoError(s.T(), err)
	defer db.Close()

	mock.ExpectExec(`CREATE TABLE IF NOT EXISTS fs_migrations`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`SELECT COUNT`).
		WithArgs(1).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectExec(`INSERT INTO fs_migrations`).
		WithArgs(1).
		WillReturnError(sql.ErrConnDone)

	sys := newFakeSystem()
	sys.statMissing[filepath.Join("/loop", "container", "setup.sh")] = true
	err = Run(context.Background(), db, &Ctx{Sys: sys, LoopDir: "/loop"})
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "recording fs migration 1")
}

// --- refreshContainerFiles tests ---

func (s *FSMigrateSuite) TestRefreshContainerFilesWritesAll() {
	sys := newFakeSystem()
	sys.statMissing[filepath.Join("/loop", "container", "setup.sh")] = true

	err := refreshContainerFiles(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.NoError(s.T(), err)

	want := []string{"Dockerfile", "base.Dockerfile", "entrypoint.sh", "agent-bashrc", "chrome.Dockerfile", "chrome-base.Dockerfile", "chrome-entrypoint.sh", "setup.sh"}
	for _, name := range want {
		require.Contains(s.T(), sys.files, filepath.Join("/loop", "container", name), "missing file: %s", name)
	}
	require.True(s.T(), sys.dirs[filepath.Join("/loop", "container")])
}

func (s *FSMigrateSuite) TestRefreshContainerFilesMkdirError() {
	sys := newFakeSystem()
	sys.mkdirErr = errors.New("permission denied")

	err := refreshContainerFiles(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "creating container directory")
}

func (s *FSMigrateSuite) TestRefreshContainerFilesWriteOverwriteError() {
	sys := newFakeSystem()
	target := filepath.Join("/loop", "container", "Dockerfile")
	sys.writeErr[target] = errors.New("io error")

	err := refreshContainerFiles(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "writing Dockerfile")
}

func (s *FSMigrateSuite) TestRefreshContainerFilesBacksUpUserEdits() {
	sys := newFakeSystem()
	dockerfilePath := filepath.Join("/loop", "container", "Dockerfile")
	bashrcPath := filepath.Join("/loop", "container", "agent-bashrc")
	// Dockerfile pre-existing with user edits — must be backed up.
	sys.files[dockerfilePath] = []byte("# user-modified Dockerfile")
	// agent-bashrc pre-existing, identical to embedded — no backup expected.
	sys.files[bashrcPath] = containerimage.AgentBashrc

	err := refreshContainerFiles(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.NoError(s.T(), err)

	require.Equal(s.T(), []byte("# user-modified Dockerfile"), sys.files[dockerfilePath+".bkp"], "user Dockerfile should be backed up")
	require.Equal(s.T(), containerimage.Dockerfile, sys.files[dockerfilePath], "Dockerfile should be overwritten with embedded content")
	_, hasBashrcBkp := sys.files[bashrcPath+".bkp"]
	require.False(s.T(), hasBashrcBkp, "identical agent-bashrc should not produce a .bkp")
}

func (s *FSMigrateSuite) TestRefreshContainerFilesBackupWriteError() {
	sys := newFakeSystem()
	dockerfilePath := filepath.Join("/loop", "container", "Dockerfile")
	sys.files[dockerfilePath] = []byte("# user-modified Dockerfile")
	sys.writeErr[dockerfilePath+".bkp"] = errors.New("io error")

	err := refreshContainerFiles(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "backing up Dockerfile")
}

func (s *FSMigrateSuite) TestRefreshContainerFilesReadExistingError() {
	sys := newFakeSystem()
	dockerfilePath := filepath.Join("/loop", "container", "Dockerfile")
	// Pretend the file exists but reading it fails with a non-NotExist error.
	sys.files[dockerfilePath] = []byte("anything")
	sys.readErr[dockerfilePath] = errors.New("permission denied")

	err := refreshContainerFiles(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "reading existing Dockerfile")
}

func (s *FSMigrateSuite) TestRefreshContainerFilesSetupSkipsWhenPresent() {
	sys := newFakeSystem()
	setupPath := filepath.Join("/loop", "container", "setup.sh")
	// Pre-populate with custom content; Stat will succeed (not missing).
	sys.files[setupPath] = []byte("# user customization")

	err := refreshContainerFiles(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.NoError(s.T(), err)
	require.Equal(s.T(), []byte("# user customization"), sys.files[setupPath], "user setup.sh should be preserved")
}

func (s *FSMigrateSuite) TestRefreshContainerFilesSetupWriteError() {
	sys := newFakeSystem()
	setupPath := filepath.Join("/loop", "container", "setup.sh")
	sys.statMissing[setupPath] = true
	sys.writeErr[setupPath] = errors.New("io error")

	err := refreshContainerFiles(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "writing setup.sh")
}

// --- seedBuiltinCodeReviewShortcut tests ---

func (s *FSMigrateSuite) TestSeedBuiltinCodeReviewShortcutNoConfigFile() {
	sys := newFakeSystem()

	_, err := seedBuiltinCodeReviewShortcut(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.NoError(s.T(), err)
	require.Empty(s.T(), sys.files, "no file should be written when config is absent")
}

func (s *FSMigrateSuite) TestSeedBuiltinCodeReviewShortcutReadError() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	sys.files[configPath] = []byte("{}")
	sys.readErr[configPath] = errors.New("permission denied")

	_, err := seedBuiltinCodeReviewShortcut(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "reading")
}

func (s *FSMigrateSuite) TestSeedBuiltinCodeReviewShortcutInvalidHJSON() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	sys.files[configPath] = []byte("{not even close")

	_, err := seedBuiltinCodeReviewShortcut(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "parsing")
}

func (s *FSMigrateSuite) TestSeedBuiltinCodeReviewShortcutInvalidJSON() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	// Valid HJSON that standardizes to a non-object — passes Standardize but
	// fails json.Unmarshal into map[string]any.
	sys.files[configPath] = []byte("[]")

	_, err := seedBuiltinCodeReviewShortcut(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "parsing")
}

func (s *FSMigrateSuite) TestSeedBuiltinCodeReviewShortcutAlreadyPresent() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	sys.files[configPath] = []byte(`{"prompt_shortcuts":[{"name":"builtin code review","prompt":"/code-review"}]}`)

	_, err := seedBuiltinCodeReviewShortcut(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.NoError(s.T(), err)
	require.Equal(s.T(),
		[]byte(`{"prompt_shortcuts":[{"name":"builtin code review","prompt":"/code-review"}]}`),
		sys.files[configPath],
		"file must not be rewritten when entry already exists",
	)
}

func (s *FSMigrateSuite) TestSeedBuiltinCodeReviewShortcutEmptyConfig() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	sys.files[configPath] = []byte(`{}`)

	_, err := seedBuiltinCodeReviewShortcut(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.NoError(s.T(), err)

	var cfg map[string]any
	require.NoError(s.T(), json.Unmarshal(sys.files[configPath], &cfg))
	shortcuts := cfg["prompt_shortcuts"].([]any)
	require.Len(s.T(), shortcuts, 1)
	sc := shortcuts[0].(map[string]any)
	require.Equal(s.T(), "builtin code review", sc["name"])
	require.Equal(s.T(), builtinCodeReviewShortcutPrompt, sc["prompt"])
	require.Contains(s.T(), sc["description"], "/code-review")
}

func (s *FSMigrateSuite) TestSeedBuiltinSimplifyShortcutEmptyConfig() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	sys.files[configPath] = []byte(`{}`)

	_, err := seedBuiltinSimplifyShortcut(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.NoError(s.T(), err)

	var cfg map[string]any
	require.NoError(s.T(), json.Unmarshal(sys.files[configPath], &cfg))
	shortcuts := cfg["prompt_shortcuts"].([]any)
	require.Len(s.T(), shortcuts, 1)
	sc := shortcuts[0].(map[string]any)
	require.Equal(s.T(), "builtin simplify", sc["name"])
	require.Equal(s.T(), builtinSimplifyShortcutPrompt, sc["prompt"])
	require.Equal(s.T(), builtinSimplifyShortcutDescription, sc["description"])
}

func (s *FSMigrateSuite) TestSeedBuiltinSimplifyShortcutAlreadyPresent() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	original := []byte(`{"prompt_shortcuts":[{"name":"builtin simplify","prompt":"mine"}]}`)
	sys.files[configPath] = append([]byte(nil), original...)

	added, err := seedBuiltinSimplifyShortcut(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.NoError(s.T(), err)
	require.Empty(s.T(), added)
	require.Equal(s.T(), original, sys.files[configPath], "present entry must not be rewritten")
}

func (s *FSMigrateSuite) TestSeedBuiltinCodeReviewShortcutAppendsToExisting() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	sys.files[configPath] = []byte(`{"prompt_shortcuts":[{"name":"review","prompt_path":"review-code.md"}]}`)

	_, err := seedBuiltinCodeReviewShortcut(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.NoError(s.T(), err)

	var cfg map[string]any
	require.NoError(s.T(), json.Unmarshal(sys.files[configPath], &cfg))
	shortcuts := cfg["prompt_shortcuts"].([]any)
	require.Len(s.T(), shortcuts, 2)
	require.Equal(s.T(), "review", shortcuts[0].(map[string]any)["name"])
	require.Equal(s.T(), "builtin code review", shortcuts[1].(map[string]any)["name"])
}

func (s *FSMigrateSuite) TestSeedBuiltinCodeReviewShortcutSkipsNonMapEntries() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	// Defensive: a bogus non-object entry must not crash or block the seed.
	sys.files[configPath] = []byte(`{"prompt_shortcuts":["bogus",{"name":"other"}]}`)

	_, err := seedBuiltinCodeReviewShortcut(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.NoError(s.T(), err)

	var cfg map[string]any
	require.NoError(s.T(), json.Unmarshal(sys.files[configPath], &cfg))
	shortcuts := cfg["prompt_shortcuts"].([]any)
	require.Len(s.T(), shortcuts, 3)
	require.Equal(s.T(), "builtin code review", shortcuts[2].(map[string]any)["name"])
}

func (s *FSMigrateSuite) TestSeedBuiltinCodeReviewShortcutWriteError() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	sys.files[configPath] = []byte(`{}`)
	// atomicWriteConfig writes to configPath+".tmp" first, then renames into
	// place. Inject the failure on the tmp path so the test still exercises
	// the "WriteFile failed" branch — the previous configPath injection
	// became a no-op once writes were funneled through the tmp file.
	sys.writeErr[configPath+".tmp"] = errors.New("io error")

	_, err := seedBuiltinCodeReviewShortcut(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "writing")
}

// --- Bootstrap entry guard ---

func (s *FSMigrateSuite) TestMigrationsHaveBootstrapEntry() {
	require.GreaterOrEqual(s.T(), len(migrations), 2, "should have bootstrap + at least one real migration")
	require.Equal(s.T(), "bootstrap", migrations[0].Description)
	require.Nil(s.T(), migrations[0].Apply, "bootstrap migration must have nil Apply (never executed)")
}

// --- seedReviewLoopWorkflows tests ---

func (s *FSMigrateSuite) TestSeedReviewLoopWorkflowsNoConfigFile() {
	sys := newFakeSystem()

	_, err := seedReviewLoopWorkflows(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.NoError(s.T(), err)
	require.Empty(s.T(), sys.files, "no file should be written when config is absent")
}

func (s *FSMigrateSuite) TestSeedReviewLoopWorkflowsReadError() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	sys.files[configPath] = []byte("{}")
	sys.readErr[configPath] = errors.New("permission denied")

	_, err := seedReviewLoopWorkflows(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "reading")
}

func (s *FSMigrateSuite) TestSeedReviewLoopWorkflowsInvalidHJSON() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	sys.files[configPath] = []byte("{not even close")

	_, err := seedReviewLoopWorkflows(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "parsing")
}

func (s *FSMigrateSuite) TestSeedReviewLoopWorkflowsInvalidJSON() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	sys.files[configPath] = []byte("[]")

	_, err := seedReviewLoopWorkflows(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "parsing")
}

func (s *FSMigrateSuite) TestSeedReviewLoopWorkflowsSeedsBoth() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	sys.files[configPath] = []byte(`{}`)

	_, err := seedReviewLoopWorkflows(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.NoError(s.T(), err)

	var cfg map[string]any
	require.NoError(s.T(), json.Unmarshal(sys.files[configPath], &cfg))
	workflows, ok := cfg["workflows"].([]any)
	require.True(s.T(), ok)
	require.Len(s.T(), workflows, 2)
	names := []string{
		workflows[0].(map[string]any)["name"].(string),
		workflows[1].(map[string]any)["name"].(string),
	}
	require.Contains(s.T(), names, "review-loop")
	require.Contains(s.T(), names, "review-fix-loop")
}

func (s *FSMigrateSuite) TestSeedReviewLoopWorkflowsBothAlreadyPresentIsNoop() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	original := []byte(`{"workflows":[{"name":"review-loop"},{"name":"review-fix-loop"}]}`)
	sys.files[configPath] = append([]byte(nil), original...)

	_, err := seedReviewLoopWorkflows(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.NoError(s.T(), err)
	require.Equal(s.T(), original, sys.files[configPath], "file must not be rewritten when both entries already exist")
}

func (s *FSMigrateSuite) TestSeedReviewLoopWorkflowsAppendsMissingOnly() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	// review-loop already present; only review-fix-loop should be appended.
	sys.files[configPath] = []byte(`{"workflows":[{"name":"review-loop"}]}`)

	_, err := seedReviewLoopWorkflows(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.NoError(s.T(), err)

	var cfg map[string]any
	require.NoError(s.T(), json.Unmarshal(sys.files[configPath], &cfg))
	workflows := cfg["workflows"].([]any)
	require.Len(s.T(), workflows, 2)
	require.Equal(s.T(), "review-loop", workflows[0].(map[string]any)["name"])
	require.Equal(s.T(), "review-fix-loop", workflows[1].(map[string]any)["name"])
}

func (s *FSMigrateSuite) TestSeedReviewLoopWorkflowsSkipsNonMapEntries() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	sys.files[configPath] = []byte(`{"workflows":["bogus",{"name":"other"}]}`)

	_, err := seedReviewLoopWorkflows(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.NoError(s.T(), err)

	var cfg map[string]any
	require.NoError(s.T(), json.Unmarshal(sys.files[configPath], &cfg))
	workflows := cfg["workflows"].([]any)
	require.Len(s.T(), workflows, 4, "should append both seeded workflows past the bogus + other entries")
}

func (s *FSMigrateSuite) TestSeedReviewLoopWorkflowsWriteError() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	sys.files[configPath] = []byte(`{}`)
	// atomicWriteConfig writes to configPath+".tmp" first; inject there.
	sys.writeErr[configPath+".tmp"] = errors.New("io error")

	_, err := seedReviewLoopWorkflows(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "writing")
}

// --- builtin loop def shape guards ---

func (s *FSMigrateSuite) TestBuiltinReviewLoopDefShape() {
	def := builtinReviewLoopDef()
	require.Equal(s.T(), "review-loop", def["name"])
	require.Contains(s.T(), def["description"], "review")
	nodes := def["nodes"].([]any)
	require.Len(s.T(), nodes, 2)
	loop := nodes[0].(map[string]any)
	require.Equal(s.T(), "loop", loop["type"])
	body := loop["body"].([]any)
	require.Len(s.T(), body, 1)
	review := body[0].(map[string]any)
	require.Equal(s.T(), "review", review["id"])
	require.Equal(s.T(), "bash", review["type"])
	require.Equal(s.T(), reviewRunScriptNoVerify, review["script"])
	require.Equal(s.T(), reviewCheckNode(), nodes[1])
}

func (s *FSMigrateSuite) TestBuiltinReviewFixLoopDefShape() {
	def := builtinReviewFixLoopDef()
	require.Equal(s.T(), "review-fix-loop", def["name"])
	nodes := def["nodes"].([]any)
	require.Len(s.T(), nodes, 2)
	require.Equal(s.T(), reviewCheckNode(), nodes[1])
	loop := nodes[0].(map[string]any)
	body := loop["body"].([]any)
	require.Len(s.T(), body, 3)
	ids := []string{
		body[0].(map[string]any)["id"].(string),
		body[1].(map[string]any)["id"].(string),
		body[2].(map[string]any)["id"].(string),
	}
	require.Equal(s.T(), []string{"review", "fix", "verify"}, ids)
	// fix + verify must be gated on .Review.NoComments AND .Review.ParseFailed
	// so an unparseable review (CLI error, empty body, daemon-side error
	// envelope) doesn't trigger a fix prompt with empty CommentsJSON.
	require.Equal(s.T(), reviewFixWhenExpr, body[1].(map[string]any)["when"])
	require.Equal(s.T(), reviewFixWhenExpr, body[2].(map[string]any)["when"])
	// verify script must run an explicit commit so leftover changes survive
	// the loop even if the fix prompt forgets to commit.
	require.Equal(s.T(), reviewFixVerifyScript, body[2].(map[string]any)["script"])
	// fix depends on review; verify depends on fix — required so the
	// WorkflowGraph draws within-iteration edges (review → fix → verify).
	// Without these the graph collapses each iteration into one column and
	// only shows the cross-iteration verify[i-1] → review[i] links.
	require.Equal(s.T(), []any{"review"}, body[1].(map[string]any)["depends_on"])
	require.Equal(s.T(), []any{"fix"}, body[2].(map[string]any)["depends_on"])
}

// --- patchReviewFixVerifyScript tests ---

// reviewFixLoopWithVerifyScript builds the on-disk shape patchReviewFixVerifyScript
// walks: a workflows array containing one `review-fix-loop` whose single loop
// node has a body with a `verify` bash child set to the given script.
func reviewFixLoopWithVerifyScript(script string) string {
	cfg := map[string]any{
		"workflows": []any{
			map[string]any{
				"name": "review-fix-loop",
				"nodes": []any{
					map[string]any{
						"type": "loop",
						"body": []any{
							map[string]any{"id": "review", "type": "bash"},
							map[string]any{"id": "fix", "type": "prompt"},
							map[string]any{"id": "verify", "type": "bash", "script": script},
						},
					},
				},
			},
		},
	}
	out, _ := json.Marshal(cfg)
	return string(out)
}

func (s *FSMigrateSuite) TestPatchReviewFixVerifyScriptNoConfigFile() {
	sys := newFakeSystem()
	err := patchReviewFixVerifyScript(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.NoError(s.T(), err)
}

func (s *FSMigrateSuite) TestPatchReviewFixVerifyScriptReadError() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	sys.files[configPath] = []byte(`{}`)
	sys.readErr[configPath] = errors.New("io error")
	err := patchReviewFixVerifyScript(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "reading")
}

func (s *FSMigrateSuite) TestPatchReviewFixVerifyScriptInvalidHJSON() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	sys.files[configPath] = []byte(`{not json`)
	err := patchReviewFixVerifyScript(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "parsing")
}

func (s *FSMigrateSuite) TestPatchReviewFixVerifyScriptInvalidJSON() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	sys.files[configPath] = []byte(`["not an object"]`)
	err := patchReviewFixVerifyScript(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "parsing")
}

func (s *FSMigrateSuite) TestPatchReviewFixVerifyScriptUpdatesOldScript() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	sys.files[configPath] = []byte(reviewFixLoopWithVerifyScript(reviewFixVerifyScriptOld))

	err := patchReviewFixVerifyScript(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.NoError(s.T(), err)

	var cfg map[string]any
	require.NoError(s.T(), json.Unmarshal(sys.files[configPath], &cfg))
	body := cfg["workflows"].([]any)[0].(map[string]any)["nodes"].([]any)[0].(map[string]any)["body"].([]any)
	verify := body[2].(map[string]any)
	require.Equal(s.T(), reviewFixVerifyScript, verify["script"])
}

func (s *FSMigrateSuite) TestPatchReviewFixVerifyScriptUpdatesBuggyAddAllScript() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	sys.files[configPath] = []byte(reviewFixLoopWithVerifyScript(reviewFixVerifyScriptBuggyAddAll))

	err := patchReviewFixVerifyScript(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.NoError(s.T(), err)

	var cfg map[string]any
	require.NoError(s.T(), json.Unmarshal(sys.files[configPath], &cfg))
	body := cfg["workflows"].([]any)[0].(map[string]any)["nodes"].([]any)[0].(map[string]any)["body"].([]any)
	verify := body[2].(map[string]any)
	require.Equal(s.T(), reviewFixVerifyScript, verify["script"])
}

func (s *FSMigrateSuite) TestPatchReviewFixVerifyScriptLeavesCustomizedScriptAlone() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	original := []byte(reviewFixLoopWithVerifyScript("my custom script"))
	sys.files[configPath] = append([]byte(nil), original...)

	err := patchReviewFixVerifyScript(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.NoError(s.T(), err)
	require.Equal(s.T(), original, sys.files[configPath], "customized verify script must not be rewritten")
}

func (s *FSMigrateSuite) TestPatchReviewFixVerifyScriptNoMatchingWorkflowIsNoop() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	original := []byte(`{"workflows":[{"name":"some-other-workflow"}]}`)
	sys.files[configPath] = append([]byte(nil), original...)

	err := patchReviewFixVerifyScript(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.NoError(s.T(), err)
	require.Equal(s.T(), original, sys.files[configPath])
}

func (s *FSMigrateSuite) TestPatchReviewFixVerifyScriptSkipsNonMapEntries() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	// Workflows list contains bogus + a malformed review-fix-loop whose
	// nodes[0] is not a map. Walker must not panic and must not patch.
	sys.files[configPath] = []byte(`{"workflows":["bogus",{"name":"review-fix-loop","nodes":["not-a-map",{"type":"loop","body":["not-a-map",{"id":"verify","type":"bash","script":"` + reviewFixVerifyScriptOld + `"}]}]}]}`)

	err := patchReviewFixVerifyScript(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.NoError(s.T(), err)

	var cfg map[string]any
	require.NoError(s.T(), json.Unmarshal(sys.files[configPath], &cfg))
	// the nested loop's body's verify child was reachable — should be patched.
	body := cfg["workflows"].([]any)[1].(map[string]any)["nodes"].([]any)[1].(map[string]any)["body"].([]any)
	require.Equal(s.T(), reviewFixVerifyScript, body[1].(map[string]any)["script"])
}

func (s *FSMigrateSuite) TestPatchReviewFixVerifyScriptWriteError() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	sys.files[configPath] = []byte(reviewFixLoopWithVerifyScript(reviewFixVerifyScriptOld))
	sys.writeErr[configPath+".tmp"] = errors.New("io error")

	err := patchReviewFixVerifyScript(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "writing")
}

// --- patchBuiltinCodeReviewShortcutPrompt tests ---

func (s *FSMigrateSuite) TestPatchBuiltinCodeReviewShortcutNoConfigFile() {
	sys := newFakeSystem()
	require.NoError(s.T(), patchBuiltinCodeReviewShortcutPrompt(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"}))
}

func (s *FSMigrateSuite) TestPatchBuiltinCodeReviewShortcutReadError() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	sys.files[configPath] = []byte(`{}`)
	sys.readErr[configPath] = errors.New("io error")
	err := patchBuiltinCodeReviewShortcutPrompt(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "reading")
}

func (s *FSMigrateSuite) TestPatchBuiltinCodeReviewShortcutNotObject() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	sys.files[configPath] = []byte(`["not an object"]`)
	err := patchBuiltinCodeReviewShortcutPrompt(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "parsing")
}

func (s *FSMigrateSuite) TestPatchBuiltinCodeReviewShortcutNoShortcutsIsNoop() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	original := []byte(`{}`)
	sys.files[configPath] = append([]byte(nil), original...)
	require.NoError(s.T(), patchBuiltinCodeReviewShortcutPrompt(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"}))
	require.Equal(s.T(), original, sys.files[configPath])
}

func (s *FSMigrateSuite) TestPatchBuiltinCodeReviewShortcutNotArrayIsNoop() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	original := []byte(`{"prompt_shortcuts":{}}`)
	sys.files[configPath] = append([]byte(nil), original...)
	require.NoError(s.T(), patchBuiltinCodeReviewShortcutPrompt(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"}))
	require.Equal(s.T(), original, sys.files[configPath])
}

func (s *FSMigrateSuite) TestPatchBuiltinCodeReviewShortcutSkipsNonMatchingAndMalformed() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	// Non-object element, a different-named entry, our entry without a prompt,
	// and our entry whose prompt is a non-literal — none qualify, no rewrite.
	original := []byte(`{"prompt_shortcuts":["bogus",{"name":"other","prompt":"/code-review"},{"name":"builtin code review"},{"name":"builtin code review","prompt":{}}]}`)
	sys.files[configPath] = append([]byte(nil), original...)
	require.NoError(s.T(), patchBuiltinCodeReviewShortcutPrompt(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"}))
	require.Equal(s.T(), original, sys.files[configPath], "no unmodified builtin entry — must not rewrite")
}

func (s *FSMigrateSuite) TestPatchBuiltinCodeReviewShortcutUpgradesSkillToolPrompt() {
	// The Skill-tool-era prompt (which now always errors under
	// disable-model-invocation) is treated as unmodified and rewritten to
	// the slash-command form.
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	entry := map[string]any{"prompt_shortcuts": []any{map[string]any{
		"name": builtinCodeReviewShortcutName, "prompt": skillToolBuiltinCodeReviewShortcutPrompt,
	}}}
	raw, err := json.Marshal(entry)
	require.NoError(s.T(), err)
	sys.files[configPath] = raw
	require.NoError(s.T(), patchBuiltinCodeReviewShortcutPrompt(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"}))
	var cfg map[string]any
	require.NoError(s.T(), json.Unmarshal(sys.files[configPath], &cfg))
	sc := cfg["prompt_shortcuts"].([]any)[0].(map[string]any)
	require.Equal(s.T(), builtinCodeReviewShortcutPrompt, sc["prompt"])
}

func (s *FSMigrateSuite) TestPatchBuiltinSimplifyShortcutUpgradesSkillToolPrompt() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	entry := map[string]any{"prompt_shortcuts": []any{map[string]any{
		"name": builtinSimplifyShortcutName, "prompt": skillToolBuiltinSimplifyShortcutPrompt,
	}}}
	raw, err := json.Marshal(entry)
	require.NoError(s.T(), err)
	sys.files[configPath] = raw
	require.NoError(s.T(), patchBuiltinSimplifyShortcutPrompt(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"}))
	var cfg map[string]any
	require.NoError(s.T(), json.Unmarshal(sys.files[configPath], &cfg))
	sc := cfg["prompt_shortcuts"].([]any)[0].(map[string]any)
	require.Equal(s.T(), builtinSimplifyShortcutPrompt, sc["prompt"])
	require.True(s.T(), strings.HasPrefix(sc["prompt"].(string), "/simplify"), "must lead with the slash command")
}

func (s *FSMigrateSuite) TestPatchBuiltinCodeReviewShortcutLeavesUserEditedPrompt() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	original := []byte(`{"prompt_shortcuts":[{"name":"builtin code review","prompt":"my custom prompt"}]}`)
	sys.files[configPath] = append([]byte(nil), original...)
	require.NoError(s.T(), patchBuiltinCodeReviewShortcutPrompt(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"}))
	require.Equal(s.T(), original, sys.files[configPath], "user-edited prompt must not be rewritten")
}

func (s *FSMigrateSuite) TestPatchBuiltinCodeReviewShortcutUpgradesWithoutDescription() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	sys.files[configPath] = []byte(`{"prompt_shortcuts":[{"name":"builtin code review","prompt":"/code-review"}]}`)
	require.NoError(s.T(), patchBuiltinCodeReviewShortcutPrompt(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"}))
	var cfg map[string]any
	require.NoError(s.T(), json.Unmarshal(sys.files[configPath], &cfg))
	sc := cfg["prompt_shortcuts"].([]any)[0].(map[string]any)
	require.Equal(s.T(), builtinCodeReviewShortcutPrompt, sc["prompt"])
	_, hasDesc := sc["description"]
	require.False(s.T(), hasDesc, "absent description must stay absent")
}

func (s *FSMigrateSuite) TestPatchBuiltinCodeReviewShortcutKeepsCustomDescription() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	sys.files[configPath] = []byte(`{"prompt_shortcuts":[{"name":"builtin code review","description":"my desc","prompt":"/code-review"}]}`)
	require.NoError(s.T(), patchBuiltinCodeReviewShortcutPrompt(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"}))
	var cfg map[string]any
	require.NoError(s.T(), json.Unmarshal(sys.files[configPath], &cfg))
	sc := cfg["prompt_shortcuts"].([]any)[0].(map[string]any)
	require.Equal(s.T(), builtinCodeReviewShortcutPrompt, sc["prompt"])
	require.Equal(s.T(), "my desc", sc["description"], "customized description preserved")
}

func (s *FSMigrateSuite) TestPatchBuiltinCodeReviewShortcutNonLiteralDescription() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	sys.files[configPath] = []byte(`{"prompt_shortcuts":[{"name":"builtin code review","description":{},"prompt":"/code-review"}]}`)
	require.NoError(s.T(), patchBuiltinCodeReviewShortcutPrompt(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"}))
	var cfg map[string]any
	require.NoError(s.T(), json.Unmarshal(sys.files[configPath], &cfg))
	sc := cfg["prompt_shortcuts"].([]any)[0].(map[string]any)
	require.Equal(s.T(), builtinCodeReviewShortcutPrompt, sc["prompt"])
}

func (s *FSMigrateSuite) TestPatchBuiltinCodeReviewShortcutWriteError() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	sys.files[configPath] = []byte(`{"prompt_shortcuts":[{"name":"builtin code review","prompt":"/code-review"}]}`)
	sys.writeErr[configPath+".tmp"] = errors.New("io error")
	err := patchBuiltinCodeReviewShortcutPrompt(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "writing")
}

// --- patchReviewFixLoopBodyDeps tests ---

// reviewFixLoopBodyConfig builds the on-disk shape patchReviewFixLoopBodyDeps
// walks: one `review-fix-loop` workflow whose loop body has [review, fix,
// verify] children, each optionally pre-populated with depends_on via the
// `preset` map (id → depends_on value to inject).
func reviewFixLoopBodyConfig(preset map[string]any) string {
	mkChild := func(id string) map[string]any {
		c := map[string]any{"id": id, "type": "bash"}
		if v, ok := preset[id]; ok {
			c["depends_on"] = v
		}
		return c
	}
	cfg := map[string]any{
		"workflows": []any{
			map[string]any{
				"name": "review-fix-loop",
				"nodes": []any{
					map[string]any{
						"type": "loop",
						"body": []any{mkChild("review"), mkChild("fix"), mkChild("verify")},
					},
				},
			},
		},
	}
	out, _ := json.Marshal(cfg)
	return string(out)
}

func (s *FSMigrateSuite) TestPatchReviewFixLoopBodyDepsNoConfigFile() {
	sys := newFakeSystem()
	err := patchReviewFixLoopBodyDeps(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.NoError(s.T(), err)
}

func (s *FSMigrateSuite) TestPatchReviewFixLoopBodyDepsReadError() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	sys.files[configPath] = []byte(`{}`)
	sys.readErr[configPath] = errors.New("io error")
	err := patchReviewFixLoopBodyDeps(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "reading")
}

func (s *FSMigrateSuite) TestPatchReviewFixLoopBodyDepsInvalidHJSON() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	sys.files[configPath] = []byte(`{not json`)
	err := patchReviewFixLoopBodyDeps(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "parsing")
}

func (s *FSMigrateSuite) TestPatchReviewFixLoopBodyDepsInvalidJSON() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	sys.files[configPath] = []byte(`["not an object"]`)
	err := patchReviewFixLoopBodyDeps(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "parsing")
}

func (s *FSMigrateSuite) TestPatchReviewFixLoopBodyDepsAddsMissingDeps() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	sys.files[configPath] = []byte(reviewFixLoopBodyConfig(nil))

	err := patchReviewFixLoopBodyDeps(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.NoError(s.T(), err)

	var cfg map[string]any
	require.NoError(s.T(), json.Unmarshal(sys.files[configPath], &cfg))
	body := cfg["workflows"].([]any)[0].(map[string]any)["nodes"].([]any)[0].(map[string]any)["body"].([]any)
	require.Nil(s.T(), body[0].(map[string]any)["depends_on"], "review must remain dep-less")
	require.Equal(s.T(), []any{"review"}, body[1].(map[string]any)["depends_on"])
	require.Equal(s.T(), []any{"fix"}, body[2].(map[string]any)["depends_on"])
}

func (s *FSMigrateSuite) TestPatchReviewFixLoopBodyDepsLeavesExistingDepsAlone() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	// Pre-existing custom deps on fix and verify must survive untouched —
	// a user might have deliberately changed the chain.
	sys.files[configPath] = []byte(reviewFixLoopBodyConfig(map[string]any{
		"fix":    []any{"something-else"},
		"verify": []any{"another"},
	}))
	original := append([]byte(nil), sys.files[configPath]...)

	err := patchReviewFixLoopBodyDeps(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.NoError(s.T(), err)
	require.Equal(s.T(), original, sys.files[configPath], "customized depends_on must not be rewritten")
}

func (s *FSMigrateSuite) TestPatchReviewFixLoopBodyDepsNoMatchingWorkflowIsNoop() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	original := []byte(`{"workflows":[{"name":"some-other-workflow"}]}`)
	sys.files[configPath] = append([]byte(nil), original...)

	err := patchReviewFixLoopBodyDeps(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.NoError(s.T(), err)
	require.Equal(s.T(), original, sys.files[configPath])
}

func (s *FSMigrateSuite) TestPatchReviewFixLoopBodyDepsSkipsNonMapEntries() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	// Workflows list contains bogus + a malformed review-fix-loop whose
	// nodes[0] is not a map. Walker must not panic and must patch the
	// reachable second loop's fix/verify children.
	sys.files[configPath] = []byte(`{"workflows":["bogus",{"name":"review-fix-loop","nodes":["not-a-map",{"type":"loop","body":["not-a-map",{"id":"review","type":"bash"},{"id":"fix","type":"prompt"},{"id":"verify","type":"bash"}]}]}]}`)

	err := patchReviewFixLoopBodyDeps(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.NoError(s.T(), err)

	var cfg map[string]any
	require.NoError(s.T(), json.Unmarshal(sys.files[configPath], &cfg))
	body := cfg["workflows"].([]any)[1].(map[string]any)["nodes"].([]any)[1].(map[string]any)["body"].([]any)
	require.Equal(s.T(), []any{"review"}, body[2].(map[string]any)["depends_on"])
	require.Equal(s.T(), []any{"fix"}, body[3].(map[string]any)["depends_on"])
}

func (s *FSMigrateSuite) TestPatchReviewFixLoopBodyDepsWriteError() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	sys.files[configPath] = []byte(reviewFixLoopBodyConfig(nil))
	sys.writeErr[configPath+".tmp"] = errors.New("io error")

	err := patchReviewFixLoopBodyDeps(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "writing")
}

// TestPatchReviewFixLoopBodyDepsReplacesNullDeps: a child with
// `depends_on: null` is treated as "missing" and gets replaced with the
// canonical [dep] array via a JSON Patch `replace` op.
func (s *FSMigrateSuite) TestPatchReviewFixLoopBodyDepsReplacesNullDeps() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	sys.files[configPath] = []byte(reviewFixLoopBodyConfig(map[string]any{
		"fix":    nil,
		"verify": nil,
	}))

	err := patchReviewFixLoopBodyDeps(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.NoError(s.T(), err)

	var cfg map[string]any
	require.NoError(s.T(), json.Unmarshal(sys.files[configPath], &cfg))
	body := cfg["workflows"].([]any)[0].(map[string]any)["nodes"].([]any)[0].(map[string]any)["body"].([]any)
	require.Equal(s.T(), []any{"review"}, body[1].(map[string]any)["depends_on"])
	require.Equal(s.T(), []any{"fix"}, body[2].(map[string]any)["depends_on"])
}

// TestPatchReviewFixLoopBodyDepsReplacesEmptyArrayDeps: a child with
// `depends_on: []` is treated as "missing" and gets replaced with the
// canonical [dep] array. An empty array carries no user intent — the
// patcher fills it the same way as `null` or absent.
func (s *FSMigrateSuite) TestPatchReviewFixLoopBodyDepsReplacesEmptyArrayDeps() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	sys.files[configPath] = []byte(reviewFixLoopBodyConfig(map[string]any{
		"fix":    []any{},
		"verify": []any{},
	}))

	err := patchReviewFixLoopBodyDeps(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.NoError(s.T(), err)

	var cfg map[string]any
	require.NoError(s.T(), json.Unmarshal(sys.files[configPath], &cfg))
	body := cfg["workflows"].([]any)[0].(map[string]any)["nodes"].([]any)[0].(map[string]any)["body"].([]any)
	require.Equal(s.T(), []any{"review"}, body[1].(map[string]any)["depends_on"])
	require.Equal(s.T(), []any{"fix"}, body[2].(map[string]any)["depends_on"])
}

// TestAtomicWriteConfigRenameError exercises the rename-failure branch
// (and the tmp-file cleanup it triggers). The tmp write succeeds; the
// rename fails; atomicWriteConfig surfaces the rename error and cleans
// up the orphaned tmp.
func (s *FSMigrateSuite) TestAtomicWriteConfigRenameError() {
	sys := newFakeSystem()
	configPath := filepath.Join("/loop", "config.json")
	sys.files[configPath] = []byte(reviewFixLoopBodyConfig(nil))
	sys.renameErr[configPath+".tmp"] = errors.New("rename failed")

	err := patchReviewFixLoopBodyDeps(context.Background(), &Ctx{Sys: sys, LoopDir: "/loop"})
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "rename failed")
	// Tmp file must be cleaned up so a retry doesn't trip over it.
	_, ok := sys.files[configPath+".tmp"]
	require.False(s.T(), ok, "orphaned tmp file should be removed after rename failure")
}
