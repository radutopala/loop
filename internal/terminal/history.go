package terminal

import (
	"path/filepath"
	"strings"

	"github.com/radutopala/loop/internal/shellhistory"
)

// EnvHistoryShim names, on a host session's env, the dir a zsh's startup
// shim goes in. The host client takes it out: the shell doesn't see it.
const EnvHistoryShim = "LOOP_HISTORY_SHIM"

// envUserZDotDir keeps a zsh's own ZDOTDIR while ZDOTDIR points at the shim.
const envUserZDotDir = "LOOP_USER_ZDOTDIR"

// zshShimFiles are the startup files a zsh with ZDOTDIR on the shim reads.
// Each runs the user's own file; .zshrc then runs the shell history init,
// after anything /etc/zshrc and the user's file set, and gives ZDOTDIR back,
// so .zlogin and any nested zsh are the user's own. A .zshenv that sets
// ZDOTDIR itself has it kept as the user's, and the shim's put back, so the
// rest of the user's files are still read through the shim.
var zshShimFiles = map[string]string{
	".zshenv": "_loop_zdotdir=$ZDOTDIR\n" + zshSource(".zshenv") +
		`if [ "$ZDOTDIR" != "$_loop_zdotdir" ]; then LOOP_USER_ZDOTDIR=$ZDOTDIR; ZDOTDIR=$_loop_zdotdir; fi
unset _loop_zdotdir
`,
	".zprofile": zshSource(".zprofile"),
	".zshrc": zshSource(".zshrc") + shellhistory.ZshInit + `
if [ -n "$LOOP_USER_ZDOTDIR" ]; then ZDOTDIR=$LOOP_USER_ZDOTDIR; else unset ZDOTDIR; fi
`,
}

func zshSource(name string) string {
	return "# Written by loop: runs your own " + name + " in a terminal that shares this channel's history.\n" +
		`[ -r "${LOOP_USER_ZDOTDIR:-$HOME}/` + name + `" ] && . "${LOOP_USER_ZDOTDIR:-$HOME}/` + name + "\"\n"
}

// shellHistoryEnv returns the env entries that make shell run the shell
// history init, given the environment it inherits. A bash runs it from its
// first prompt; a zsh from the startup files in shim, which must be
// written first: files names them, nil for other shells, and for a zsh
// without a shim dir.
func shellHistoryEnv(shell, shim string, inherited []string) (env []string, files map[string]string) {
	switch filepath.Base(shell) {
	case "bash":
		prompt := shellhistory.BashBoot
		if p := envValue(inherited, "PROMPT_COMMAND"); p != "" {
			prompt += "; " + p
		}
		return []string{"PROMPT_COMMAND=" + prompt}, nil
	case "zsh":
		if shim == "" {
			return nil, nil
		}
		env = []string{"ZDOTDIR=" + shim}
		if d := envValue(inherited, "ZDOTDIR"); d != "" {
			env = append(env, envUserZDotDir+"="+d)
		}
		return env, zshShimFiles
	}
	return nil, nil
}

// envValue returns key's value in env, "" when it's absent.
func envValue(env []string, key string) string {
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, key+"="); ok {
			return v
		}
	}
	return ""
}

// mergeEnv returns base with each of extra's entries in place of base's
// entry for the same key, or added after it.
func mergeEnv(base, extra []string) []string {
	out := append([]string(nil), base...)
	for _, kv := range extra {
		key, _, _ := strings.Cut(kv, "=")
		i := 0
		for ; i < len(out); i++ {
			if strings.HasPrefix(out[i], key+"=") {
				break
			}
		}
		if i < len(out) {
			out[i] = kv
		} else {
			out = append(out, kv)
		}
	}
	return out
}
