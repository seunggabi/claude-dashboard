package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/seunggabi/claude-dashboard/internal/handoff"
	"github.com/seunggabi/claude-dashboard/internal/styles"
)

// ReviewDocName is the Name of a ReviewDoc.
const ReviewDocName = "review"

// Comparison is what a look at the checkout of a result found.
type Comparison struct {
	handoff.CheckoutDiff
	Err      error    // why there is none
	Later    []string // the commits that the result does not have, the newest first
	More     bool     // there are more than these
	LaterErr error    // why they are not known
}

// HasResult reports whether a result was submitted for the task.
func (i HandoffItem) HasResult() bool { return i.result }

// ReviewPrint changes when the log has something new for a ReviewDoc.
func (i HandoffItem) ReviewPrint() string {
	last, approvals := uint64(0), 0
	for _, r := range i.log.Records {
		if r.Task == i.Task {
			last = r.Seq
		}
		if r.Kind == handoff.KindApproval {
			approvals++
		}
	}
	return fmt.Sprint(i.Task, last, approvals, len(i.log.Damaged))
}

// last returns the last result that can be read.
func (i HandoffItem) last() (handoff.Result, bool) {
	results := i.log.Results(i.Task)
	if len(results) == 0 {
		return handoff.Result{}, false
	}
	return results[len(results)-1], true
}

func (i HandoffItem) waits() bool { return i.State == handoff.StateSubmitted && !i.Damaged }

// Compare looks at the checkout of the last result as an approval does. It returns
// nil when no result waits for one. It may take long. The commits are left to the
// caller, for which it returns the checkout, or "" without git.
func (i HandoffItem) Compare(ctx context.Context) (c *Comparison, checkout string) {
	r, ok := i.last()
	if !ok || !i.waits() || i.store == nil {
		return nil, ""
	}
	c = &Comparison{}
	c.CheckoutDiff, c.Err = i.store.CompareCheckout(ctx, r.ID)
	var start handoff.Start
	record, found := i.log.Record(r.Start)
	if r.Git != nil && found && json.Unmarshal(record.Data, &start) == nil {
		checkout = start.Checkout
	}
	return c, checkout
}

// ReviewLoading stands for a ReviewDoc that is not there yet.
func (i HandoffItem) ReviewLoading() Doc {
	d := Doc{Name: ReviewDocName, Title: "Result: " + i.Title}
	d.add(answerBlock, "Reading the result...", styles.Muted, false)
	return d
}

// answerBlock is what a ReviewDoc says about an answer, with the commands.
const answerBlock = "answer"

// Ended is a ReviewDoc whose task is no longer there to look at: what was read stays,
// but there is nothing to answer.
func (d Doc) Ended() Doc {
	note := Doc{}
	note.add("", "This is no longer up to date: the link of the task was closed, or the session has ended.", styles.Waiting, false)
	d.lines = append(note.lines, slices.DeleteFunc(slices.Clone(d.lines), func(l docLine) bool { return l.block == answerBlock })...)
	return d
}

// review collects the text and, for the top, what needs a look first.
type review struct {
	Doc
	warnings []string
}

func (d *review) warn(format string, args ...any) {
	d.warnings = append(d.warnings, fmt.Sprintf(format, args...))
}

func (d *review) line(block, format string, args ...any) {
	d.hang(block, fmt.Sprintf(format, args...), lipgloss.NewStyle())
}

// alert is a line that stands out.
func (d *review) alert(block, format string, args ...any) {
	d.hang(block, fmt.Sprintf(format, args...), styles.Waiting)
}

// hang adds lines whose further rows start below the text, not below the mark or
// the spaces in front of it.
func (d *review) hang(block, text string, style lipgloss.Style) {
	from := len(d.lines)
	d.add(block, text, style, false)
	for n := from; n < len(d.lines); n++ {
		l := &d.lines[n]
		l.hang = len(l.text) - len(strings.TrimLeft(strings.TrimPrefix(l.text, "!"), " "))
	}
}

func (d *review) heading(block, text string) {
	d.line(block, "")
	d.add(block, text, styles.Header.Underline(false), false)
}

