# Loop's channel shell history, shared live between the channel's shells.
# Each prompt stores the command just run and adds the ones the channel's
# other shells ran since; ↑ and Ctrl+R sync first. Until the first sync
# succeeds, the shell keeps its own history file.
if [[ -o interactive && -z ${__loop_hs-} ]]; then
typeset -g __loop_hs="${HOST:-host}-$$-$RANDOM$RANDOM" __loop_hlast=0 __loop_hcmd= __loop_hsynced=0
typeset -g __loop_hbin=${LOOP_BIN:-loop}

# __loop_hsync [--add cmd] stores cmd and adds the commands the channel's
# other shells ran since the last sync to the history.
__loop_hsync() {
  local out r
  out=$("$__loop_hbin" history:sync --session "$__loop_hs" --after "$__loop_hlast" "$@" 2>/dev/null) || return 1
  __loop_hsynced=$SECONDS
  local -a recs
  recs=("${(@0)out}")
  [[ -n ${recs[1]-} ]] || return 1
  # The first sync loads the channel's history, as many as it keeps.
  (( __loop_hlast )) || HISTSIZE=$recs[2]
  __loop_hlast=$recs[1]
  for r in "${(@)recs[3,-1]}"; do
    [[ -n $r ]] && print -sr -- "$r"
  done
  return 0
}

# __loop_haddhistory notes the command about to be run; one that starts
# with a space isn't kept under HIST_IGNORE_SPACE.
__loop_haddhistory() {
  [[ -o histignorespace && $1 == ' '* ]] || __loop_hcmd=${1%$'\n'}
  return 0
}

__loop_hprecmd() {
  if [[ -n $__loop_hcmd ]]; then
    local c=$__loop_hcmd
    __loop_hcmd=
    __loop_hsync --add "$c"
  else
    __loop_hsync
  fi
}

# __loop_hwidget syncs, then runs the widget it took the name of. It syncs
# only on an empty line being edited, not while walking the history or
# searching for a typed prefix, and at most once a second, so holding ↑
# doesn't run loop per repeat.
#
# Commands added while a line is edited take that line's number, and ↑
# would skip them: the line moves past them. zle keeps the line's text
# under its old number when it moves, so it gets the command's text first.
__loop_hwidget() {
  if [[ -z $BUFFER && $HISTNO == $HISTCMD ]] && ((SECONDS - __loop_hsynced >= 1)); then
    local line=$HISTCMD
    if __loop_hsync && ((HISTCMD > line)); then
      BUFFER=${history[$line]}
      HISTNO=$HISTCMD
    fi
  fi
  zle __loop_horig_$WIDGET
}

# __loop_hwrap makes the widget bound to key sync first. The
# wrapper takes the widget's own name, so a widget that checks $LASTWIDGET,
# like up-line-or-beginning-search, still continues its search.
__loop_hwrap() {
  local w=${${(z)"$(bindkey -- $1)"}[2]}
  [[ -n $w && $w != undefined-key ]] || return 0
  (( ${+widgets[__loop_horig_$w]} )) && return 0
  zle -A $w __loop_horig_$w && zle -N $w __loop_hwidget
}

# The first sync runs at the first prompt, after zsh has read its history
# file: on success, the shell's history becomes the channel's.
__loop_hinit() {
  add-zsh-hook -d precmd __loop_hinit
  fc -p
  if ! __loop_hsync; then
    fc -P
    return
  fi
  add-zsh-hook precmd __loop_hprecmd
  add-zsh-hook zshaddhistory __loop_haddhistory
  __loop_hwrap '^[[A'
  __loop_hwrap '^[OA'
  __loop_hwrap '^R'
}

autoload -Uz add-zsh-hook
add-zsh-hook precmd __loop_hinit
fi
