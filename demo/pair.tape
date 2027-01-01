# Records demo/pair.gif. Run from the repository root, outside tmux:
#
#   make demo
#
# The sessions run stand-ins for codex and claude (demo/stub). What they do is in
# demo/pair-roles.sh: they really run the handoff commands that the screens show.

Output demo/pair.gif

Require tmux

Set Shell bash
Set FontSize 22
Set LetterSpacing 0
Set Width 1580
Set Height 830
Set Padding 16
Set Framerate 25
Set TypingSpeed 45ms

Hide
Type "source demo/setup-pair.sh" Enter
Wait+Screen@60s /demo ready/
Type "clear" Enter
Sleep 500ms
Show

# One command: it shows what it will do, asks, and starts both in the background
Type 'a9p --detach -- "Add a --json option to status"' Sleep 300ms Enter
Wait+Screen@15s /y\/N/
Sleep 2500ms
Screenshot demo/shots/p1-plan.png
Type "y" Sleep 300ms Enter
Wait+Screen@30s /all that follows/
Sleep 2s
Screenshot demo/shots/p2-started.png

# Codex has written a design
Type "a9h next" Sleep 300ms Enter
Wait+Screen@10s /YOUR TURN/
Sleep 2500ms
Screenshot demo/shots/p3-next.png
Hide
Type "clear" Enter Sleep 300ms
Show

# The user reads it and approves what was shown
Type "a9h design review" Sleep 300ms Enter
Wait+Screen@10s /Approve version/
Sleep 3500ms
Screenshot demo/shots/p4-review.png
Type "y" Sleep 300ms Enter
Wait+Screen@10s /Approved: [a-z0-9]{10}/
Sleep 1s
Screenshot demo/shots/p5-approved.png

# Codex has sent the design by itself. Claude builds it, Codex reviews the result
Type "a9 attach cd-app-codex" Sleep 300ms Enter
Wait+Screen@60s /The result is approved/
Sleep 1500ms
Screenshot demo/shots/p6-codex.png
Ctrl+B Sleep 200ms
Type "d"
Wait+Screen@10s /detached/
Hide
Type "clear" Enter Sleep 300ms
Show

# The task is done
Type "a9h next" Sleep 300ms Enter
Wait+Screen@10s /LAST FINISHED/
Sleep 2s
Screenshot demo/shots/p7-finished.png

# Both sessions
Type "a9" Sleep 300ms Enter
Wait+Screen@15s /PARTNER/
Sleep 2500ms
Screenshot demo/shots/p8-list.png

Hide
Type "q" Sleep 500ms
Type "tmux kill-server" Enter
Sleep 1s
