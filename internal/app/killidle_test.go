package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/seunggabi/agent9s/internal/config"
	"github.com/seunggabi/agent9s/internal/session"
	"github.com/seunggabi/agent9s/internal/tmux"
)

// With a session that cannot be read, nothing is killed on a guess and the status line
// does not count a part of the sessions as all of them.
func TestSessionsThatCannotBeRead(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CACHE_HOME", dir)
	t.Setenv("TMUX", "")
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	t.Setenv("DIR", dir)
	for name, text := range map[string]string{
		"ps": "echo 'PID PPID TTY %CPU %MEM ARGS'\n",
		// own is not known to be an agent's session without an answer about its panes.
		"tmux": `echo "$*" >> "$DIR/calls"
mode=$(cat "$DIR/mode")
case "$mode $*" in
*has-session*) echo killed; exit ;;
"new "*'list-panes -a'*) exit 1 ;;
"new "*'list-panes -s -t $2'*) exec sleep 60 ;;
"unread "*'capture-pane -t $0 '*) exit 1 ;;
esac
case "$*" in
*list-sessions*) printf 'N|$0|cd-idle\nN|$1|cd-ask\n'
	[ "$mode" = new ] && printf 'N|$2|own\n'
	printf 'S|$0|1700000000|0|1|1700000000||/\nS|$1|1700000000|0|1|1700000000|waiting:1700000000|/\n'
	if [ "$mode" = new ]; then printf 'S|$2|1700000000|0|1|1700000000||/\n'; fi ;;
*list-panes*) printf '$0 1 100 codex\n$1 1 200 codex\n' ;;
*capture-pane*) echo done ;;
esac
`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	client, err := tmux.NewClient()
	if err != nil {
		t.Fatal(err)
	}
	mode := func(m string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "mode"), []byte(m), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "calls"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	killed := func() bool {
		t.Helper()
		calls, err := os.ReadFile(filepath.Join(dir, "calls"))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Contains(string(calls), "kill-session")
	}
	model := func() Model { return Model{manager: session.NewManager(client), cfg: config.DefaultConfig()} }

	mode("")
	all, err := model().manager.List(t.Context())
	i := slices.IndexFunc(all, func(s session.Session) bool { return s.Name == "cd-idle" })
	if err != nil || i < 0 {
		t.Fatalf("%+v, %v", all, err)
	}
	idle := all[i : i+1]
	if got := computeStatusSummary(); !strings.Contains(got, "1 waiting") {
		t.Fatalf("status line %q", got)
	}
	if msg := model().killIdle(idle)().(KillMsg); msg.Err != nil || !killed() {
		t.Fatalf("an idle session was not killed: %v", msg.Err)
	}

	mode("unread")
	if msg := model().killIdle(idle)().(KillMsg); msg.Err == nil || !strings.Contains(msg.Err.Error(), "status unknown") || killed() {
		t.Errorf("unread: %v, killed %v", msg.Err, killed())
	}

	// Both at once, so that the test waits for tmux only once.
	mode("new")
	var wg sync.WaitGroup
	wg.Go(func() {
		if got := computeStatusSummary(); got != "" {
			t.Errorf("status line %q", got)
		}
	})
	msg := model().killIdle(idle)().(KillMsg)
	wg.Wait()
	if msg.Err == nil || !strings.Contains(msg.Err.Error(), "cannot be read") || killed() {
		t.Errorf("a session is missing: %v, killed %v", msg.Err, killed())
	}
}
