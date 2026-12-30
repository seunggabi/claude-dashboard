package handoffcli

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/seunggabi/claude-dashboard/internal/session"
)

// A dashboard refresh must not ask tmux more often because of the names the
// user gave their sessions.
func TestRefreshCallsDoNotGrowWithNames(t *testing.T) {
	realTmux, err := exec.LookPath("tmux")
	if err != nil {
		realTmux = "tmux"
	}
	s := newServer(t)
	agents := []string{"a1", "a2"}
	shells := []string{"s1", "s2"}
	for _, name := range agents {
		s.tmux("new-session", "-d", "-s", name, s.agent("claude"))
	}
	for _, name := range shells {
		s.tmux("new-session", "-d", "-s", name, "sleep 600")
	}
	// Quiet long enough that a refresh reads the pane to tell the status.
	time.Sleep(3200 * time.Millisecond)

	log := os.Getenv("HOME") + "/calls"
	shadow(t, "tmux", "echo \"$*\" >>'"+log+"'\nexec '"+realTmux+"' \"$@\"\n")
	refresh := func() (calls []string, listed int) {
		t.Helper()
		_ = os.Remove(log)
		found, err := session.NewDetector(client(t)).Detect(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range found {
			if f.Managed {
				listed++
			}
		}
		out, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Split(strings.TrimSpace(string(out)), "\n"), listed
	}

	plain, listed := refresh()
	if listed != len(agents) || !strings.Contains(strings.Join(plain, "\n"), "capture-pane") {
		t.Fatalf("listed %d sessions with calls %q", listed, plain)
	}
	for i, name := range append(agents, shells...) {
		s.tmux("rename-session", "-t", "="+name+":", []string{"작업 1", "my app", "작업 2", "other one"}[i])
	}
	odd, listed := refresh()
	if listed != len(agents) || len(odd) != len(plain) {
		t.Errorf("odd names: listed %d, %d calls instead of %d:\n%s", listed, len(odd), len(plain), strings.Join(odd, "\n"))
	}
}

// A "|" in a name must not turn it into the name of another session, which
// attach and kill would then reach.
func TestRefreshKeepsNamesWithBars(t *testing.T) {
	s := newServer(t)
	// tmux shows non-ASCII only to a client whose locale says UTF-8.
	t.Setenv("LC_ALL", "en_US.UTF-8")
	project := os.Getenv("HOME") + "/a|1|b"
	if err := os.Mkdir(project, 0o700); err != nil {
		t.Fatal(err)
	}
	want := []string{"cd-a", "cd-a|1|x", "작업|2"}
	for _, name := range want {
		s.tmux("new-session", "-d", "-s", name, "-c", project, s.agent("claude"))
	}
	found, err := session.NewDetector(client(t)).Detect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range found {
		if f.Managed {
			got = append(got, f.Name)
			if !strings.HasSuffix(f.Path, "/a|1|b") || f.StartedAt.IsZero() {
				t.Errorf("%q: path %q, started %v", f.Name, f.Path, f.StartedAt)
			}
		}
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("names = %q, want %q", got, want)
	}
}
