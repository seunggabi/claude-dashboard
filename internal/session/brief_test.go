package session

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/seunggabi/agent9s/internal/tmux"
)

// The short list has the sessions of the full one, without a call for each of them.
func TestListBrief(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	t.Setenv("DIR", dir)
	// Other tests leave directories for the same PIDs.
	cwdCache = map[string]cwdCacheEntry{}
	defer func() { cwdCache = map[string]cwdCacheEntry{} }()
	for name, text := range map[string]string{
		"ps":   "echo 'PID PPID TTY %CPU %MEM ARGS\n100 1 ttys001 1.5 2.5 codex\n200 1 ttys002 0.5 0.5 claude'\n",
		"lsof": "touch \"$DIR/asked\"; echo n/term\n",
		"tmux": `case "$*" in
*list-sessions*) printf 'N|$0|work\nS|$0|1700000000|0|1|1700000000||/w\n' ;;
*list-panes*) echo '$0 1 100 codex' ;;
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
	m := NewManager(client)
	brief, err := m.ListBrief(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "asked")); err == nil {
		t.Error("the short list asked lsof")
	}
	full, err := m.List(context.Background())
	if err != nil || len(full) != 2 || len(brief) != 2 {
		t.Fatalf("%+v and %+v, %v", brief, full, err)
	}
	if full[0].CPU == 0 || full[1].Path != "/term" {
		t.Errorf("the full list lacks something: %+v", full)
	}
	for i, s := range full {
		s.CPU, s.Memory = 0, 0
		if !s.Managed {
			s.Path, s.Project = "", ""
		}
		if brief[i] != s {
			t.Errorf("got  %+v\nwant %+v", brief[i], s)
		}
	}
}
