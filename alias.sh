#!/bin/bash
set -e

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

# cdn starts claude, cxn starts codex. Each is checked on its own, so a rerun
# adds cxn for someone who already has cdn.
#
#   cxn                      codex in the current directory
#   cxn k2                   the same, in a session named k2
#   cxn k2 --path ~/foo      the name first, then other options
#   cxn k2 -- "fix the bug"  the name, then a prompt for codex
for ALIAS_DEF in "cdn|claude-dashboard new" "cxn|claude-dashboard new --cli codex"; do
  ALIAS_NAME="${ALIAS_DEF%%|*}"
  # shellcheck disable=SC2059
  ALIAS_LINE="$(printf "$ALIAS_FORMAT" "$ALIAS_NAME" "${ALIAS_DEF#*|}")"

  if grep -qF "alias $ALIAS_NAME" "$RC_FILE" 2>/dev/null; then
    echo "$ALIAS_NAME alias already exists in $RC_FILE"
  else
    echo "" >> "$RC_FILE"
    echo "$ALIAS_LINE" >> "$RC_FILE"
    echo "Added $ALIAS_NAME alias to $RC_FILE"
  fi

  # Apply alias to current shell. The fish form is not valid here, and under
  # set -e its failure would stop the loop before cxn is written.
  eval "$ALIAS_LINE" 2>/dev/null || true
done
echo "cdn (claude) and cxn (codex) are ready to use!"
