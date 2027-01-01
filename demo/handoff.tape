# Records demo/handoff.gif. Run from the repository root, outside tmux:
#
#   make demo
#
# The sessions run stand-ins for codex and claude (demo/stub). Everything that the
# screens show was written before the recording starts, by demo/setup-handoff.sh.

Output demo/handoff.gif

Require tmux
Require jq

Set Shell bash
Set FontSize 20
Set LetterSpacing 0
Set Width 1430
Set Height 810
Set Padding 16
Set TypingSpeed 80ms

Hide
Type "source demo/setup-handoff.sh" Enter
Wait+Screen@60s /demo ready/
Type "clear" Enter
Sleep 500ms
Show

# List: two linked sessions with role, partner and the state of the task
Type "a9" Sleep 500ms Enter
Wait+Screen@15s /PARTNER/
Sleep 4s
Screenshot demo/shots/h1-list.png

# Detail view of codex: both tasks, the open question first
Type "d" Sleep 3500ms
Screenshot demo/shots/h2-detail.png

# The design that the task was sent with
Type "v" Sleep 4500ms
Screenshot demo/shots/h3-design.png
Escape Sleep 800ms

# The question of claude
Type "a" Sleep 4500ms
Screenshot demo/shots/h4-question.png
Escape Sleep 800ms

# The other task: the result that waits for a review
Down Sleep 1s
Type "w" Sleep 9s
Screenshot demo/shots/h5-review.png
Escape Sleep 800ms
Escape Sleep 1500ms

Hide
Type "q" Sleep 500ms
Type "tmux kill-server" Enter
Sleep 1s
