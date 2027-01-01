# What the stand-ins for codex and claude do in the sessions of "agent9s pair". Sourced by
# demo/stub/claude. They run the handoff commands of their guide (agent9s handoff guide),
# and show what these really print.

# ran LINES COMMAND...: runs it with this stdin and shows it with the first LINES lines of
# its output. The whole output is in $out.
ran() {
  local most="$1" code=0 lines
  shift
  printf '\n\033[1m• %s\033[0m\n' "$*"
  out="$("$@" 2>&1)" || code=$?
  lines="$(printf '%s\n' "$out" | wc -l)"
  printf '%s\n' "$out" | head -n "$most" | sed 's/^/  /'
  [ "$lines" -le "$most" ] || printf '  … %d more lines\n' $((lines - most))
  [ "$code" = 0 ] || [ "$code" = 3 ] || printf '  exit code %d\n' "$code"
  return "$code"
}

# linked waits for the link, which "pair" makes after it has started both sessions.
linked() {
  until agent9s handoff link status 2> /dev/null | grep -q '  active  '; do sleep 0.3; done
}

# stuck keeps the session open when a command failed, so that the recording shows why.
stuck() {
  printf '\n%s: the command above failed\n' "$name"
  cat > /dev/null
  exit 1
}

designer() {
  local version task record result task_done=
  linked
  ran 1 agent9s handoff guide designer || stuck
  # Without empty lines, so that "design show" fits on the screen.
  ran 20 agent9s handoff design save <<END || stuck
# $1
## Goal
A script can read the state of the app.
## Out of scope
The text without an option stays as it is.
## Files to change
- \`status\`
## Done conditions
- \`./status --json\` prints one JSON object.
- \`./status\` prints the same text as before.
## Verification commands
\`\`\`sh
./status --json
./status
\`\`\`
END
  version="$(printf '%s\n' "$out" | sed -n 's/^ID: \([a-z0-9]*\),.*/\1/p')"
  printf '\nThe design %s is ready. Read and approve it in your own terminal:\n\n  agent9s handoff design review\n' "$version"
  until ran 1 agent9s handoff design wait "$version"; do [ $? = 3 ] || stuck; done

  ran 1 agent9s handoff design preview "$version" || stuck
  ran 1 agent9s handoff design send "$version" || stuck
  task="$(printf '%s\n' "$out" | sed -n 's/.* as task \([a-z0-9]*\)\.$/\1/p')"
  while [ -z "$task_done" ]; do
    ran 9 agent9s handoff inbox wait || { [ $? = 3 ] && continue; stuck; }
    for record in $(printf '%s\n' "$out" | awk '$4 ~ /^task\./ { print $1 "," $4 }'); do
      if [ "${record#*,}" = task.submit ]; then
        result="${record%,*}"
        ran 2 agent9s handoff task reviews || stuck
        ran 1 agent9s handoff task show "$task" || stuck
        ran 12 git diff -U0 || stuck
        ran 2 agent9s handoff task approve "$result" || stuck
        task_done=1
      fi
      agent9s handoff inbox ack "${record%,*}" > /dev/null || stuck
    done
  done
  printf '\nThe result is approved. The change is in your checkout, not committed.\n\n> '
  cat > /dev/null
}

implementer() {
  local task form now
  linked
  ran 1 agent9s handoff guide implementer || stuck
  while true; do
    ran 1 agent9s handoff task wait || { [ $? = 3 ] && continue; stuck; }
    task="$(printf '%s\n' "$out" | sed -n 's/^Task \([a-z0-9]*\) from .*/\1/p')"
    ran 12 agent9s handoff task show "$task" || stuck
    ran 2 agent9s handoff task accept "$task" || stuck
    sleep 1
    cat > status <<'END'
#!/bin/sh
# Prints the state of the app.
if [ "$1" = --json ]; then
  echo '{"app": "up"}'
else
  echo "app: up"
fi
END
    sleep 2 # a test that ends in the second of the last change counts as older
    ran 1 ./status --json || stuck
    ran 1 ./status || stuck
    now="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
    form="$HOME/result-$task.md"
    agent9s handoff task template "$task" | sed \
      -e "s/: not run\$/: exit 0, $now/" \
      -e 's/^<!-- What was changed and why. -->$/status prints JSON with --json./' \
      -e 's/^- c1:$/- c1: `.\/status --json`/' \
      -e 's/^- c2:$/- c2: `.\/status`/' > "$form"
    ran 12 agent9s handoff task submit "$task" < "$form" || stuck
    ran 2 agent9s handoff task wait "$task" || stuck
    # As step 6 of the guide says: only the approval of this task, and only after reading it.
    ran 1 agent9s handoff inbox list || stuck
    for record in $(printf '%s\n' "$out" | awk -v task="$task" '$4 == "task.approve" && $NF == task { print $1 }'); do
      ran 1 agent9s handoff inbox show "$record" || stuck
      ran 1 agent9s handoff inbox ack "$record" || stuck
    done
  done
}