// ReviewDoc is what the designer has to see before an approval: the last result of
// the task with everything that is wrong or not known. It reads much, so it is not
// for Update or View. now is what Compare returned.
func (i HandoffItem) ReviewDoc(now *Comparison) Doc {
	d := review{Doc: Doc{Name: ReviewDocName, Title: "Result: " + i.Title}}
	results := i.log.Results(i.Task)
	submitted := ""
	for _, r := range i.log.Records {
		if r.Task == i.Task && r.Kind == handoff.KindTaskSubmit {
			submitted = r.ID
		}
	}
	if len(results) == 0 || results[len(results)-1].ID != submitted {
		d.alert("", "The last result, %s, cannot be read.", oneLine(submitted))
		return d.Doc
	}
	r := results[len(results)-1]

	// What rules out an approval comes first. The parts find the other warnings.
	var newer *handoff.DesignDiff
	if !i.State.Final() {
		switch diff, err := i.log.Outdated(r.Version); {
		case err != nil:
			d.warn("It is not known whether a newer version of the design was approved: %s", oneLine(err.Error()))
		case diff != nil:
			d.warn("A newer version of the design was approved since, so this result cannot be approved")
			newer = diff
		}
	}
	if i.Damaged {
		d.warn("A record of the task cannot be used, so nothing can be added to the task")
	}
	d.summary(r)
	d.tests(r)
	d.evidence(r, i.design)
	d.files(r)
	d.checkout(now)
	d.before(i, r, results)
	parts := d.lines

	d.lines = nil
	d.add("", fmt.Sprintf("Result %s by %s, %s", r.ID, who(r.By), r.Time.Local().Format(timeFormat)), styles.Muted, false)
	d.state(i, r, now, newer)
	if len(d.warnings) == 0 {
		d.line("", "\nNothing stands out. What the implementer reports was not checked.")
	} else {
		d.line("", "")
		d.add("", "Look at this first", styles.Waiting.Bold(true), false)
		for _, w := range d.warnings {
			d.alert("", "! %s", w)
		}
	}
	d.lines = append(d.lines, parts...)
	return d.Doc
}

// state says what became of the result and names the commands to answer it.
func (d *review) state(i HandoffItem, r handoff.Result, now *Comparison, newer *handoff.DesignDiff) {
	if a := i.log.Approved(i.Task); a != nil {
		d.line("", "The designer approved result %s.", oneLine(a.Result))
		if a.Confirmed {
			d.line("", "The designer confirmed another commit than the submitted one: %s", oneLine(a.Commit))
		}
		if a.Unknown != "" || a.NoHash {
			d.alert("", "It was not known then for all files whether they were still as submitted.")
		}
		return
	}
	if !i.waits() {
		d.line("", "This result does not wait for a review. The task: %s", i.word())
		return
	}
	approve, revise := "claude-dashboard handoff task approve "+r.ID, "claude-dashboard handoff task revise "+r.ID
	text := "It waits for the designer. To answer, run one of these in the designer session:"
	switch {
	case now == nil || now.Err != nil:
		text = "It waits for the designer. Whether it can be approved now is not known. To answer, run one of these in the designer session:"
	case now.Refused != "":
		text = "It waits for the designer. An approval is refused now, as the warnings say. To ask for changes, run this in the designer session:"
		approve = ""
		why := oneLine(now.Refused)
		if n := len(now.Changed); n > 0 {
			why = count(n, "file changed", "files changed") + " since the result and not in a new commit, so an approval is refused"
		}
		if newer == nil || len(now.Changed) > 0 {
			d.warnings = append([]string{why}, d.warnings...)
		}
	case now.Head != "":
		text = "It waits for the designer. An approval has to confirm what is checked out now, after a look at it. To answer, run one of these in the designer session:"
		approve += " --head " + now.Head
	}
	d.line(answerBlock, "%s", text)
	for _, command := range []string{approve, revise} {
		if command != "" {
			d.addCommand(answerBlock, command)
		}
	}
	if newer != nil {
		d.line(answerBlock, "To see what is new in the design:")
		d.addCommand(answerBlock, "claude-dashboard handoff design diff "+newer.From+" "+newer.To)
	}
}

