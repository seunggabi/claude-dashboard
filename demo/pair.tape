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

# One command: it shows what it will do and asks
Type 'a9p -- "Add a --json option to status"' Sleep 400ms Enter
Wait+Screen@15s /y\/N/
Sleep 3500ms
Screenshot demo/shots/p1-plan.png
Type "y" Sleep 300ms Enter

# Codex has written a design
Wait+Screen@30s /Is it approved/
Sleep 3500ms
Screenshot demo/shots/p2-codex.png
Ctrl+B Sleep 200ms
Type "d"
Wait+Screen@10s /detached/
Sleep 500ms
Type "clear" Enter Sleep 300ms

# The user reads and approves it. Ctrl+Y types its ID, see demo/setup-pair.sh
Type "a9h design show " Sleep 200ms Ctrl+Y Sleep 400ms Enter
Wait+Screen@10s /Verification commands/
Sleep 4500ms
Screenshot demo/shots/p3-design.png
Type "a9h design approve " Sleep 200ms Ctrl+Y Sleep 400ms Enter
Wait+Screen@10s /Approved: by the user/
Sleep 1500ms
Screenshot demo/shots/p4-approved.png

# Back to Codex, over the dashboard
Type "a9" Sleep 300ms Enter
Wait+Screen@15s /PARTNER/
Sleep 2500ms
Screenshot demo/shots/p5-linked.png
Down Sleep 500ms
Enter
Wait+Screen@10s /Is it approved/
Sleep 500ms
Type "Yes, and you may run its commands" Sleep 300ms Enter

# Codex sends the design, Claude builds it, Codex reviews and approves the result
Wait+Screen@60s /The result is approved/
Sleep 3s
Screenshot demo/shots/p6-done.png

# Both sessions, and the finished task
Ctrl+B Sleep 200ms
Type "d"
Wait+Screen@10s /PARTNER/
Sleep 2s
Screenshot demo/shots/p7-list.png
Down Sleep 400ms
Type "d" Sleep 3500ms
Screenshot demo/shots/p8-task.png

Hide
Escape Sleep 500ms
Type "q" Sleep 500ms
Type "tmux kill-server" Enter
Sleep 1s
