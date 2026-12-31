package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/seunggabi/claude-dashboard/internal/tmux"
)

// Each call of a refresh fails, once or for the whole refresh. No session that is
// known changes because of it, and the next refresh is as before.
func TestAFailedCallChangesNoSession(t *testing.T) {
	const want = "work:codex:waiting:100:/ named:claude:waiting:300:/ cd-a:codex:waiting:400:/ terminal/ttys009:claude:terminal:900:/term "
	for name, c := range map[string]struct {
		call  string // part of the command line
		err   error  // of the refresh, when all the calls fail
		empty bool   // tmux cannot tell this from a server that has ended
	}{
		"the sessions":               {call: "tmux -u list-sessions", empty: true},
		"the panes of a free name":   {call: "tmux -u list-panes -s -t $0"},
		"the panes of a claude":      {call: "tmux -u list-panes -s -t $1"},
		"the panes of cd-a":          {call: "tmux -u list-panes -s -t $2"},
		"the panes of a shell":       {call: "tmux -u list-panes -s -t $3"},
		"the commands of a claude":   {call: "tmux list-panes -t $1"},
		"the commands of a shell":    {call: "tmux list-panes -t $3"},
		"the text of a free name":    {call: "tmux capture-pane -t $0"},
		"the text of cd-a":           {call: "tmux capture-pane -t $2"},
		"the processes":              {call: "ps ", err: ErrNoProcesses},
		"the directory of a process": {call: "lsof "},
	} {
		for _, fails := range []string{"once", "always"} {
			t.Run(name+" "+fails, func(t *testing.T) {
				dir := t.TempDir()
				t.Setenv("PATH", dir+":/usr/bin:/bin")
				t.Setenv("DIR", dir)
				head := `#!/bin/sh
line="${0##*/} $*"
echo "$line" >> "$DIR/calls"
case "$line" in "` + escaped(c.call) + `"*)
	[ ! -e "$DIR/always" ] || { echo "no server running on /x" >&2; exit 1; }
	[ ! -e "$DIR/once" ] || { mv "$DIR/once" "$DIR/done"; echo "no server running on /x" >&2; exit 1; } ;;
esac
`
				for file, text := range map[string]string{
					"ps": `echo 'PID PPID TTY %CPU %MEM ARGS
100 1 ttys001 1 1 codex
300 1 ttys003 1 1 zsh
400 1 ttys004 1 1 codex
500 1 ttys005 1 1 zsh
900 1 ttys009 1 1 claude'
`,
					"lsof": "echo n/term\n",
					"tmux": `case "$*" in
*list-sessions*) printf 'N|$0|work\nN|$1|named\nN|$2|cd-a\nN|$3|shell\n'
	for n in 0 1 2 3; do printf 'S|$%s|1700000000|0|1|1700000000||/\n' $n; done ;;
*'list-panes -s -t $0'*) echo '1 100' ;;
*'list-panes -s -t $1'*) echo '1 300' ;;
*'list-panes -s -t $2'*) echo '1 400' ;;
*'list-panes -s -t $3'*) echo '1 500' ;;
*'list-panes -t $1'*) echo '300 my-claude' ;;
*'list-panes'*) echo '500 zsh' ;;
*capture-pane*) echo 'Go on?' ;;
esac
`,
				} {
					if err := os.WriteFile(filepath.Join(dir, file), []byte(head+text), 0o755); err != nil {
						t.Fatal(err)
					}
				}
				client, err := tmux.NewClient()
				if err != nil {
					t.Fatal(err)
				}
				forget := func() { // the directories of processes
					cwdCacheMu.Lock()
					defer cwdCacheMu.Unlock()
					for pid, e := range cwdCache {
						e.expires = time.Time{}
						cwdCache[pid] = e
					}
				}
				defer func() { cwdCache = map[string]cwdCacheEntry{} }()
				d := NewDetector(client)
				look := func() (string, error) {
					forget()
					found, err := d.Detect(context.Background())
					out := ""
					for _, s := range found {
						out += fmt.Sprintf("%s:%s:%s:%s:%s ", s.Name, s.Agent, s.Status, s.PID, s.Path)
					}
					return out, err
				}
				if got, err := look(); err != nil || got != want {
					t.Fatalf("before: %q, %v", got, err)
				}
				if calls, _ := os.ReadFile(filepath.Join(dir, "calls")); lines(calls) != 1+1+4+2+3+1 {
					t.Errorf("a refresh makes %d calls:\n%s", lines(calls), calls)
				}

				if err := os.WriteFile(filepath.Join(dir, fails), nil, 0o600); err != nil {
					t.Fatal(err)
				}
				got, err := look()
				if fails == "always" && c.empty {
					if err != nil {
						t.Error(err)
					}
				} else if got != want || !errors.Is(err, c.err) {
					t.Errorf("while it fails: %q, %v", got, err)
				}
				if fails == "always" {
					if err := os.Remove(filepath.Join(dir, fails)); err != nil {
						t.Fatal(err)
					}
				} else if _, err := os.Stat(filepath.Join(dir, "done")); err != nil {
					t.Fatal("nothing failed")
				}
				if got, err := look(); err != nil || got != want {
					t.Errorf("after it: %q, %v", got, err)
				}
			})
		}
	}
}

func lines(text []byte) (n int) {
	for _, b := range text {
		if b == '\n' {
			n++
		}
	}
	return n
}

// escaped keeps the shell from replacing the ID of a session.
func escaped(call string) string {
	out := ""
	for _, r := range call {
		if r == '$' {
			out += `\`
		}
		out += string(r)
	}
	return out
}
