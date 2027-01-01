package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/seunggabi/agent9s/internal/tmux"
)

// firstLook is the first refresh, which has no earlier one to go by, with a tmux that runs
// script first.
func firstLook(t *testing.T, limit time.Duration, script string) (string, error) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	for name, text := range map[string]string{
		"ps": "echo 'PID PPID TTY %CPU %MEM ARGS\n100 1 ttys001 1 1 codex\n200 1 ttys002 1 1 codex\n300 1 ttys003 1 1 zsh'\n",
		"tmux": script + `
case "$*" in
*list-sessions*) printf 'N|$0|work\nN|$1|cd-a\nN|$2|shell\n'
	for n in 0 1 2; do printf 'S|$%s|1700000000|0|1|1700000000|waiting:1700000000|/\n' $n; done ;;
*'list-panes -s -t $0'*) echo '$0 1 100 codex' ;;
*'list-panes -s -t $1'*) echo '$1 1 200 codex' ;;
*'list-panes -s -t $2'*) echo '$2 1 300 zsh' ;;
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
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	found, err := NewDetector(client).Detect(ctx)
	out := ""
	for _, s := range found {
		out += fmt.Sprintf("%s:%s:%s ", s.Name, s.Agent, s.PID)
	}
	return out, err
}

// Without the call for all sessions, each one is asked for.
func TestPanesWithoutTheCallForAll(t *testing.T) {
	for name, script := range map[string]string{
		"it fails":           `case "$*" in *'list-panes -a'*) exit 1 ;; esac`,
		"it does not end":    `case "$*" in *'list-panes -a'*) exec sleep 60 ;; esac`,
		"it lacks a session": `case "$*" in *'list-panes -a'*) echo '$1 1 200 codex'; exit ;; esac`,
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := firstLook(t, 20*time.Second, script); err != nil || got != "work:codex:100 cd-a:codex:200 " {
				t.Errorf("%q, %v", got, err)
			}
		})
	}
}

func TestNoAnswerAboutPanesEndsInTime(t *testing.T) {
	for name, tc := range map[string]struct {
		script string
		want   error
	}{
		"panes":      {`case "$*" in *list-panes*) exec sleep 60 ;; esac`, context.DeadlineExceeded},
		"everything": {"exec sleep 60", tmux.ErrHangs},
	} {
		t.Run(name, func(t *testing.T) {
			started := time.Now()
			if got, err := firstLook(t, 7*time.Second, tc.script); !errors.Is(err, tc.want) {
				t.Errorf("%q, %v", got, err)
			}
			if took := time.Since(started); took > 12*time.Second {
				t.Errorf("it took %v", took)
			}
		})
	}
}
