#!/bin/bash
# No "set -e" and no "exit": people source this, and either would act on their shell.

ALIAS_FORMAT="alias %s='%s'"
SHELL_NAME="$(basename "$SHELL")"

case "$SHELL_NAME" in
  zsh)
    RC_FILE="$HOME/.zshrc"
    ;;
  bash)
    if [ -f "$HOME/.bash_profile" ]; then
      RC_FILE="$HOME/.bash_profile"
    else
      RC_FILE="$HOME/.bashrc"
    fi
    ;;
  fish)
    RC_FILE="$HOME/.config/fish/config.fish"
    ALIAS_FORMAT="alias %s '%s'"
    ;;
  *)
    RC_FILE="$HOME/.${SHELL_NAME}rc"
    ;;
esac

if [ ! -f "$RC_FILE" ]; then
  touch "$RC_FILE"
fi

# a9 opens the dashboard, a9c starts claude, a9x codex, a9p a linked pair and a9h
# runs the handoff commands. Each is checked on its own, so a rerun adds the
# missing ones. A line this script wrote before the rename is updated to agent9s;
# an alias of your own is left alone. cdn and cxn are only updated, never added.
#
#   a9x                      codex in the current directory
#   a9x k2                   the same, in a session named k2
#   a9x k2 --path ~/foo      the name first, then other options
#   a9x k2 -- "fix the bug"  the name, then a prompt for codex
# Up to v0.27.1 the command is claude-dashboard. Later versions have both.
COMMAND=agent9s
if ! command -v agent9s >/dev/null 2>&1 && command -v claude-dashboard >/dev/null 2>&1; then
  COMMAND=claude-dashboard
fi

WRITE_FAILED=
READY=
for ALIAS_DEF in "cdn|$COMMAND new" "cxn|$COMMAND new --cli codex" "a9|$COMMAND" \
  "a9c|$COMMAND new --cli claude" "a9x|$COMMAND new --cli codex" \
  "a9p|$COMMAND pair" "a9h|$COMMAND handoff"; do
  ALIAS_NAME="${ALIAS_DEF%%|*}"
  # shellcheck disable=SC2059
  ALIAS_LINE="$(printf "$ALIAS_FORMAT" "$ALIAS_NAME" "${ALIAS_DEF#*|}")"
  # shellcheck disable=SC2059
  OLD_LINE="$(printf "$ALIAS_FORMAT" "$ALIAS_NAME" "claude-dashboard${ALIAS_DEF#*|"$COMMAND"}")"

  # Without agent9s the old line is the one that works, so it stays.
  if command -v agent9s >/dev/null 2>&1 && grep -qxF "$OLD_LINE" "$RC_FILE" 2>/dev/null; then
    # Written back with cat, which keeps a symlinked rc file and its mode. When
    # sourced, this runs with the aliases and options of the user's shell:
    # "command" skips an alias such as cat='bat', and >| works under noclobber.
    TMP_FILE="$(command mktemp)"
    if ! OLD="$OLD_LINE" NEW="$ALIAS_LINE" LC_ALL=C command awk \
      '$0 == ENVIRON["OLD"] { $0 = ENVIRON["NEW"] } { print }' "$RC_FILE" >| "$TMP_FILE"; then
      echo "Could not copy $RC_FILE, so it was not changed" >&2
      WRITE_FAILED=1
      break
    fi
    if command cat "$TMP_FILE" >| "$RC_FILE"; then
      command rm -f "$TMP_FILE"
      echo "Updated $ALIAS_NAME alias in $RC_FILE to agent9s"
    else
      echo "Could not write $RC_FILE. Its full content is in $TMP_FILE" >&2
      WRITE_FAILED=1
      break
    fi
  elif grep -qE "(^|[^[:alnum:]_])alias[[:blank:]]+${ALIAS_NAME}[= ]" "$RC_FILE" 2>/dev/null; then
    echo "$ALIAS_NAME alias already exists in $RC_FILE"
    grep -qxF "$ALIAS_LINE" "$RC_FILE" && READY="$READY $ALIAS_NAME"
    continue
  elif [ "$ALIAS_NAME" = cdn ] || [ "$ALIAS_NAME" = cxn ] ||
    [ "$ALIAS_NAME $COMMAND" = "a9p claude-dashboard" ]; then
    # cdn and cxn are not added any more, and claude-dashboard has no "pair".
    continue
  else
    printf '\n%s\n' "$ALIAS_LINE" >> "$RC_FILE" || {
      echo "Could not write $RC_FILE" >&2
      WRITE_FAILED=1
      break
    }
    echo "Added $ALIAS_NAME alias to $RC_FILE"
  fi

  READY="$READY $ALIAS_NAME"
  # Apply alias to current shell. The fish form is not valid here.
  eval "$ALIAS_LINE" 2>/dev/null || true
done
if [ -z "$WRITE_FAILED" ] && [ -n "$READY" ]; then
  echo "Ready to use:$READY"
fi