func (d *review) summary(r handoff.Result) {
	d.heading("summary", "Summary")
	d.addMarkdown("summary", r.Summary)
}

// outcome is what is reported about a command; nil if it is not named.
func outcome(t *handoff.TestRun) string {
	switch {
	case t == nil:
		return "not reported"
	case t.Run == nil:
		return "not run"
	}
	text := fmt.Sprintf("exit %d, %s", t.Run.ExitCode, t.Run.Time.Local().Format(timeFormat))
	if t.Older {
		text += ", OLDER THAN THE LAST CHANGE OF A FILE"
	}
	return text
}

// count is a number with its noun.
func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func (d *review) tests(r handoff.Result) {
	const at = "tests"
	d.heading(at, "Commands, as the implementer reports them; nothing was run to check this")
	var failed, notRun, older int
	// What did not succeed comes first.
	for _, good := range []bool{false, true} {
		for _, t := range r.Tests {
			ok := t.Run != nil && t.Run.ExitCode == 0 && !t.Older
			if ok != good {
				continue
			}
			switch {
			case t.Run == nil:
				notRun++
			case t.Run.ExitCode != 0:
				failed++
			}
			if t.Older {
				older++
			}
			text := oneLine(t.Command) + ": " + outcome(&t)
			if t.Note != "" {
				text += " (" + oneLine(t.Note) + ")"
			}
			if ok {
				d.line(at, "  %s", text)
			} else {
				d.alert(at, "! %s", text)
			}
		}
		if !good {
			for _, c := range r.NotReported {
				d.alert(at, "! %s: not reported, although the design names it", oneLine(c))
			}
		}
	}
	if len(r.Tests)+len(r.NotReported) == 0 {
		d.line(at, "  none")
		d.warn("No command is reported")
	}
	if failed > 0 {
		d.warn("%s failed, as reported", count(failed, "command", "commands"))
	}
	if n := notRun + len(r.NotReported); n > 0 {
		d.warn("%s not run or not reported", count(n, "command was", "commands were"))
	}
	if older > 0 {
		d.warn("%s older than the last change of a file", count(older, "test run is", "test runs are"))
	}
}

func (d *review) evidence(r handoff.Result, v *handoff.DesignVersion) {
	const at = "evidence"
	d.heading(at, "Done conditions, with the evidence that is reported")
	missing := 0
	for _, e := range r.Evidence {
		text := oneLine(e.Condition)
		if v != nil {
			if i := slices.IndexFunc(v.Conditions, func(c handoff.Condition) bool { return c.ID == e.Condition }); i >= 0 {
				text += "  " + oneLine(v.Conditions[i].Text)
			}
		}
		if e.Text == "" {
			missing++
			d.alert(at, "! %s: NO EVIDENCE", text)
			continue
		}
		d.line(at, "  %s", text)
		d.line(at, "    evidence: %s", oneLine(e.Text))
		for _, c := range e.Commands {
			i := slices.IndexFunc(r.Tests, func(t handoff.TestRun) bool { return t.Command == c })
			if i >= 0 {
				d.line(at, "    %s: %s", oneLine(c), outcome(&r.Tests[i]))
			}
		}
	}
	if missing > 0 {
		d.warn("%s no evidence", count(missing, "done condition has", "done conditions have"))
	}
}

