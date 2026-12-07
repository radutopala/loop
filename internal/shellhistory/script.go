package shellhistory

import (
	_ "embed"
	"fmt"
	"strings"
)

var (
	//go:embed init.bash
	bashInit string
	//go:embed init.zsh
	zshInit string
)

// BashBoot is the PROMPT_COMMAND a host bash starts with: at its first
// prompt, after bash has read its startup files and history file, it runs
// the init script, which puts its own hook in its place. It runs once, so a
// loop without history:init costs one failed call.
const BashBoot = `[ -n "${__loop_hb-}" ] || { __loop_hb=1; eval "$("${LOOP_BIN:-loop}" history:init bash 2>/dev/null)"; }`

// ZshInit is the line a zsh's .zshrc shim ends with to run the init script.
const ZshInit = `eval "$("${LOOP_BIN:-loop}" history:init zsh 2>/dev/null)"`

// Script returns the init script for shell, bash or zsh.
func Script(shell string) (string, error) {
	switch shell {
	case "bash":
		return strings.Replace(bashInit, "@BOOT@", shellQuote(BashBoot), 1), nil
	case "zsh":
		return zshInit, nil
	}
	return "", fmt.Errorf("unsupported shell %q: want bash or zsh", shell)
}

// shellQuote single-quotes s for a POSIX shell.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
