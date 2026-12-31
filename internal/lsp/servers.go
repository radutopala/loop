package lsp

import (
	"path"
	"slices"
	"strings"
)

// Server is a language server the editor can use.
type Server struct {
	// Language is the editor's id for it: blood, go, python, rust or typescript.
	Language string
	// Binary is the program, looked up on the container's PATH.
	Binary string
	// Args follow Binary.
	Args []string
	// Env is added to the container's environment.
	Env []string
	// Exts and Names are the files whose changes on disk the server is
	// told about: extensions, and whole base names.
	Exts  []string
	Names []string
}

// Cmd is the command that starts the server.
func (s Server) Cmd() []string {
	return append([]string{s.Binary}, s.Args...)
}

// Watches reports whether a change to the file at p concerns the server.
func (s Server) Watches(p string) bool {
	base := path.Base(p)
	return slices.Contains(s.Exts, path.Ext(base)) || slices.Contains(s.Names, base)
}

// servers is every supported server. The binaries come from the project's
// image: the base image ships gopls, basedpyright and tsgo (TypeScript's
// native compiler), and blood and rust-analyzer are there when the
// project's image installs them.
func servers() []Server {
	return []Server{
		{
			Language: "blood",
			Binary:   "blood",
			Args:     []string{"lsp"},
			Exts:     []string{".blood"},
		},
		{
			Language: "go",
			Binary:   "gopls",
			// A go.mod asking for a newer toolchain mustn't make gopls
			// download one.
			Env:   []string{"GOTOOLCHAIN=local"},
			Exts:  []string{".go"},
			Names: []string{"go.mod", "go.sum", "go.work"},
		},
		{
			Language: "python",
			Binary:   "basedpyright-langserver",
			Args:     []string{"--stdio"},
			Exts:     []string{".py", ".pyi"},
			Names:    []string{"pyproject.toml", "pyrightconfig.json"},
		},
		{
			Language: "rust",
			Binary:   "rust-analyzer",
			Exts:     []string{".rs"},
			Names:    []string{"Cargo.toml", "Cargo.lock"},
		},
		{
			// TypeScript and JavaScript files alike.
			Language: "typescript",
			Binary:   "tsgo",
			Args:     []string{"--lsp", "--stdio"},
			Exts:     []string{".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs"},
			Names:    []string{"tsconfig.json", "jsconfig.json", "package.json"},
		},
	}
}

// Lookup returns the server for language.
func Lookup(language string) (Server, bool) {
	for _, s := range servers() {
		if s.Language == language {
			return s, true
		}
	}
	return Server{}, false
}

// Languages lists the supported languages.
func Languages() []string {
	var out []string
	for _, s := range servers() {
		out = append(out, s.Language)
	}
	return out
}

// probeScript prints each of its arguments that is a program on PATH.
const probeScript = `for b; do command -v "$b" >/dev/null 2>&1 && echo "$b"; done; true`

// probeCmd checks which servers' binaries a container has.
func probeCmd() []string {
	cmd := []string{"/bin/sh", "-c", probeScript, "sh"}
	for _, s := range servers() {
		cmd = append(cmd, s.Binary)
	}
	return cmd
}

// parseProbe reads probeCmd's output: one found binary per line.
func parseProbe(out string) map[string]bool {
	found := map[string]bool{}
	for line := range strings.Lines(out) {
		if b := strings.TrimSpace(line); b != "" {
			found[b] = true
		}
	}
	return found
}
