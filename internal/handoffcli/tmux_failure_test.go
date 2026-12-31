package handoffcli

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Every tmux call of a command fails once, as when a busy server refuses the
// connection. The command then ends as if nothing had failed, or says that tmux did not
// answer. It never takes a living session for ended and never advises a change.
func TestEveryTmuxCallFailsOnce(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	going, cancelled := s.started(designText), s.started(other("C"))
	must[recoverReply](t, "task", "cancel", cancelled)
	s.session("loose", "claude", repo)
	s.tmux("set-option", "-t", "=loose:", "@cd_instance", "0123456789abcdef") // its $N is in no record

	real, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	count, fail := filepath.Join(dir, "count"), filepath.Join(dir, "fail")
	shadow(t, "tmux", `if [ -e '`+fail+`' ]; then
	n=$(($(cat '`+count+`') + 1)); echo $n >'`+count+`'
	if [ $n = $(cat '`+fail+`') ]; then echo "no server running on x" >&2; exit 1; fi
fi
exec '`+real+`' "$@"
`)
	for _, tc := range []struct {
		session, stdin string
		args           []string
	}{
		{"", "", []string{"sessions"}},
		{"impl", "", []string{"whoami"}},
		{"loose", "", []string{"inbox", "list"}},
		{"impl", "", []string{"inbox", "list"}},
		{"impl", "a\nb", []string{"task", "progress", going}},
		{"design", "", []string{"task", "show", cancelled}},
		{"", "", []string{"task", "show", cancelled}},
		{"", "", []string{"task", "cancel", cancelled, "--without-implementer"}},
		{"", "", []string{"task", "cancel", cancelled, "--implementer-ended"}},
		{"", "", []string{"task", "assign", going, "designer", l.ID}},
		{"", "", []string{"link", "status"}},
		{"impl", "", []string{"link", "status", l.ID}},
		{"", "", []string{"link", "create", "design", "impl"}},
		{"", "", []string{"link", "confirm", l.ID}},
	} {
		s.as(tc.session, func() {
			run := func(n int) (code, calls int, text string) {
				for file, value := range map[string]int{count: 0, fail: n} {
					if err := os.WriteFile(file, []byte(fmt.Sprint(value)), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				var out, errOut bytes.Buffer
				code = Run(tc.args, strings.NewReader(tc.stdin), &out, &errOut)
				data, err := os.ReadFile(count)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(fail); err != nil {
					t.Fatal(err)
				}
				if _, err := fmt.Sscan(string(data), &calls); err != nil {
					t.Fatal(err)
				}
				return code, calls, out.String() + errOut.String()
			}
			want, calls, _ := run(0)
			if calls == 0 {
				t.Errorf("%v asks tmux nothing", tc.args)
			}
			for n := 1; n <= calls; n++ {
				code, _, text := run(n)
				said := strings.Contains(text, "does not answer") || strings.Contains(text, "no tmux server answered") || strings.Contains(text, "No tmux server answered")
				if code != want && (!said || code == 0) {
					t.Errorf("%q %v, call %d: exit %d, not %d: %s", tc.session, tc.args, n, code, want, text)
				}
				for _, bad := range []string{"(gone)", "set-option", "take it away", "say so", "handoff link", "confirms it", "has ended,", "has ended:", "has ended.", "No sessions to link.", "there is no session"} {
					if strings.Contains(text, bad) {
						t.Errorf("%q %v, call %d says %q: %s", tc.session, tc.args, n, bad, text)
					}
				}
			}
		})
	}
	showsImplementer(t, cancelled, sessionRunning)
}