func (d *review) files(r handoff.Result) {
	const at = "files"
	f := r.Files
	if f == nil {
		why := "the work was started or submitted outside git"
		if r.NoFiles == handoff.NoFilesNoCommit {
			why = "the repository does not have the commit of the start any more"
		}
		d.heading(at, "Changed files: not known")
		d.alert(at, "! %s", why)
		d.warn("The changed files are not known: %s", why)
		return
	}
	d.heading(at, fmt.Sprintf("Files changed since the start: %d", len(f.Changed)))
	d.fileList(at, f.Changed)
	if len(f.Changed) == 0 {
		d.line(at, "  none")
		d.warn("No file changed since the start, as far as can be told")
	}
	if len(f.Earlier) > 0 {
		d.heading("earlier", fmt.Sprintf("Files changed before the start, and as far as known not since: %d", len(f.Earlier)))
		d.fileList("earlier", f.Earlier)
	}
	if f.Filters {
		d.add("earlier", "Git filters are not run here, so a file they convert can be listed without a change.", styles.Muted, false)
	}

	if f.Outside > 0 {
		d.warn("%s outside the paths of the design; nothing was reverted", count(f.Outside, "file is", "files are"))
	}
	if f.Hidden > 0 {
		d.warn("%s hidden from git (assume-unchanged, skip-worktree), so the list may lack changes", count(f.Hidden, "file is", "files are"))
	}
	if f.NotListed > 0 {
		d.warn("%s not listed, for lack of room", count(f.NotListed, "more file is", "more files are"))
	}
	if f.EarlierUnknown > 0 {
		d.warn("%s changed before the start but not recorded then, and may be among the changed ones", count(f.EarlierUnknown, "file was", "files were"))
	}
	tally := func(of func(handoff.ResultFile) bool) (n int) {
		for _, file := range slices.Concat(f.Changed, f.Earlier) {
			if of(file) {
				n++
			}
		}
		return n
	}
	if n := tally(func(f handoff.ResultFile) bool { return f.State == handoff.ChangeConflict }); n > 0 {
		d.warn("%s in conflict", count(n, "file is", "files are"))
	}
	if n := tally(func(f handoff.ResultFile) bool { return f.Unknown }); n > 0 {
		d.warn("It cannot be told whether %s since the start", count(n, "file changed", "files changed"))
	}
	if n := tally(func(f handoff.ResultFile) bool { return f.Kept }); n > 0 {
		d.warn("%s deleted in git but still in the checkout, where git ignores them", count(n, "file is", "files are"))
	}
}

func (d *review) fileList(at string, files []handoff.ResultFile) {
	for _, f := range files {
		text := fmt.Sprintf("%-8s  %s", oneLine(string(f.State)), fileName(f.Path, &f))
		if f.Kind != "" {
			text += " (" + oneLine(f.Kind) + ")"
		}
		strange := f.State == handoff.ChangeConflict
		for _, note := range []struct {
			set, strange bool
			text         string
		}{
			{f.Outside, true, "OUTSIDE THE DESIGN"},
			{f.Unknown, true, "cannot be told whether it changed since"},
			{f.Kept, true, "still in the checkout, where git ignores it"},
			{f.Before, false, "changed before the start too"},
			{f.Committed, false, "committed"},
			{f.Uncommitted, false, "not committed"},
		} {
			if note.set {
				text += ", " + note.text
				strange = strange || note.strange
			}
		}
		if strange {
			d.alert(at, "! %s", text)
		} else {
			d.line(at, "  %s", text)
		}
	}
}

// fileName is the path for the screen, with the exact bytes of one that is not UTF-8.
func fileName(path string, sides ...*handoff.ResultFile) string {
	for _, f := range sides {
		if f != nil && f.Raw != nil {
			path = string(f.Raw)
		}
	}
	return oneLine(path)
}

// reason is an error in words.
func reason(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "it took too long and was stopped, press r to try again"
	}
	return oneLine(err.Error())
}

