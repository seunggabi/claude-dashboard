package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/seunggabi/agent9s/internal/tmux"
)

// A busy tmux answers the list and nothing about one session after another. A refresh
// waits for one such call, not for one per session.
func TestACallThatHangsEndsTheAsking(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	t.Setenv("DIR", dir)
	for name, text := range map[string]string{
		"ps": "echo 'PID PPID TTY %CPU %MEM ARGS\n100 1 ttys001 1 1 codex\n300 1 ttys003 1 1 zsh\n400 1 ttys004 1 1 codex'\n",
		"tmux": `echo "$*" >> "$DIR/calls"
mode=$(cat "$DIR/mode")
case "$mode $*" in
"panes "*list-panes*|"screen "*capture-pane*|"one "*'capture-pane -t $0 '*) exec sleep 60 ;;
"gone "*'list-panes -a'*|"gone "*'list-panes -s -t $0'*) exit 1 ;;
esac
case "$*" in
*list-sessions*) printf 'N|$0|work\nN|$1|named\nN|$2|cd-a\n'
	for n in 0 1 2; do printf 'S|$%s|1700000000|0|1|1700000000||/\n' $n; done ;;
*'list-panes -a'*) printf '$0 1 100 codex\n$1 1 300 my-claude\n$2 1 400 codex\n' ;;
*'list-panes -s -t $0'*) echo '$0 1 100 codex' ;;
*'list-panes -s -t $1'*) echo '$1 1 300 my-claude' ;;
*'list-panes -s -t $2'*) echo '$2 1 400 codex' ;;
*capture-pane*) echo 'Go on?' ;;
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
	// look is one refresh and the number of its calls for panes and for screens.
	look := func(d *Detector, mode string) (out string, panes, screens int, err error) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "mode"), []byte(mode), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "calls"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		found, err := d.Detect(context.Background())
		for _, s := range found {
			out += fmt.Sprintf("%s:%s:%s:%s ", s.Name, s.Agent, s.PID, s.Status)
			if s.NoStatus {
				out += "(not read) "
			}
		}
		calls, readErr := os.ReadFile(filepath.Join(dir, "calls"))
		if readErr != nil {
			t.Fatal(readErr)
		}
		return out, strings.Count(string(calls), "list-panes"), strings.Count(string(calls), "capture-pane"), err
	}

	const good = "work:codex:100:waiting named:claude:300:waiting cd-a:codex:400:waiting "
	const kept = "work:codex:100:waiting (not read) named:claude:300:waiting (not read) cd-a:codex:400:waiting (not read) "
	d := NewDetector(client)
	for _, step := range []struct {
		name, mode, want string
		panes, screens   int
	}{
		{"all answered", "", good, 1, 3},
		{"no panes", "panes", kept, 2, 0},
		{"answered again", "", good, 1, 3},
		{"an error at once", "gone", good, 4, 3},
		{"no screen", "screen", kept, 1, 1},
		// The one that hung is asked last, so the others are read. The order stays.
		{"one stuck screen", "one", "work:codex:100:waiting (not read) named:claude:300:waiting cd-a:codex:400:waiting ", 1, 3},
		{"answered once more", "", good, 1, 3},
	} {
		if step.mode == "one" { // named hung once, before the last time that work did
			for key, s := range d.last {
				if strings.HasPrefix(key, "$1 ") {
					s.hung = time.Unix(1, 0)
					d.last[key] = s
				}
			}
		}
		got, panes, screens, err := look(d, step.mode)
		if err != nil || got != step.want || panes != step.panes || screens != step.screens {
			t.Errorf("%s: %q, %v, %d calls for panes, %d for screens", step.name, got, err, panes, screens)
		}
	}

	// A session that was never seen and was not asked about is missing from the list,
	// so the list is not taken for the whole one.
	got, panes, screens, err := look(NewDetector(client), "panes")
	if !errors.Is(err, tmux.ErrHangs) || panes != 2 || screens != 0 {
		t.Errorf("first look: %q, %v, %d calls for panes, %d for screens", got, err, panes, screens)
	}
}
