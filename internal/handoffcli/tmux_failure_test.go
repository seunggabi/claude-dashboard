package handoffcli

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
	designs := 0
	accepted := func() string {
		designs++
		return s.started(strings.Replace(checkedDesign, "- B", fmt.Sprint("- B", designs), 1))
	}
	submitted := func() string { return s.submitted(accepted()).ID }

	dir := t.TempDir()
	count, fail, says := filepath.Join(dir, "count"), filepath.Join(dir, "fail"), filepath.Join(dir, "says")
	shadow(t, "tmux", `if [ -e '`+fail+`' ]; then
	n=$(($(cat '`+count+`') + 1)); echo $n >'`+count+`'
	if [ $n = $(cat '`+fail+`') ]; then cat '`+says+`' >&2; exit 1; fi
fi
exec '`+real+`' "$@"
`)
	// The commands that ask tmux nothing, such as "task compare", are not here.
	for _, tc := range []struct {
		session, stdin string
		args           []string
		fresh          func() string // makes what the command changes, named by its last argument
	}{
		{"", "", []string{"sessions"}, nil},
		{"impl", "", []string{"whoami"}, nil},
		{"", "", []string{"next"}, nil},
		{"design", "", []string{"next"}, nil},
		{"loose", "", []string{"inbox", "list"}, nil},
		{"impl", "", []string{"inbox", "list"}, nil},
		{"impl", "a\nb", []string{"task", "progress", going}, nil},
		{"design", "", []string{"task", "show", cancelled}, nil},
		{"", "", []string{"task", "show", cancelled}, nil},
		{"", "", []string{"task", "cancel", cancelled, "--without-implementer"}, nil},
		{"", "", []string{"task", "cancel", cancelled, "--implementer-ended"}, nil},
		{"", "", []string{"task", "assign", going, "designer", l.ID}, nil},
		{"", "", []string{"link", "status"}, nil},
		{"impl", "", []string{"link", "status", l.ID}, nil},
		{"", "", []string{"link", "create", "design", "impl"}, nil},
		{"", "", []string{"link", "confirm", l.ID}, nil},
		{"design", "", []string{"task", "reviews"}, nil},
		{session: "impl", args: []string{"task", "submit"}, fresh: accepted},
		{session: "design", stdin: "- `.`: more", args: []string{"task", "revise"}, fresh: submitted},
		{session: "design", args: []string{"task", "approve"}, fresh: submitted},
	} {
		failures := []string{"no server running on x"}
		if slices.Contains(tc.args, "cancel") { // which goes by whether there is a socket
			failures = append(failures, "error connecting to x (No such file or directory)")
		}
		for _, failure := range failures {
			id := "" // a command that failed has not used it up
			run := func(n int) (code, calls int, text string) {
				args, stdin := tc.args, tc.stdin
				if tc.fresh != nil {
					if id == "" {
						id = tc.fresh()
					}
					if args = append(slices.Clone(args), id); args[1] == "submit" {
						stdin = form(t, id)
					}
				}
				var out, errOut bytes.Buffer
				s.as(tc.session, func() {
					for file, text := range map[string]string{says: failure, count: "0", fail: fmt.Sprint(n)} {
						if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
							t.Fatal(err)
						}
					}
					code = Run(args, strings.NewReader(stdin), &out, &errOut)
					if err := os.Remove(fail); err != nil {
						t.Fatal(err)
					}
				})
				if code == 0 {
					id = ""
				}
				data, err := os.ReadFile(count)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := fmt.Sscan(string(data), &calls); err != nil {
					t.Fatal(err)
				}
				return code, calls, out.String() + errOut.String()
			}
			want, calls, _ := run(0)
			if calls == 0 || tc.fresh != nil && want != 0 {
				t.Errorf("%v: exit %d after %d calls of tmux", tc.args, want, calls)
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
		}
	}
	showsImplementer(t, cancelled, sessionRunning)
}
