# Prepares a throwaway environment for recording demo/demo.gif.
# Sourced by demo.tape from the repository root; not meant to be run directly.

# 124 for the CLI column, and 134 for the whole table in the popup, which is smaller. The
# name column is 10 wide then, so the names are short.
. demo/env.sh && demo_columns 134 && demo_tmux || return 1

mkdir -p "$HOME/api/internal/auth" "$HOME/web" "$HOME/infra" "$HOME/pay"
cat > "$HOME/api/internal/auth/login.go" <<'END'
package auth

import "net/http"

// Login checks the password and starts a session.
func Login(w http.ResponseWriter, r *http.Request) {
	user, err := check(r)
	if err != nil {
		http.Error(w, "wrong user or password", http.StatusUnauthorized)
		return
	}
	start(w, user)
}
END
demo_repo "$HOME/api" feat/rate-limit
demo_repo "$HOME/web" feat/settings-forms
demo_repo "$HOME/infra" main
demo_repo "$HOME/pay" fix/retry

# Uncommitted work for the git changes view (g): a changed file and a new one.
cat > "$HOME/api/internal/auth/login.go" <<'END'
package auth

import "net/http"

// Login checks the password and starts a session. It allows five tries per minute.
func Login(w http.ResponseWriter, r *http.Request) {
	if !limit.Allow(r.RemoteAddr) {
		http.Error(w, "too many tries, wait a minute", http.StatusTooManyRequests)
		return
	}
	user, err := check(r)
	if err != nil {
		http.Error(w, "wrong user or password", http.StatusUnauthorized)
		return
	}
	start(w, user)
}
END
printf 'package auth\n' > "$HOME/api/internal/auth/limit.go"

tmux new-session -d -s cd-web -c "$HOME/web" "claude waiting"
tmux new-session -d -s cd-infra -c "$HOME/infra" "claude idle"
tmux new-session -d -s cd-pay -c "$HOME/pay" "codex working"

# Conversation logs for the overview view (o). Claude Code names the log
# directory after the working directory with every non-alphanumeric
# character replaced by "-".
demo_log() {
  local dir="$HOME/.claude/projects/$(printf '%s' "$1" | sed 's/[^a-zA-Z0-9]/-/g')"
  mkdir -p "$dir"
  printf '%s\n' "${@:2}" > "$dir/demo.jsonl"
}
demo_log "$HOME/api" \
  '{"type":"user","message":{"role":"user","content":"Add rate limiting to the login endpoint"}}' \
  '{"type":"ai-title","aiTitle":"Rate limit the login endpoint"}' \
  '{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"TodoWrite","input":{"todos":[{"content":"Read the auth middleware","status":"completed"},{"content":"Add a token bucket per IP","status":"in_progress"},{"content":"Write tests for 429 responses","status":"pending"}]}}]}}'
demo_log "$HOME/web" \
  '{"type":"user","message":{"role":"user","content":"Migrate the settings page to the new form library"}}' \
  '{"type":"ai-title","aiTitle":"Migrate settings page forms"}' \
  '{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"TodoWrite","input":{"todos":[{"content":"Replace the profile form","status":"completed"},{"content":"Replace the billing form","status":"completed"},{"content":"Remove the old form library","status":"pending"}]}}]}}'

cd "$HOME/api"
PS1='$ '
echo "demo ready"
