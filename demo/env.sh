# The throwaway environment of the recordings. Sourced by the setup scripts from the
# repository root; not meant to be run directly.

# Inside tmux the commands below would go to the tmux server of the user.
if [ -n "$TMUX" ]; then
  echo "record the demo outside tmux" >&2
  return 1
fi

# The tapes write their screenshots here.
mkdir -p demo/shots

# A temporary HOME and tmux socket keep the recording away from real config and sessions.
# Below /tmp, since the path of a socket must be short.
export HOME="$(mktemp -d /tmp/demo.XXXXXX)"
export TMUX_TMPDIR="$HOME"
export PATH="$PWD/demo/stub:$PWD/bin:$PATH"

git config --global user.name demo
git config --global user.email demo@example.com

# demo_repo DIR BRANCH: a repository with the files that are in DIR as its only commit.
demo_repo() {
  git init -q -b "$2" "$1"
  git -C "$1" add .
  git -C "$1" commit -q --allow-empty -m "first"
}
