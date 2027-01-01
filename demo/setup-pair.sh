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

PS1='$ '
echo "demo ready"
