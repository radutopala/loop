# Loop's channel shell history, shared live between the channel's shells.
# Each prompt stores the command just run and adds the ones the channel's
# other shells ran since; ↑ and Ctrl+R sync first. Until the first sync
# succeeds, the shell keeps its own history file.
if [[ $- == *i* ]] && [ -z "${__loop_hs-}" ]; then
__loop_hs="${HOSTNAME:-host}-$$-$RANDOM$RANDOM"
__loop_hlast=0
__loop_hnum=
__loop_hsynced=$SECONDS
__loop_hbin=${LOOP_BIN:-loop}
__loop_hboot=@BOOT@

# __loop_hfetch [cmd] stores cmd and reads the sync's records into
# __loop_hrecs: the last id, the history size, then the commands to add.
__loop_hfetch() {
  local rec
  __loop_hrecs=()
  while IFS= read -r -d '' rec; do
    __loop_hrecs[${#__loop_hrecs[@]}]=$rec
  done < <("$__loop_hbin" history:sync --session "$__loop_hs" --after "$__loop_hlast" ${1+--add "$1"} 2>/dev/null)
  __loop_hsynced=$SECONDS
  [ ${#__loop_hrecs[@]} -gt 0 ]
}

# __loop_hadd adds the fetched commands to the history, and notes its
# newest entry as one this shell didn't run.
__loop_hadd() {
  local i n re='^ *([0-9]+)[* ] (.*)$'
  __loop_hlast=${__loop_hrecs[0]}
  if [ ${#__loop_hrecs[@]} -gt 2 ] && [[ $(HISTTIMEFORMAT= builtin history 1) =~ $re ]]; then
    # bash 3's first history -s after a command replaces that command:
    # store it again, and drop the copy when it wasn't replaced.
    n=${BASH_REMATCH[1]}
    builtin history -s -- "${BASH_REMATCH[2]}"
    if [[ $(HISTTIMEFORMAT= builtin history 1) =~ $re ]] && [ "${BASH_REMATCH[1]}" != "$n" ]; then
      builtin history -d "${BASH_REMATCH[1]}"
    fi
  fi
  for ((i = 2; i < ${#__loop_hrecs[@]}; i++)); do
    builtin history -s -- "${__loop_hrecs[i]}"
  done
  [[ $(HISTTIMEFORMAT= builtin history 1) =~ $re ]] && __loop_hnum=${BASH_REMATCH[1]}
}

# __loop_hprompt runs at each prompt: a history entry newer than the last
# one seen is the command just run.
__loop_hprompt() {
  local s=$? line re='^ *([0-9]+)[* ] (.*)$'
  line=$(HISTTIMEFORMAT= builtin history 1)
  if [[ $line =~ $re ]] && [ "${BASH_REMATCH[1]}" != "$__loop_hnum" ]; then
    __loop_hnum=${BASH_REMATCH[1]}
    __loop_hfetch "${BASH_REMATCH[2]}" && __loop_hadd
  else
    __loop_hfetch && __loop_hadd
  fi
  return $s
}

# __loop_hkey syncs before a history key, at most once a second, so holding
# ↑ doesn't run loop per repeat.
__loop_hkey() {
  if ((SECONDS - __loop_hsynced >= 1)); then
    __loop_hfetch && __loop_hadd
  fi
}

# __loop_hbind makes key sync before running what it's bound to.
__loop_hbind() {
  local fn
  # bind -p spells an escape \e in bash 3 and \M- in bash 5.
  fn=$(bind -p 2>/dev/null | K="\"$1\":" M="\"\\M-${1#\\e}\":" awk '$1 == ENVIRON["K"] || $1 == ENVIRON["M"] { print $2; exit }')
  [ -n "$fn" ] || return 0
  bind "\"\\e[2717$2\": $fn"
  bind "\"$1\": \"\\e[2717s\\e[2717$2\""
}

if __loop_hfetch; then
  builtin history -c
  unset HISTFILE
  HISTSIZE=${__loop_hrecs[1]}
  __loop_hadd
  # bash 3 can't run a bind -x reached through a macro: there, the other
  # shells' commands arrive at the next prompt.
  if ((BASH_VERSINFO[0] >= 4)); then
    bind -x '"\e[2717s": __loop_hkey'
    __loop_hbind '\e[A' a
    __loop_hbind '\eOA' b
    __loop_hbind '\C-r' r
  fi
  case $PROMPT_COMMAND in
  *"$__loop_hboot"*) PROMPT_COMMAND=${PROMPT_COMMAND/"$__loop_hboot"/__loop_hprompt} ;;
  *) PROMPT_COMMAND="__loop_hprompt${PROMPT_COMMAND:+; $PROMPT_COMMAND}" ;;
  esac
fi
fi
