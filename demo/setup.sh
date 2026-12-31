# Prepares a throwaway environment for recording demo/demo.gif.
# Sourced by demo.tape from the repository root; not meant to be run directly.

. demo/env.sh || return 1

mkdir -p "$HOME/code/api-server/internal/auth" "$HOME/code/web-app" "$HOME/code/infra" "$HOME/code/payments"
cat > "$HOME/code/api-server/internal/auth/login.go" <<'END'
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
demo_repo "$HOME/code/api-server" feat/rate-limit
demo_repo "$HOME/code/web-app" feat/settings-forms
demo_repo "$HOME/code/infra" main
demo_repo "$HOME/code/payments" fix/retry

# Uncommitted work for the git changes view (g): a changed file and a new one.
cat > "$HOME/code/api-server/internal/auth/login.go" <<'END'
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
printf 'package auth\n' > "$HOME/code/api-server/internal/auth/limit.go"

tmux new-session -d -s cd-api-server -c "$HOME/code/api-server" "claude working"
tmux new-session -d -s cd-web-app -c "$HOME/code/web-app" "claude waiting"
tmux new-session -d -s cd-infra -c "$HOME/code/infra" "claude idle"
tmux new-session -d -s cd-payments -c "$HOME/code/payments" "codex working"

claude-dashboard setup >/dev/null 2>&1

# Conversation logs for the overview view (o). Claude Code names the log
# directory after the working directory with every non-alphanumeric
# character replaced by "-".
demo_log() {
  local dir="$HOME/.claude/projects/$(printf '%s' "$1" | sed 's/[^a-zA-Z0-9]/-/g')"
  mkdir -p "$dir"
  printf '%s\n' "${@:2}" > "$dir/demo.jsonl"
}
demo_log "$HOME/code/api-server" \
  '{"type":"user","message":{"role":"user","content":"Add rate limiting to the login endpoint"}}' \
  '{"type":"ai-title","aiTitle":"Rate limit the login endpoint"}' \
  '{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"TodoWrite","input":{"todos":[{"content":"Read the auth middleware","status":"completed"},{"content":"Add a token bucket per IP","status":"in_progress"},{"content":"Write tests for 429 responses","status":"pending"}]}}]}}'
demo_log "$HOME/code/web-app" \
  '{"type":"user","message":{"role":"user","content":"Migrate the settings page to the new form library"}}' \
  '{"type":"ai-title","aiTitle":"Migrate settings page forms"}' \
  '{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"TodoWrite","input":{"todos":[{"content":"Replace the profile form","status":"completed"},{"content":"Replace the billing form","status":"completed"},{"content":"Remove the old form library","status":"pending"}]}}]}}'

cd "$HOME/code"
PS1='$ '
echo "demo ready"
