package handoff

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// The sections of a result, in the order of the form. Every one is needed.
const (
	SectionTask     = "Task"
	SectionSummary  = "Summary"
	SectionTests    = "Tests"
	SectionEvidence = "Evidence"
)

var resultSections = []string{SectionTask, SectionSummary, SectionTests, SectionEvidence}

const (
	// maxForm is the largest text of a result, in bytes. What it says is stored
	// next to the list of changed files.
	maxForm = 64 * 1024
	maxRuns = 200
	// formRoom is how many bytes the commands take in an empty form, and how many
	// the texts of the conditions, so that there is room to fill it in.
	formRoom = 16 * 1024
	// clockSkew is how far in the future the time of a run may be.
	clockSkew = 5 * time.Minute
)

// TestRun is a command to check the work, as the implementer reports it. This
// program neither runs it nor knows whether the report is true.
type TestRun struct {
	Command string    `json:"command"`
	Run     *ExitedAt `json:"run"` // nil if it was not run
	Note    string    `json:"note,omitempty"`
	// Older is set when it ended before the last change of a file, as far as the
	// times of the files tell.
	Older bool `json:"older_than_last_change,omitempty"`
}

// ExitedAt is how and when a command ended.
type ExitedAt struct {
	ExitCode int       `json:"exit_code"`
	Time     time.Time `json:"time"`
}

// Evidence is what shows that a done condition is met, as reported.
type Evidence struct {
	Condition string `json:"condition"` // its ID in the design
	Text      string `json:"text"`      // empty if there is none
	// Commands are the reported commands that the text names in backticks.
	Commands []string `json:"commands,omitempty"`
}

// resultForm is what the text of a result says.
type resultForm struct {
	Summary string    `json:"summary"`
	Tests   []TestRun `json:"reported_tests"`
	// NotReported are commands of the design that Tests does not name.
	NotReported []string `json:"not_reported,omitempty"`
	// Evidence has one entry for each condition, in the order of the design.
	Evidence []Evidence `json:"reported_evidence"`
}

