package handoffcli

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// A session with both CLIs is one row, also when grouped, and whoami agrees.
func TestSessionWithBothCLIs(t *testing.T) {
	if alone(t) {
		return
	}
	s := newServer(t)
	s.tmux("new-session", "-d", "-s", "main", s.agent("claude"))
	s.tmux("new-window", "-d", "-t", "=main:", s.agent("codex"))
	s.tmux("new-session", "-d", "-s", "view", "-t", "=main")

	both := []string{"claude", "codex"}
	got := listSessions(t)
	if len(got) != 1 || got[0].Name != "main" || !reflect.DeepEqual(got[0].CLIs, both) {
		t.Fatalf("sessions = %+v", got)
	}

	t.Setenv("TMUX", s.tmux("display-message", "-p", "#{socket_path},#{pid},0"))
	for _, pane := range strings.Split(s.tmux("list-panes", "-s", "-t", "=view:", "-F", "#{pane_id}"), "\n") {
		t.Setenv("TMUX_PANE", pane)
		if me := whoami(t); me.Name != "main" || !reflect.DeepEqual(me.CLIs, both) {
			t.Errorf("pane %s: whoami = %+v", pane, me)
		}
	}
}

// shadow puts a shell script in front of a program on PATH.
func shadow(t *testing.T, name, script string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestSessionsReportsFailures(t *testing.T) {
	if alone(t) {
		return
	}
	real, err := exec.LookPath("tmux")
	if err != nil {
		real = "tmux"
	}
	for name, fake := range map[string][2]string{
		"ps":         {"ps", "exit 1\n"},
		"list-panes": {"tmux", `case "$*" in *list-panes*) exit 1 ;; esac` + "\nexec '" + real + `' "$@"` + "\n"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newServer(t)
			s.tmux("new-session", "-d", "-s", "a", s.agent("claude"))
			shadow(t, fake[0], fake[1])
			if code, r := runJSON(t, "sessions"); code != 1 || r.OK {
				t.Errorf("exit %d, %s", code, r.Data)
			}
		})
	}
}

// A session that ends while the list is being made is left out.
func TestSessionsSkipsOneThatEnded(t *testing.T) {
	if alone(t) {
		return
	}
	real, err := exec.LookPath("tmux")
	if err != nil {
		real = "tmux"
	}
	s := newServer(t)
	s.tmux("new-session", "-d", "-s", "stays", s.agent("claude"))
	s.tmux("new-session", "-d", "-s", "goes", s.agent("codex"))
	id := s.tmux("display-message", "-p", "-t", "=goes:", "#{session_id}")
	// Ends "goes" just before its panes are asked for.
	shadow(t, "tmux", `case "$*" in *list-panes*'`+id+`'*) '`+real+`' kill-session -t '`+id+`' ;; esac`+
		"\nexec '"+real+`' "$@"`+"\n")
	got := listSessions(t)
	if len(got) != 1 || got[0].Name != "stays" {
		t.Errorf("sessions = %+v", got)
	}
}
