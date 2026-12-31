package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/seunggabi/claude-dashboard/internal/tmux"
)

// When ps fails, nothing that was in the list looks as if it had ended.
func TestDetectWithoutPs(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	t.Setenv("DIR", dir)
	for name, text := range map[string]string{
		"ps": `[ ! -e "$DIR/broken" ] || exit 1
echo 'PID PPID TTY %CPU %MEM ARGS
100 1 ttys001 1.5 2.5 codex
200 1 ttys002 0.5 0.5 claude'
`,
		"lsof": "echo n/\n",
		"tmux": `case "$*" in
*list-sessions*) printf 'N|$0|work\nN|$1|cd-a\nN|$2|shell\n'
	for n in 0 1 2; do printf 'S|$%s|1700000000|0|1|1700000000||/\n' $n; done ;;
*pane_current_command*) echo '900 zsh' ;;
*'list-panes -s -t $0'*) echo '1 100' ;;
*list-panes*) echo '1 999' ;;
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
	look := func(d *Detector) (string, error) {
		found, err := d.Detect(context.Background())
		out := ""
		for _, s := range found {
			out += fmt.Sprintf("%s:%s:%v ", s.Name, s.Agent, s.NoProcess)
		}
		return out, err
	}

	d := NewDetector(client)
	if got, err := look(d); err != nil || got != "work:codex:false cd-a:claude:false terminal/ttys002:claude:false " {
		t.Fatalf("with ps: %q, %v", got, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "broken"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if got, err := look(d); !errors.Is(err, ErrNoProcesses) || got != "work:codex:true cd-a:claude:true terminal/ttys002:claude:true " {
			t.Errorf("without ps: %q, %v", got, err)
		}
	}
	// Nothing is known from before: no guess about the agent.
	if got, err := look(NewDetector(client)); !errors.Is(err, ErrNoProcesses) || got != "cd-a::true " {
		t.Errorf("without ps from the start: %q, %v", got, err)
	}
}
