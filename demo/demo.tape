# Records demo/demo.gif. Run from the repository root:
#
#   make demo
#
# The sessions run demo/stub/claude, a stub that imitates the output of Claude Code
# and Codex, so recording needs neither an API key nor a real project.

Output demo/demo.gif

Require tmux

Set Shell bash
Set FontSize 20
Set LetterSpacing 0
Set Width 1640
Set Height 720
Set Padding 16
Set TypingSpeed 45ms

Hide
Type "source demo/setup.sh" Enter
Wait+Screen@60s /demo ready/
Type "clear" Enter
Sleep 500ms
Show

# Claude in the current directory
Type "a9c" Sleep 400ms Enter
Wait+Screen@15s /claude \(demo stub\)/
Sleep 600ms
Type "Add rate limiting to the login endpoint" Sleep 300ms Enter
Sleep 1500ms
Screenshot demo/shots/1-claude.png
Ctrl+B Sleep 200ms
Type "d"
Wait+Screen@10s /detached/
Sleep 500ms

# Codex in the same directory, in a session with a name
Type "a9x review" Sleep 400ms Enter
Wait+Screen@15s /codex \(demo stub\)/
Sleep 600ms
Type "Review the login endpoint" Sleep 300ms Enter
Sleep 1500ms
Screenshot demo/shots/2-codex.png
Ctrl+B Sleep 200ms
Type "d"
Sleep 1s

# Dashboard: both, and the sessions of other projects. One waits for an answer
Type "a9" Sleep 300ms Enter
Wait+Screen@15s /UPTIME/
Sleep 4s
Screenshot demo/shots/3-dashboard.png

# Uncommitted git changes of the first session
Type "g" Sleep 3500ms
Screenshot demo/shots/4-git.png
Escape Sleep 600ms

# Overview: title, last prompt and todos of every session
Type "o" Sleep 3500ms
Screenshot demo/shots/5-overview.png
Escape Sleep 600ms

# Attach to the session that waits for an answer
Down Sleep 250ms
Down Sleep 250ms
Down Sleep 250ms
Down Sleep 600ms
Enter Sleep 2500ms
Screenshot demo/shots/6-attached.png

# Popup dashboard from inside the session, then switch to another session
Ctrl+B Sleep 200ms
Type "g" Sleep 3s
Screenshot demo/shots/7-popup.png
Down Sleep 600ms
Enter Sleep 2s
Screenshot demo/shots/8-switched.png

# Detach back to the dashboard
Ctrl+B Sleep 200ms
Type "d" Sleep 2s
Screenshot demo/shots/9-detached.png

# Nothing of this recording may show up in the next one.
Hide
Type "q" Sleep 500ms
Type "tmux kill-server" Enter
Sleep 1s
