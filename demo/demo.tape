# Records demo/demo.gif. Run from the repository root:
#
#   make demo
#
# The sessions run demo/stub/claude, a stub that imitates the output of Claude Code
# and Codex, so recording needs neither an API key nor a real project.

Output demo/demo.gif

Require tmux

Set Shell bash
Set FontSize 14
Set Width 1400
Set Height 700
Set Padding 16
Set TypingSpeed 80ms

Hide
Type "source demo/setup.sh" Enter
Wait+Screen@60s /demo ready/
Type "clear" Enter
Sleep 500ms
Show

# Dashboard: claude and codex sessions, one of them waiting for an answer
Type "claude-dashboard" Sleep 500ms Enter
Sleep 4s
Screenshot demo/shots/1-dashboard.png

# Uncommitted git changes of the first session
Type "g" Sleep 4s
Screenshot demo/shots/2-git.png
Escape Sleep 1s

# Logs of the session that is waiting for an answer
Down Sleep 400ms
Down Sleep 400ms
Down Sleep 1s
Type "l" Sleep 3s
Screenshot demo/shots/3-logs.png
Escape Sleep 1s

# Overview: title, last prompt and todos of every session
Type "o" Sleep 4s
Screenshot demo/shots/4-overview.png
Escape Sleep 1s

# Filter: it also finds the agent
Type "/" Sleep 500ms
Type "codex" Sleep 1s
Enter Sleep 2s
Screenshot demo/shots/5-filter.png
Type "/" Sleep 300ms
Escape Sleep 1s

# New session
Type "n" Sleep 1s
Type "docs" Sleep 1s
Screenshot demo/shots/6-create.png
Enter Sleep 3s
Screenshot demo/shots/7-created.png

# Attach to the first session
Up Sleep 300ms
Up Sleep 300ms
Up Sleep 300ms
Up Sleep 600ms
Enter Sleep 3s
Screenshot demo/shots/8-attached.png

# Popup dashboard from inside the session, then switch to another session
Ctrl+B Sleep 300ms
Type "g" Sleep 3500ms
Screenshot demo/shots/9-popup.png
Down Sleep 500ms
Down Sleep 500ms
Down Sleep 600ms
Enter Sleep 3s
Screenshot demo/shots/10-switched.png

# Detach back to the dashboard
Ctrl+B Sleep 300ms
Type "d" Sleep 3s
Screenshot demo/shots/11-detached.png

Type "q" Sleep 1s

# Nothing of this recording may show up in the next one.
Hide
Type "tmux kill-server" Enter
Sleep 1s
