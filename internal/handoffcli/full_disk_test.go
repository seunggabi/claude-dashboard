package handoffcli

import (
	"bytes"
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// fullDisk runs f while no file can grow beyond one byte, so that every write
// fails after its first byte as it does on a full disk.
func fullDisk(t *testing.T, f func()) {
	t.Helper()
	signal.Ignore(syscall.SIGXFSZ) // the write then returns an error
	defer signal.Reset(syscall.SIGXFSZ)
	var old syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &old); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: 1, Max: old.Max}); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &old); err != nil {
			t.Fatal(err)
		}
	}()
	f()
}

// readOnly are the commands that store nothing. TestHostileTextInEveryCommand checks
// that they do not.
var readOnly = []string{"guide", "next", "sessions", "whoami", "design template", "design show", "design diff", "design preview", "design wait",
	"task wait", "task list", "task show", "task history", "task template", "task compare", "task reviews", "inbox list", "inbox show", "inbox wait", "thread", "prune preview", "link status"}

// commandName is the entry of the table that args call.
func commandName(args []string) string {
	if _, ok := commands[args[0]]; ok {
		return args[0]
	}
	return args[0] + " " + args[1]
}

// Every command that stores something fails on a full disk, names its step and
// task but no text, leaves the mailbox as it was, and works when it is repeated.
func TestEveryCommandOnAFullDisk(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	mailbox := filepath.Join(os.Getenv("HOME"), ".agent9s", "handoff")
	const secret = "secret step\nsecret rest"
	design := func(name string) string { return strings.Replace(checkedDesign, "- B", "- secret "+name, 1) }
	tried := map[string]bool{}
	step := func(session, stdin string, args ...string) {
		t.Helper()
		tried[commandName(args)] = true
		s.as(session, func() {
			t.Helper()
			before := tree(t, mailbox)
			named := strings.Join(args[:min(2, len(args))], " ")
			if len(args) > 2 && args[0] == "task" {
				named += " " + args[2]
			}
			fullDisk(t, func() {
				code, r := say(t, stdin, args...)
				if code != exitStorage || r.OK || r.Error == nil || !strings.Contains(r.Error.Message, syscall.EFBIG.Error()) ||
					!strings.HasPrefix(r.Error.Message, named) || strings.Contains(r.Error.Message, "secret") {
					t.Errorf("%v: exit %d, %+v", args, code, r.Error)
				}
				var out, errOut bytes.Buffer
				if code := Run(args, strings.NewReader(stdin), &out, &errOut); code != exitStorage || out.Len() != 0 || strings.Contains(errOut.String(), "secret") {
					t.Errorf("%v: exit %d, %q, %q", args, code, out.String(), errOut.String())
				}
			})
			if !maps.Equal(tree(t, mailbox), before) {
				t.Errorf("%v changed the mailbox", args)
			}
			mustSay(t, stdin, args...)
			if maps.Equal(tree(t, mailbox), before) {
				t.Errorf("%v stored nothing when it was repeated", args)
			}
		})
	}
	last := func() string {
		st, err := projectStore(t).State()
		if err != nil {
			t.Fatal(err)
		}
		return st.Records[len(st.Records)-1].ID
	}

	step("", "", "disable")
	step("", "", "enable")
	step("", "", "link", "create", "design", "impl")
	l := must[statusReply](t, "link", "status").Links[0].ID
	step("", design("one"), "design", "save")
	version := last()
	step("", "", "design", "approve", version)
	step("design", "", "design", "send", version, "impl")
	task := last()
	step("impl", "", "task", "accept", task)
	step("impl", secret, "task", "progress", task)
	step("impl", secret, "task", "ask", task)
	step("design", secret, "task", "answer", last())
	step("impl", secret, "task", "block", task)
	step("impl", secret, "task", "resolve", task)
	step("impl", form(t, task), "task", "submit", task)
	step("design", "- `.`: secret", "task", "revise", last())
	step("impl", secret, "task", "progress", task)
	step("design", "", "task", "interrupt", task)
	step("", "", "task", "assign", task, "implementer", l)
	step("impl", "", "task", "accept", task)
	step("design", "", "task", "cancel", task)
	step("impl", secret, "task", "stop", task)
	approved := s.started(design("three"))
	step("design", "", "task", "approve", s.submitted(approved).ID)
	rejected := s.newTask(design("two")).ID
	step("impl", secret, "task", "reject", rejected)
	step("design", "", "inbox", "ack", last())
	step("", "", "link", "pause", l)
	step("", "", "link", "resume", l)
	step("", "", "prune", "run", must[previewReply](t, "prune", "preview", "--older", "0d").Plan)
	s.tmux("kill-server")
	s.session("design", "codex", repo)
	s.session("impl", "claude", repo)
	step("", "", "link", "confirm", l)
	step("", "", "link", "close", l)

	tried["design review"] = true // it asks on a terminal: see TestDesignReview
	for name := range commands {
		if tried[name] == slices.Contains(readOnly, name) {
			t.Errorf("%s: tried on a full disk: %v, writes nothing: %v", name, tried[name], !tried[name])
		}
	}

	// The texts are in the records and nowhere else.
	err := filepath.WalkDir(os.Getenv("HOME"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() || filepath.Base(filepath.Dir(path)) == "log" {
			return err
		}
		data, err := os.ReadFile(path)
		if bytes.Contains(data, []byte("secret")) {
			t.Errorf("%s holds text of a record", path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

type fullWriter struct{}

func (fullWriter) Write([]byte) (int, error) { return 0, syscall.ENOSPC }

func TestUnwrittenOutputIsAFailure(t *testing.T) {
	for _, args := range [][]string{{"help"}, {"help", "--json"}} {
		var errOut bytes.Buffer
		if code := Run(args, nil, fullWriter{}, &errOut); code != exitFailure || !strings.Contains(errOut.String(), syscall.ENOSPC.Error()) {
			t.Errorf("%v: exit %d, %q", args, code, errOut.String())
		}
	}
}

func TestOnlyAFailureNamesItsStep(t *testing.T) {
	const id = "abcdefghijklmnop"
	for want, err := range map[string]error{
		"task show " + id + ": boom": errors.New("boom"),
		"bad":                        Invalid("bad"),
	} {
		if got := located(err, []string{"task", "show"}, []string{id, "text"}).Error(); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	if got := located(errors.New("boom"), []string{"task", "show"}, []string{"text"}).Error(); got != "task show: boom" {
		t.Errorf("got %q", got)
	}
}
