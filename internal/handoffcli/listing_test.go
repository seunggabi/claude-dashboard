package handoffcli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/seunggabi/claude-dashboard/internal/session"
)

// "cd-p " and "cd-p" are different sessions, as are "dir " and "dir".
func TestListingKeepsSpaces(t *testing.T) {
	if alone(t) {
		return
	}
	for _, name := range []string{"cd-p ", " cd-p", "  "} {
		t.Run(name, func(t *testing.T) {
			s := newServer(t)
			dir := filepath.Join(os.Getenv("HOME"), "dir ")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			// The only session: its name and its path are each at an end of
			// the output.
			s.tmux("new-session", "-d", "-s", name, "-c", dir, s.agent("claude"))

			paths, err := session.NewManager(client(t)).SessionPaths(context.Background())
			if err != nil || len(paths) != 1 || !strings.HasSuffix(paths[name], "/dir ") {
				t.Errorf("paths = %q, %v", paths, err)
			}
			got := listSessions(t)
			if len(got) != 1 || got[0].Name != name || !strings.HasSuffix(got[0].Path, "/dir ") {
				t.Errorf("sessions = %+v", got)
			}
		})
	}
}

// A restarted server numbers its sessions from the start again, so names and
// paths taken from two servers must never be put together.
func TestListingAcrossARestart(t *testing.T) {
	if alone(t) {
		return
	}
	realTmux, err := exec.LookPath("tmux")
	if err != nil {
		realTmux = "tmux"
	}
	for _, list := range []string{"paths", "sessions"} {
		t.Run(list, func(t *testing.T) {
			s := newServer(t)
			before, after := filepath.Join(os.Getenv("HOME"), "before"), filepath.Join(os.Getenv("HOME"), "after")
			for _, dir := range []string{before, after} {
				if err := os.Mkdir(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			s.tmux("new-session", "-d", "-s", "old", "-c", before, s.agent("claude"))

			// Restarts the server right after the first listing.
			done := filepath.Join(os.Getenv("HOME"), "restarted")
			shadow(t, "tmux", "'"+realTmux+`' "$@"; status=$?
case "$*" in *list-sessions*) if [ ! -e '`+done+`' ]; then
	: >'`+done+`'
	'`+realTmux+`' kill-server
	'`+realTmux+`' -f /dev/null new-session -d -s new -c '`+after+`' 'sleep 600'
fi ;; esac
exit $status
`)

			got := map[string]string{}
			if list == "paths" {
				paths, err := session.NewManager(client(t)).SessionPaths(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				got = paths
			} else {
				refs, err := client(t).Sessions(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				for _, ref := range refs {
					got[ref.Name] = ref.Path
				}
			}
			if _, err := os.Stat(done); err != nil {
				t.Fatalf("the server was not restarted: %v", err)
			}
			if len(got) != 1 || !strings.HasSuffix(got["old"], "/before") {
				t.Errorf("listing = %q, want old in %s", got, before)
			}
		})
	}
}