// checkout says what changed after the result.
func (d *review) checkout(now *Comparison) {
	const at = "checkout"
	if now == nil {
		return
	}
	d.heading(at, "The checkout since the result")
	d.add(at, "  Compared "+now.Time.Local().Format("2006-01-02 15:04:05")+", press r to compare again", styles.Muted, false)
	if now.Err != nil {
		why := reason(now.Err)
		d.alert(at, "! No comparison: %s", why)
		d.warn("It is not known what changed since the result: %s", why)
		return
	}
	name := func(commit string) string {
		if commit == "" {
			return "no commit"
		}
		return fmt.Sprintf("commit %.12s", oneLine(commit))
	}
	if now.Submitted != "" || now.Commit != "" {
		d.line(at, "  Submitted on %s", name(now.Submitted))
	}
	switch {
	case now.Commit != now.Submitted:
		d.alert(at, "! Now on %s", name(now.Commit))
		for _, c := range now.Later {
			d.alert(at, "! later: %s", oneLine(c))
		}
		switch n := len(now.Later); {
		case now.LaterErr != nil:
			d.alert(at, "! The later commits are not known: %s", reason(now.LaterErr))
			d.warn("The checkout is on another commit than the result")
		case now.More:
			d.alert(at, "! and more")
			d.warn("There are more than %d later commits, which the result does not have", n)
		case n > 0:
			d.warn("%s not in the result", count(n, "later commit is", "later commits are"))
		default:
			d.warn("The checkout is on another commit than the result")
		}
	case now.Commit != "":
		d.line(at, "  No other commit since")
	}
	for _, f := range now.Changed {
		d.alert(at, "! changed since: %s", oneLine(f))
	}
	for _, f := range now.Committed {
		d.alert(at, "! differs on the commit that is checked out now: %s", oneLine(f))
	}
	if n := len(now.Committed); n > 0 {
		d.warn("%s from the result on the commit that is checked out now", count(n, "file differs", "files differ"))
	}
	if now.Unknown != "" {
		d.alert(at, "! Files cannot be compared: %s", oneLine(now.Unknown))
		d.warn("Files cannot be compared with the result: %s", oneLine(now.Unknown))
	}
	if now.NoHash {
		d.alert(at, "! It cannot be told for every file whether it changed: one has no hash")
		d.warn("It cannot be told for every file whether it changed since the result")
	}
	if len(now.Changed)+len(now.Committed) == 0 && now.Unknown == "" && !now.NoHash {
		d.line(at, "  The files are as submitted")
	}
}

// before compares the result with the one before it.
func (d *review) before(i HandoffItem, r handoff.Result, results []handoff.Result) {
	const at = "before"
	diff, err := i.log.CompareResult(r.ID)
	if err != nil {
		if len(results) > 1 || !errors.Is(err, handoff.ErrNotFound) {
			d.heading(at, "The result before")
			d.alert(at, "! not compared: %s", oneLine(err.Error()))
			d.warn("The result cannot be compared with the one before")
		}
		return
	}
	d.heading(at, "Compared with the result before, "+oneLine(diff.From))
	if diff.Unchanged {
		d.alert(at, "! The commit and the files are the same, as far as can be told.")
		d.warn("NOTHING HAS CHANGED since the result before, as far as can be told")
	}
	if diff.HiddenBefore+diff.HiddenAfter > 0 {
		d.alert(at, "! Hidden files, which are not compared: %d then, %d now", diff.HiddenBefore, diff.HiddenAfter)
	}
	if diff.OtherStart {
		d.alert(at, "! The work was started again in between, so the two do not have the same start.")
	}
	if diff.NotListed {
		d.alert(at, "! A result had no room for all its files, so others may have changed too.")
	}
	if diff.NoFiles != "" {
		d.alert(at, "! The changed files of at least one of the two are not known.")
	} else {
		d.line(at, "  Files that changed: %d", len(diff.Files))
	}
	state := func(f *handoff.ResultFile) string {
		if f == nil {
			return "not listed"
		}
		return oneLine(string(f.State))
	}
	for _, f := range diff.Files {
		text := fmt.Sprintf("%s: %s, now %s", fileName(f.Path, f.Before, f.After), state(f.Before), state(f.After))
		if f.Unknown {
			d.alert(at, "! %s, cannot be told whether it changed", text)
		} else {
			d.line(at, "  %s", text)
		}
	}
	d.line(at, "  Commands with another outcome, as reported: %d", len(diff.Tests))
	for _, t := range diff.Tests {
		d.line(at, "  %s: %s, now %s", oneLine(t.Command), outcome(t.Before), outcome(t.After))
	}

	for _, c := range slices.Backward(i.log.ChangeRequests(i.Task)) {
		if c.Result == diff.From {
			d.heading("requested", "What the designer asked for then, "+c.Time.Local().Format(timeFormat))
			d.addMarkdown("requested", c.Body)
			break
		}
	}
}
