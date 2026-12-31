package handoffcli

import (
	"cmp"
	"fmt"
	"io"
	"time"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
)

// oneResult reads the ID of the result that is the only argument of a command and
// finds its task.
func oneResult(in invocation) (id, task string, st *handoff.State, err error) {
	args, _, err := options(in.args)
	if err != nil {
		return
	}
	if len(args) != 1 {
		err = Invalid("name one result by its ID: see \"handoff task show\"")
		return
	}
	if err = noEmpty(args); err != nil {
		return
	}
	if st, err = in.store.State(); err != nil {
		return
	}
	id = args[0]
	task, err = st.ResultTask(id)
	return
}

func runTaskRevise(in invocation) (result, error) {
	id, task, _, err := oneResult(in)
	if err != nil {
		return result{}, err
	}
	in.args = []string{task}
	return tell(in, handoff.RoleDesigner, func(_, server string, by handoff.Party, body string) (handoff.Task, error) {
		return in.store.RequestChanges(id, server, by, body)
	}, "The change request")
}

func runTaskApprove(in invocation) (result, error) {
	if err := noEmpty(in.args); err != nil {
		return result{}, err
	}
	args, head, _, err := valueOption(in.args, "--head")
	if err != nil {
		return result{}, err
	}
	in.args = args
	id, task, _, err := oneResult(in)
	if err != nil {
		return result{}, err
	}
	who, err := currentActor(in.ctx)
	if err != nil {
		return result{}, err
	}
	if who.user {
		return result{}, Refused("only the designer session of task %s can approve its result", task)
	}
	t, approval, err := in.store.ApproveResult(in.ctx, handoff.ApproveInput{
		Result: id, Head: head, By: handoff.Party{ID: who.caller.Instance, Name: who.caller.Name, Role: handoff.RoleDesigner},
	})
	if err != nil {
		return result{}, err
	}
	res, err := answered(in, t, func(w io.Writer, _ *handoff.State) {
		fmt.Fprintf(w, "Task %s is %s with result %s. Nothing was merged or committed.\n", t.ID, t.State, id)
		writeApproval(w, approval)
	})
	if err != nil {
		return result{}, err
	}
	res.data.(map[string]any)["approved"] = approval
	return res, nil
}

func runTaskCompare(in invocation) (result, error) {
	id, _, st, err := oneResult(in)
	if err != nil {
		return result{}, err
	}
	d, err := st.CompareResult(id)
	if err != nil {
		return result{}, err
	}
	return result{data: map[string]any{"diff": d}, text: func(w io.Writer) { writeResultDiff(w, d) }}, nil
}

func writeResultDiff(w io.Writer, d handoff.ResultDiff) {
	fmt.Fprintf(w, "From result %s to result %s\n", d.From, d.To)
	if d.Unchanged {
		fmt.Fprintln(w, unchanged)
	}
	if d.HiddenBefore+d.HiddenAfter > 0 {
		fmt.Fprintf(w, "WARNING: the files may be incomplete: git was told not to look at %d files in the result before and %d in this one (assume-unchanged or skip-worktree).\n", d.HiddenBefore, d.HiddenAfter)
	}
	if d.HiddenChanged {
		fmt.Fprintln(w, "These are other files than before, or their content has changed.")
	}
	if d.OtherStart {
		fmt.Fprintln(w, "The work was started again in another checkout, so the two are not compared with the same start.")
	}
	if d.NoFiles != "" {
		fmt.Fprintln(w, "Changed files: not known for at least one of the two.")
	} else {
		fmt.Fprintf(w, "Files that changed: %d\n", len(d.Files))
	}
	state := func(f *handoff.ResultFile) string {
		if f == nil {
			return "not listed"
		}
		return string(f.State)
	}
	for _, f := range d.Files {
		// The exact bytes of a name that is not UTF-8.
		name := f.Path
		for _, side := range []*handoff.ResultFile{f.Before, f.After} {
			if side != nil && side.Raw != nil {
				name = string(side.Raw)
			}
		}
		fmt.Fprintf(w, "  %s: %s, now %s", cell(name), state(f.Before), state(f.After))
		if f.Unknown {
			fmt.Fprint(w, ", cannot be told whether it changed")
		}
		if f.After != nil && f.After.Outside {
			fmt.Fprint(w, ", OUTSIDE THE DESIGN")
		}
		fmt.Fprintln(w)
	}
	if d.NotListed {
		fmt.Fprintln(w, "A result had no room for all its files, so others may have changed too.")
	}
	fmt.Fprintf(w, "Commands with another outcome, as reported: %d\n", len(d.Tests))
	for _, t := range d.Tests {
		fmt.Fprintf(w, "  %s: %s, now %s\n", cell(t.Command), outcome(t.Before), outcome(t.After))
	}
}

const unchanged = "NOTHING HAS CHANGED since the result before: the commit and the files are the same, as far as can be told."

// outcome is what is reported about a command; nil if it is not named.
func outcome(t *handoff.TestRun) string {
	switch {
	case t == nil:
		return "NOT REPORTED"
	case t.Run == nil:
		return "NOT RUN"
	}
	text := fmt.Sprintf("exit %d at %s", t.Run.ExitCode, t.Run.Time.Local().Format(time.DateTime))
	if t.Older {
		text += ", OLDER THAN THE LAST CHANGE OF A FILE"
	}
	return text
}

func writeApproval(w io.Writer, a handoff.ResultApproval) {
	if a.Confirmed {
		fmt.Fprintf(w, "The designer confirmed commit %s for it.\n", cell(a.Commit))
	}
	if a.ConfirmedUnknown {
		fmt.Fprintf(w, "The designer confirmed it although the files could not be compared (%s).\n", cell(a.Unknown))
	} else if a.Unknown != "" || a.NoHash {
		fmt.Fprintf(w, "It is not known for all files that they were still as submitted (%s).\n", cell(cmp.Or(a.Unknown, "no_hash")))
	}
}

func writeReview(w io.Writer, changes []handoff.ChangeRequest, approved *handoff.ResultApproval) {
	for _, c := range changes {
		writeQuoted(w, "Changes requested for result "+c.Result+", "+c.Time.Local().Format(time.DateTime), c.Body)
	}
	if approved != nil {
		fmt.Fprintf(w, "The designer approved result %s for design version %s.\n", approved.Result, approved.Version)
		writeApproval(w, *approved)
	}
}

// writeOutdated warns when the design of a result has a newer approved version.
func writeOutdated(w io.Writer, d *handoff.DesignDiff, unknown error) {
	if unknown != nil {
		fmt.Fprintf(w, "WARNING: not known whether a newer version of the design was approved: %s\n", cell(unknown.Error()))
	}
	if d == nil {
		return
	}
	fmt.Fprintf(w, "WARNING: the result is for design version %s, but %s was approved since. Changes in the design:\n", d.From, d.To)
	writeDiff(w, *d)
}
