# Prepares a throwaway environment for recording demo/pair.gif.
# Sourced by pair.tape from the repository root; not meant to be run directly.
#
# The recording turns handoff on in a new repository below its temporary HOME. Only the
# user may do that, so it works in a terminal or on GitHub, but not when an agent runs it.

# 113 for the table of "inbox wait".
. demo/env.sh && demo_columns 113 && demo_tmux || return 1

mkdir "$HOME/app"
printf '#!/bin/sh\n# Prints the state of the app.\necho "app: up"\n' > "$HOME/app/status"
chmod +x "$HOME/app/status"
demo_repo "$HOME/app" main
cd "$HOME/app"

# The ID of a design is random. Ctrl+Y types the one that Codex shows on its screen, as a
# person would copy and paste it.
copy_id() {
  local id
  id="$(tmux capture-pane -p -t '=cd-app-codex:' 2> /dev/null |
    sed -n 's/^ *agent9s handoff design approve \([a-z0-9]*\) *$/\1/p' | tail -n 1)"
  bind "\"\\C-y\": \"$id\""
}
PROMPT_COMMAND=copy_id
PS1='$ '
echo "demo ready"
