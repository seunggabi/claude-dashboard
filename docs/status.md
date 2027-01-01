# Status and notifications

## Status from the screen

| Status | Indicator | Detected when |
|--------|-----------|---------------|
| `● active` | Green | The tmux session produced output in the last 2 seconds |
| `◎ waiting` | Amber | One of the last 20 pane lines ends with `?` or contains a `y/n` prompt |
| `○ idle` | Gray | Neither of the above |
| `⊘ terminal` | Blue | Claude or Codex is running in a terminal tab outside tmux (read-only) |

## Status from the Claude Code hooks

The checks above are a guess from the screen. [Claude Code hooks](../README.md#exact-status-with-claude-code-hooks) can report the state instead: a session shows `waiting` as soon as Claude asks for permission or asks a question, and `active` while Claude works, even when its output is quiet.

`agent9s hook` stores the state in the `@claude_state` option of the tmux session that runs Claude, and does nothing outside tmux. After `idle` (Claude finished its turn) the screen check above decides between `waiting` and `idle`. Claude Code fires no hook when you interrupt it or cancel a prompt, so the screen check also takes over when an `active` report sees no output for 30 seconds, or when the pane keeps changing more than 5 seconds after a `waiting` report. The state belongs to the tmux session, so two Claude panes in one session share it.

## Desktop notification

With `notify: true` in the [configuration](../README.md#configuration) you get a desktop notification. macOS uses `osascript`, Linux `notify-send`.

**Claude waits for you.** It names the tmux session each time Claude asks for permission or asks a question.

- It is sent by `agent9s hook waiting`, so it needs the [hooks](../README.md#exact-status-with-claude-code-hooks).
- It covers every tmux session that runs Claude with them, attached or not; a Claude outside tmux sends none.

**Linked [handoff](handoff.md) sessions.** There is also one for each new question and each review request between them.

- It names the two sessions and never holds any text of a message.
- The dashboard sends it while it is open, and otherwise `agent9s status`, so it needs one of the two.
- `notify_questions: false` and `notify_reviews: false` turn them off separately.

## Codex sessions

- Newer versions of Codex run their commands in a shared background server, with the `$TMUX_PANE` of the session that started it first. So agent9s starts Codex with `--no-daemon` when `codex --help` lists that option, except for subcommands such as `resume` and with `--remote` or `--cloud`. For a handoff, write it yourself there: `a9x -- resume --no-daemon --last`.
- The CLI column and the session detail view (`d`) show which agent a session runs.
- Status comes from the screen check above; the hooks are Claude Code only.
- The overview (`o`) and the conversation history of terminal sessions read Claude Code logs, so they are empty for `codex` sessions.
- A tmux session counts as `codex` when a process named `codex` (or `node …/codex.js`) runs in any of its panes. A `codex` binary under another name is not recognised.
- `new --cli codex` does not attach to an existing session that runs `claude` (or the other way round); it stops and prints a command with a free name to copy, such as `agent9s new --name=k2-codex --cli codex`.
