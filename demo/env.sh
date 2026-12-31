# The throwaway environment of the recordings. Sourced by the setup scripts from the
# repository root; not meant to be run directly.

# Until the end of this file nothing reaches a tmux server: if it stops early, what is
# typed or run after it must not find the server of the user.
demo_socket=
tmux() {
  if [ -z "$demo_socket" ]; then
    echo "no tmux: the demo is not set up" >&2
    return 1
  fi
  # With -S, since tmux goes to /tmp when it cannot use TMUX_TMPDIR.
  command tmux -S "$demo_socket" "$@"
}
claude-dashboard() {
  echo "no claude-dashboard: the demo is not set up" >&2
  return 1
}

# Programs in the recording would use the tmux server that these name.
if [ -n "$TMUX$TMUX_PANE" ]; then
  echo "record the demo outside tmux" >&2
  return 1
fi

# The tapes write their screenshots here.
mkdir -p demo/shots || return 1

# A temporary HOME and tmux socket keep the recording away from real config and sessions.
# Below /tmp, since the path of a socket must be short.
demo_home="$(mktemp -d /tmp/demo.XXXXXX)" && [ -n "$demo_home" ] && [ -d "$demo_home" ] || {
  echo "no temporary directory for the demo" >&2
  return 1
}
mkdir -m 700 "$demo_home/tmux-$(id -u)" || return 1 # where tmux looks below TMUX_TMPDIR
export HOME="$demo_home" DEMO_HOME="$demo_home" TMUX_TMPDIR="$demo_home"
export PATH="$PWD/demo/stub:$PWD/bin:$PATH"

# Variables of the user that lead out of this HOME.
unset CLAUDE_CONFIG_DIR CODEX_HOME ZDOTDIR BASH_ENV ENV
unset XDG_CONFIG_HOME XDG_CACHE_HOME XDG_DATA_HOME XDG_STATE_HOME XDG_RUNTIME_DIR
unset GIT_DIR GIT_WORK_TREE GIT_COMMON_DIR GIT_INDEX_FILE GIT_OBJECT_DIRECTORY GIT_CONFIG
export GIT_CONFIG_GLOBAL="$HOME/.gitconfig"

git config --global user.name demo && git config --global user.email demo@example.com || return 1

demo_socket="$demo_home/tmux-$(id -u)/default"
unset -f claude-dashboard

# demo_repo DIR BRANCH: a repository with the files that are in DIR as its only commit.
demo_repo() {
  git init -q -b "$2" "$1"
  git -C "$1" add .
  git -C "$1" commit -q --allow-empty -m "first"
}