// ResultForm returns the form for the result of a task. It names the task and the
// version of the design, and lists the commands and conditions of the design.
func (s *State) ResultForm(task string) (string, error) {
	id, err := s.TaskVersion(task)
	if err != nil {
		return "", err
	}
	v, err := s.DesignVersion(id)
	if err != nil {
		return "", fmt.Errorf("task %s: %w", task, err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, `# Result

<!-- Fill in all sections and keep their headings as they are. -->

## %s

- Task: %s
- Design version: %s

## %s

<!-- What was changed and why. -->

## %s

<!-- One command for each list item, with its exit code and the time it ended, or
     "not run". A note may follow after a comma. Write "None" if there is no command.
     - `+"`go test ./...`"+`: exit 0, 2026-01-31T10:00:00Z
     - `+"`go vet ./...`"+`: not run, the tool is missing -->

`, SectionTask, task, v.ID, SectionSummary, SectionTests)
	commands := designCommands(v.Commands)
	listed, room := 0, formRoom
	for _, c := range commands {
		line := fmt.Sprintf("- %s: not run\n", quoteCommand(c))
		if room -= len(line); room < 0 || listed == maxRuns {
			break
		}
		b.WriteString(line)
		listed++
	}
	switch {
	case len(commands) == 0:
		b.WriteString("-\n")
	case listed < len(commands):
		fmt.Fprintf(&b, "\n<!-- There is no room for %d more commands of the design. -->\n", len(commands)-listed)
	}
	fmt.Fprintf(&b, `
## %s

<!-- What shows that each condition is met: a command from above in backticks, or
     what was checked by hand and how. Leave it empty if there is nothing. -->
`, SectionEvidence)
	for _, c := range v.Conditions {
		// The text must not end the comment.
		text := strings.NewReplacer("<!--", "<! --", "-->", "-- >").Replace(shorten(c.Text, formRoom/len(v.Conditions)))
		fmt.Fprintf(&b, "\n<!-- %s -->\n- %s:\n", text, c.ID)
	}
	return b.String(), nil
}

// shorten returns the start of a text of more than n bytes.
func shorten(text string, n int) string {
	if len(text) <= n {
		return text
	}
	return strings.ToValidUTF8(text[:n], "") + " ..."
}

// designCommands returns the commands in that section of a design: the lines of its
// code blocks, then the list items that are one text in backticks. Everything else
// is a text for people.
func designCommands(section string) []string {
	lines, _ := scanLines(section)
	var out []string
	add := func(c string) {
		if c = strings.TrimSpace(c); !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	part := ""
	for _, l := range lines {
		text := strings.TrimSpace(l.text)
		if !l.code {
			if part != "" { // the block ends with a backslash
				add(part)
			}
			part = ""
			continue
		}
		if part == "" && (text == "" || strings.HasPrefix(text, "#")) {
			continue
		}
		if rest, ok := strings.CutSuffix(text, `\`); ok {
			part += strings.TrimSpace(rest) + " "
			continue
		}
		add(part + text)
		part = ""
	}
	if part != "" {
		add(part)
	}
	for _, it := range listItems(lines) {
		if c, rest, err := it.quoted(); err == nil && rest == "" {
			add(c)
		}
	}
	return out
}

// quoteCommand puts a command between more backticks than it has in a row.
func quoteCommand(command string) string {
	run := "`"
	for strings.Contains(command, run) {
		run += "`"
	}
	if len(run) > 1 {
		return run + " " + command + " " + run
	}
	return run + command + run
}

// quoted splits a list item into the text in backticks that it starts with and
// what follows.
func (i item) quoted() (text, rest string, err error) {
	after := strings.TrimLeft(i.first, "`")
	n := len(i.first) - len(after)
	if n == 0 {
		return "", "", errors.New("start the item with backticks")
	}
	end := closingRun(after, n)
	if end < 0 {
		return "", "", errors.New("the backtick is not closed")
	}
	if text = strings.TrimSpace(after[:end-n]); text == "" {
		return "", "", errors.New("there is nothing between the backticks")
	}
	rest = strings.Join(append([]string{after[end:]}, i.parts[1:]...), " ")
	return text, strings.Join(strings.Fields(rest), " "), nil
}

var (
	ranPattern       = regexp.MustCompile(`^: ?exit ([0-9]{1,3}), ([^ ,]+)(?:, (.+))?$`)
	notRunPattern    = regexp.MustCompile(`^: ?not run(?:, (.+))?$`)
	conditionPattern = regexp.MustCompile(`^(c[0-9]+):(?: (.+))?$`)
)

// readResult reads the text of a result for a task that was sent with version v.
// Everything that is missing or wrong is reported at once, as a *DesignError.
func readResult(body, task string, v DesignVersion, now time.Time) (resultForm, error) {
	if len(body) > maxForm {
		return resultForm{}, fmt.Errorf("%w: the result is larger than %d bytes", ErrTooLarge, maxForm)
	}
	if !utf8.ValidString(body) {
		return resultForm{}, fmt.Errorf("%w: the result is not UTF-8", ErrInvalid)
	}
	var f resultForm
	_, sections, at, problems := splitSections(body, resultSections)
	for _, name := range resultSections {
		if p, ok := emptySection(name, sections, at); ok {
			problems = append(problems, p)
			continue
		}
		add := func(line int, reason string) { problems = append(problems, Problem{line, name, reason}) }
		items := listItems(sections[name])
		switch name {
		case SectionTask:
			for _, want := range [][2]string{{"Task", task}, {"Design version", v.ID}} {
				if !slices.ContainsFunc(items, func(i item) bool { return i.text == want[0]+": "+want[1] }) {
					add(at[name], fmt.Sprintf("this result needs the list item %q", want[0]+": "+want[1]))
				}
			}
		case SectionSummary:
			f.Summary = sectionText(sections[name])
		case SectionTests:
			f.readTests(at[name], items, sectionText(sections[name]), now, add)
		case SectionEvidence:
			f.readEvidence(items, v.Conditions, add)
		}
	}
	if len(problems) > 0 {
		return resultForm{}, &DesignError{problems, "result"}
	}
	for _, c := range designCommands(v.Commands) {
		if !slices.ContainsFunc(f.Tests, func(t TestRun) bool { return t.Command == c }) {
			f.NotReported = append(f.NotReported, c)
		}
	}
	return f, nil
}

func (f *resultForm) readTests(at int, items []item, text string, now time.Time, add func(int, string)) {
	f.Tests = []TestRun{}
	if len(items) == 0 && !strings.EqualFold(strings.TrimRight(text, "."), "none") {
		add(at, `write each command as a list item, or "None"`)
	}
	if len(items) > maxRuns {
		add(at, fmt.Sprintf("more than %d commands", maxRuns))
		return
	}
	for _, it := range items {
		command, rest, err := it.quoted()
		if err != nil {
			add(it.line, err.Error())
			continue
		}
		if slices.ContainsFunc(f.Tests, func(t TestRun) bool { return t.Command == command }) {
			add(it.line, "the same command is there twice: report its last run")
			continue
		}
		if m := notRunPattern.FindStringSubmatch(rest); m != nil {
			f.Tests = append(f.Tests, TestRun{Command: command, Note: m[1]})
			continue
		}
		m := ranPattern.FindStringSubmatch(rest)
		if m == nil {
			add(it.line, `after the command, write ": exit <code>, <time>" or ": not run"`)
			continue
		}
		code, _ := strconv.Atoi(m[1]) // three digits
		when, err := time.Parse(time.RFC3339, m[2])
		switch {
		case code > 255:
			add(it.line, "an exit code is at most 255")
		case err != nil:
			add(it.line, "write the time as in 2026-01-31T10:00:00Z")
		case when.After(now.Add(clockSkew)):
			add(it.line, "the time is in the future")
		default:
			f.Tests = append(f.Tests, TestRun{Command: command, Run: &ExitedAt{code, when}, Note: m[3]})
		}
	}
}

func (f *resultForm) readEvidence(items []item, conditions []Condition, add func(int, string)) {
	given := map[string]string{}
	for _, it := range items {
		m := conditionPattern.FindStringSubmatch(it.text)
		if m == nil {
			add(it.line, `start the item with the ID of a condition, as in "c1:"`)
			continue
		}
		if !slices.ContainsFunc(conditions, func(c Condition) bool { return c.ID == m[1] }) {
			add(it.line, "the design has no condition "+m[1])
			continue
		}
		if _, ok := given[m[1]]; ok {
			add(it.line, "condition "+m[1]+" is there twice")
			continue
		}
		if strings.EqualFold(strings.TrimRight(m[2], "."), "none") {
			m[2] = ""
		}
		given[m[1]] = m[2]
	}
	f.Evidence = []Evidence{}
	for _, c := range conditions {
		e := Evidence{Condition: c.ID, Text: given[c.ID]}
		for _, t := range f.Tests {
			// The text has its white space collapsed.
			if strings.Contains(e.Text, quoteCommand(strings.Join(strings.Fields(t.Command), " "))) {
				e.Commands = append(e.Commands, t.Command)
			}
		}
		f.Evidence = append(f.Evidence, e)
	}
}
