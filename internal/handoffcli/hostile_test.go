package handoffcli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/seunggabi/agent9s/internal/handoff"
)

// Text that changes a terminal or its clipboard when it is printed raw, and runs
// commands or presses keys when it reaches a shell or tmux.
const hostile = "\x1b[2J\x1b]52;c;RVZJTA==\x07\x1b]0;x\x1b\\\u009b31m\u202e\r $(touch EVIL) `touch EVIL` '; touch EVIL; tmux send-keys EVIL Enter #(touch EVIL)"

// Every command is given or shows such text, in text and in JSON.
func TestHostileTextInEveryCommand(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	real, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	calls := filepath.Join(t.TempDir(), "calls")
	shadow(t, "tmux", "echo \"$*\" >>'"+calls+"'\nexec '"+real+"' \"$@\"\n")
	shadow(t, "git", "echo \"git $*\" >>'"+calls+"'\nexec '"+git+"' \"$@\"\n")
	screens := func() string {
		return s.tmux("capture-pane", "-p", "-t", "=design:") + s.tmux("capture-pane", "-p", "-t", "=impl:") + s.tmux("list-buffers")
	}
	before := screens()

	used := map[string]bool{}
	shown := map[string]bool{} // commands that printed the text
	// try runs a command twice, for a person and with --json. A second question is
	// asked that way; other second runs are refused.
	try := func(session, stdin string, args ...string) (first int, errText string) {
		t.Helper()
		name := commandName(args)
		before := ""
		if slices.Contains(readOnly, name) {
			before = newest(t)
		}
		s.as(session, func() {
			t.Helper()
			for _, extra := range [][]string{nil, {"--json"}} {
				var out, errOut bytes.Buffer
				code := Run(append(slices.Clone(args), extra...), strings.NewReader(stdin), &out, &errOut)
				if extra == nil {
					first, errText = code, errOut.String()
				}
				used[name] = used[name] || code == 0
				for _, r := range out.String() + errOut.String() {
					if isHidden(r) && r != '\n' {
						t.Fatalf("%v %v printed a raw %U", args, extra, r)
					}
				}
				if code == 0 && strings.Contains(out.String(), "EVIL") {
					shown[name] = true
				}
				if strings.Contains(errOut.String(), "EVIL") && stdin != "" {
					t.Errorf("%v: the error quotes the text: %s", args, errOut.String())
				}
			}
		})
		if before != "" && newest(t) != before {
			t.Errorf("%v wrote a record", args)
		}
		return first, errText
	}
	do := func(session, stdin string, args ...string) {
		t.Helper()
		if code, text := try(session, stdin, args...); code != 0 {
			t.Fatalf("%v: exit %d, %s", args, code, text)
		}
	}
	last := func() handoff.Record {
		st, err := projectStore(t).State()
		if err != nil {
			t.Fatal(err)
		}
		return st.Records[len(st.Records)-1]
	}
	design := func(name string) string {
		return strings.NewReplacer("# 제목", "# "+hostile, "- B", "- "+name+hostile, "go test", hostile, "`a.go`", "`a.go` - "+hostile).Replace(designText)
	}
	const two = hostile + "\n" + hostile

	l := must[linkReply](t, "link", "create", "design", "impl").Link
	if err := os.WriteFile(filepath.Join(repo, "note.md"), []byte(hostile), 0o600); err != nil {
		t.Fatal(err)
	}
	v := mustSave(t, design("one"), "--attach", "note.md")
	do("", design("two"), "design", "save", v.ID)
	next := mustSave(t, design("three"), last().ID, "--key", "k")
	do("", "", "design", "template")
	do("", "", "design", "show")
	do("", "", "design", "show", v.ID)
	do("", "", "design", "diff", v.ID, next.ID)
	do("", "", "design", "preview", next.ID, "impl")
	onTerminal = func(invocation) bool { return true }
	t.Cleanup(func() { onTerminal = hasTerminal })
	do("", "n\n", "design", "review")
	do("", "", "next")
	do("", "", "design", "approve", next.ID)
	do("design", "", "design", "wait", next.ID, "--timeout", "0s")
	do("design", "", "design", "send", next.ID, "impl")
	st, err := projectStore(t).State()
	if err != nil {
		t.Fatal(err)
	}
	task := st.Tasks()[0].ID

	look := func(sessions ...string) {
		t.Helper()
		for _, session := range sessions {
			do(session, "", "task", "show", task)
			do(session, "", "task", "list")
			do(session, "", "next")
			do(session, "", "task", "history", task)
			do(session, "", "thread", task)
			do(session, "", "inbox", "list")
			try(session, "", "inbox", "show", last().ID)
			do(session, "", "link", "status")
			try(session, "", "inbox", "wait", "--timeout", "0s")
			try(session, "", "task", "wait", "--timeout", "0s")
		}
	}
	do("impl", "", "task", "accept", task)
	do("impl", two, "task", "progress", task)
	look("design")
	do("impl", two, "task", "ask", task)
	look("design")
	open := must[showReply](t, "task", "show", task).Task
	for _, question := range open.Questions {
		do("design", hostile, "task", "answer", question.ID)
	}
	do("impl", "", "task", "wait", task, "--timeout", "0s")
	do("impl", two, "task", "block", task)
	look("design")
	do("impl", hostile, "task", "resolve", task)
	message(t, l.ID, handoff.RoleDesigner, "", hostile)
	do("impl", "", "inbox", "wait", "--timeout", "0s")
	do("impl", "", "inbox", "ack", last().ID)
	look("impl")
	results := func() string {
		t.Helper()
		do("impl", "", "task", "template", task)
		text := must[struct{ Template string }](t, "task", "template", task).Template
		text = strings.Replace(text, "## Tests\n", hostile+"\n\n## Tests\n\n- `x"+hostile[:12]+"EVIL`: exit 1, 2026-01-02T03:04:05Z, "+hostile+"\n", 1)
		text = strings.Replace(text, "- c1:", "- c1: "+hostile, 1)
		do("impl", text, "task", "submit", task)
		do("design", "", "task", "reviews")
		look("", "design")
		all := must[struct{ Results []handoff.Result }](t, "task", "show", task).Results
		return all[len(all)-1].ID
	}
	first := results()
	if code, _ := try("design", "- `EVIL\x1b[2J`: "+hostile, "task", "revise", first); code != exitInvalid {
		t.Errorf("a path with a control character: exit %d", code)
	}
	do("design", "- `EVIL\u202e`: "+hostile, "task", "revise", first)
	do("impl", "", "task", "wait", task)
	look("design")
	if err := os.WriteFile(filepath.Join(repo, "EVIL\x1b[2J\u202e"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	do("", "", "task", "compare", results())
	do("design", "- `.`: "+hostile, "task", "revise", last().ID)
	do("", "", "task", "interrupt", task)
	do("", "", "task", "assign", task, "implementer", l.ID)
	do("impl", "", "task", "accept", task)
	do("", "", "task", "cancel", task)
	do("impl", hostile, "task", "stop", task)
	task = s.started(design("five"))
	do("design", "", "task", "approve", results())
	refused := s.newTask(design("four")).ID
	do("impl", "", "task", "wait", "--timeout", "0s")
	do("impl", hostile, "task", "reject", refused)
	task = refused
	look("", "design", "impl")
	do("", "", "prune", "preview", "--older", "0d")
	do("", "", "prune", "run", must[previewReply](t, "prune", "preview", "--older", "0d").Plan)
	for _, verb := range []string{"pause", "resume", "confirm", "close"} {
		do("", "", "link", verb, l.ID)
	}
	for _, args := range [][]string{{"sessions"}, {"whoami"}, {"guide", "designer"}, {"disable"}, {"enable"}} {
		do("", "", args...)
	}
	// The same text in the place of an argument.
	for name := range commands {
		if name != "enable" && name != "disable" {
			try("", "", append(strings.Fields(name), hostile, hostile)...)
		}
	}
	do("", "", "link", "create", "design", "impl")

	for name := range commands {
		if !used[name] {
			t.Errorf("%s was not tried", name)
		}
	}
	// These show no text of a record. Every other command has to have shown some, or
	// this proves nothing about it.
	quiet := []string{
		"enable", "disable", "whoami", "sessions", "guide", "inbox ack", "inbox list", "inbox wait", "design template", "design send",
		"task reviews", "task revise", "task answer", "task ask", "task assign", "task block", "task history",
		"task interrupt", "task list", "task progress", "task reject", "task resolve", "prune preview",
		"prune run", "link create", "link status", "link confirm", "link pause", "link resume", "link close",
	}
	for name := range commands {
		if shown[name] == slices.Contains(quiet, name) {
			t.Errorf("%s showed the text: %v", name, shown[name])
		}
	}

	if after := screens(); after != before {
		t.Errorf("a screen or the paste buffer changed:\n%q\n%q", before, after)
	}
	log, err := os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	verbs := []string{"list-sessions", "list-panes", "display-message", "show-options", "set-option"}
	seen := 0
	for _, line := range strings.Split(strings.TrimSpace(string(log)), "\n") {
		if strings.HasPrefix(line, "-u -f /dev/null ") { // by this test
			continue
		}
		seen++
		if !strings.HasPrefix(line, "git ") && !slices.ContainsFunc(strings.Fields(line), func(w string) bool { return slices.Contains(verbs, w) }) {
			t.Errorf("tmux was asked for something else: %q", line)
		}
		if strings.Contains(line, "send-keys") || strings.Contains(line, "-buffer") || strings.Contains(line, "run-shell") {
			t.Errorf("got %q", line)
		}
	}
	if seen == 0 {
		t.Error("no call was seen")
	}
	for _, dir := range []string{repo, os.Getenv("HOME")} {
		if _, err := os.Stat(filepath.Join(dir, "EVIL")); err == nil {
			t.Errorf("a command from a text was run in %s", dir)
		}
	}
}
