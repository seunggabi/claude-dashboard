package handoff

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestResultForm(t *testing.T) {
	s, dir := designStore(t)
	body := designBody("g", []string{"a"}, []string{"ends --> a comment", "B"})
	body = strings.Replace(body, "go test ./...\n```", "# all\ngo test ./...\n\ngo vet \\\n  ./...\necho `date`\n```\n\n- `make lint`\n- by hand: `x`", 1)
	v := mustSave(t, s, DesignInput{From: designer, Dir: dir, Body: body})
	if _, err := s.ApproveDesign(v.ID, user, false); err != nil {
		t.Fatal(err)
	}
	l := mustLink(t, s)
	task, _, err := s.SendDesign(v.ID, l.ID, l.Server, l.Designer, l.Implementer)
	if err != nil {
		t.Fatal(err)
	}
	form, err := mustState(t, s).ResultForm(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = readResult(form, task.ID, v, time.Now())
	if p := problemsOf(t, err); len(p) != 1 || p[0].Section != SectionSummary || p[0].Reason != "empty" || !strings.Contains(err.Error(), "the result is not complete") {
		t.Fatalf("the empty form: %v", err)
	}
	form = strings.Replace(form, "## Tests", "Done.\n\n## Tests", 1)
	got, err := readResult(form, task.ID, v, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	want := resultForm{Summary: "Done.", Tests: []TestRun{{Command: "go test ./..."}, {Command: "go vet ./..."}, {Command: "echo `date`"}, {Command: "make lint"}},
		Evidence: []Evidence{{Condition: "c1"}, {Condition: "c2"}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}

	if _, err := mustState(t, s).ResultForm(v.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("not a task: %v", err)
	}
}

// A form that was only filled in briefly fits, whatever the size of the design.
func TestFormOfALargeDesign(t *testing.T) {
	s, dir := designStore(t)
	var conditions, commands []string
	for i := range maxConditions {
		conditions = append(conditions, fmt.Sprintf("%d %s", i, strings.Repeat("한", 300)))
		commands = append(commands, fmt.Sprintf("run %d %s", i, strings.Repeat("x", 100)))
	}
	body := strings.Replace(designBody("g", []string{"a"}, conditions), "go test ./...", strings.Join(commands, "\n")+"\nlast \\", 1)
	v := mustSave(t, s, DesignInput{From: designer, Dir: dir, Body: body})
	if _, err := s.ApproveDesign(v.ID, user, false); err != nil {
		t.Fatal(err)
	}
	l := mustLink(t, s)
	task, _, err := s.SendDesign(v.ID, l.ID, l.Server, l.Designer, l.Implementer)
	if err != nil {
		t.Fatal(err)
	}
	f, err := readResult(filledForm(t, s, task.ID), task.ID, v, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Evidence) != maxConditions || len(f.Tests) < 100 || len(f.Tests)+len(f.NotReported) != maxConditions+1 || f.NotReported[len(f.NotReported)-1] != "last" {
		t.Errorf("%d conditions, %d commands, %d not reported", len(f.Evidence), len(f.Tests), len(f.NotReported))
	}
}

func resultText(task, version, tests, evidence string) string {
	return "## Task\n- Task: " + task + "\n- Design version: " + version + "\n## Summary\nx\n## Tests\n" + tests + "\n## Evidence\n" + evidence + "\n"
}

func TestReadResult(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	v := DesignVersion{ID: "v", Commands: "```\ngo test\ngo vet\nmake\n```", Conditions: []Condition{{"c1", "A"}, {"c2", "B"}, {"c10", "C"}, {"c11", "D"}}}
	f, err := readResult(resultText("t", "v", "- `go test`: exit 0, 2026-05-01T20:00:00+09:00\n- `go vet`: exit 2, 2026-05-01T11:00:00Z, one\n  finding\n- ``a ` b``: not run, no time",
		"- c1: `go test` and\n  `go vet`\n- c10: opened by hand\n- c11: None."), "t", v, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Tests) != 3 || f.Tests[0].Run == nil || f.Tests[0].Run.ExitCode != 0 || !f.Tests[0].Run.Time.Equal(now.Add(-time.Hour)) ||
		f.Tests[1].Run.ExitCode != 2 || f.Tests[1].Note != "one finding" || f.Tests[2].Command != "a ` b" || f.Tests[2].Run != nil || f.Tests[2].Note != "no time" {
		t.Errorf("tests: %+v", f.Tests)
	}
	if !slices.Equal(f.NotReported, []string{"make"}) {
		t.Errorf("not reported: %q", f.NotReported)
	}
	want := []Evidence{{"c1", "`go test` and `go vet`", []string{"go test", "go vet"}}, {"c2", "", nil}, {"c10", "opened by hand", nil}, {"c11", "", nil}}
	if !reflect.DeepEqual(f.Evidence, want) {
		t.Errorf("evidence: %+v", f.Evidence)
	}

	for _, tc := range []struct{ task, version, tests, evidence, want string }{
		{"other", "v", "None", "- c1:", `"Task: t"`},
		{"t", "v1", "None", "- c1:", `"Design version: v"`},
		{"t", "v", "secret", "- c1:", "write each command as a list item"},
		{"t", "v", "- secret: not run", "- c1:", "backticks"},
		{"t", "v", "- `secret: not run", "- c1:", "not closed"},
		{"t", "v", "- ` `: not run", "- c1:", "nothing between"},
		{"t", "v", "- `secret`", "- c1:", "exit <code>"},
		{"t", "v", "- `secret`: passed", "- c1:", "exit <code>"},
		{"t", "v", "- `secret`: exit 0", "- c1:", "exit <code>"},
		{"t", "v", "- `secret`: exit 256, 2026-05-01T11:00:00Z", "- c1:", "at most 255"},
		{"t", "v", "- `secret`: exit 0, yesterday", "- c1:", "write the time"},
		{"t", "v", "- `secret`: exit 0, 2026-05-01T12:06:00Z", "- c1:", "in the future"},
		{"t", "v", "- `secret`: not run\n- `secret`: not run", "- c1:", "twice"},
		{"t", "v", strings.Repeat("- `secret`: not run\n", maxRuns+1), "- c1:", "more than 200"},
		{"t", "v", "None", "- secret", "ID of a condition"},
		{"t", "v", "None", "- c3: secret", "no condition c3"},
		{"t", "v", "None", "- c1: secret\n- c1: secret", "c1 is there twice"},
	} {
		_, err := readResult(resultText(tc.task, tc.version, tc.tests, tc.evidence), "t", v, now)
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "secret") {
			t.Errorf("%q, %q: %v; want %q", tc.tests, tc.evidence, err, tc.want)
		}
	}
	for _, body := range []string{"\xff", strings.Repeat("x", maxForm+1)} {
		if _, err := readResult(body, "t", v, now); !errors.Is(err, ErrInvalid) {
			t.Errorf("%d bytes: %v", len(body), err)
		}
	}
}
