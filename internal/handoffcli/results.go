package handoffcli

import (
	"fmt"
	"io"
	"os"
	"slices"
	"text/tabwriter"
	"time"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
)

func runTaskTemplate(in invocation) (result, error) {
	id, err := oneTask(in.args)
	if err != nil {
		return result{}, err
	}
	st, err := in.store.State()
	if err != nil {
		return result{}, err
	}
	form, err := st.ResultForm(id)
	if err != nil {
		return result{}, err
	}
	return result{
		data: map[string]string{"task": id, "template": form},
		text: func(w io.Writer) { fmt.Fprint(w, Visible(form)) },
	}, nil
}

func runTaskSubmit(in invocation) (result, error) {
	dir, err := os.Getwd()
	if err != nil {
		return result{}, err
	}
	var submitted handoff.Result
	res, err := tell(in, handoff.RoleImplementer, func(id, server string, by handoff.Party, body string) (t handoff.Task, err error) {
		submitted, t, err = in.store.SubmitResult(in.ctx, handoff.SubmitInput{Task: id, Server: server, By: by, Dir: dir, Text: body})
		return t, err
	}, "The result")
	if err != nil {
		return result{}, err
	}
	st, err := in.store.State()
	if err != nil {
		return result{}, err
	}
	v, err := st.DesignVersion(submitted.Version)
	if err != nil {
		return result{}, err
	}
	res.data.(map[string]any)["result"] = submitted
	sent := res.text
	res.text = func(w io.Writer) {
		sent(w)
		writeResult(w, submitted, v)
	}
	return res, nil
}

// reviewInfo is a result that waits for the review of its designer.
type reviewInfo struct {
	sentInfo
	Designer  handoff.Party `json:"designer"`
	Result    string        `json:"result"` // the ID of the record
	Submitted time.Time     `json:"submitted"`
}

func runTaskReviews(in invocation) (result, error) {
	if err := noArgs(in); err != nil {
		return result{}, err
	}
	who, err := currentActor(in.ctx)
	if err != nil {
		return result{}, err
	}
	reviews := []reviewInfo{}
	st, err := in.store.State()
	if err != nil {
		return result{}, err
	}
	// A session without an ID was never linked, and "" stands for all.
	if who.user || who.caller.Instance != "" {
		self := ""
		if !who.user {
			self = who.caller.Instance
		}
		for _, r := range st.Reviews(self) {
			version, err := st.TaskVersion(r.Task.ID)
			if err != nil {
				return result{}, err
			}
			t := r.Task
			reviews = append(reviews, reviewInfo{sentInfo{t.ID, t.State, t.Link, version, t.Assignee}, t.Designer, r.Submitted.ID, r.Submitted.Time})
		}
	}
	data := map[string]any{"reviews": reviews}
	lost := lostID(st, who.caller)
	if !who.user && lost != nil {
		data["warning"] = lost.Error()
	}
	return result{
		data: data,
		text: func(w io.Writer) {
			if data["warning"] != nil {
				fmt.Fprintf(w, "Warning: %s\n", cell(lost.Error()))
				return
			}
			if len(reviews) == 0 {
				fmt.Fprintln(w, "No result waits for a review.")
				return
			}
			tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "TASK\tRESULT\tSUBMITTED\tFROM\tTO")
			for _, r := range reviews {
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", r.ID, r.Result, r.Submitted.Local().Format(time.DateTime), cell(r.Assignee.Name), cell(r.Designer.Name))
			}
			_ = tw.Flush()
		},
	}, nil
}

// writeResults shows the last result of a task and names the ones before it.
func writeResults(w io.Writer, results []handoff.Result, v handoff.DesignVersion) {
	for i, r := range results {
		if i == len(results)-1 {
			writeResult(w, r, v)
		} else {
			fmt.Fprintf(w, "Earlier result %s, submitted %s\n", r.ID, r.Time.Local().Format(time.DateTime))
		}
	}
}

// writeResult shows a result. v is the version of the design it was made for.
// Exit codes and evidence are always said to be reported: nobody has checked them.
func writeResult(w io.Writer, r handoff.Result, v handoff.DesignVersion) {
	fmt.Fprintf(w, "Result %s, submitted %s for design version %s\n", r.ID, r.Time.Local().Format(time.DateTime), r.Version)
	if r.Unchanged {
		fmt.Fprintln(w, unchanged)
	}
	writeQuoted(w, "Summary", r.Summary)

	fmt.Fprintln(w, "Commands, as the implementer reports them; nothing was run to check this:")
	reported := map[string]string{}
	for _, t := range r.Tests {
		text := outcome(&t)
		reported[t.Command] = text
		if t.Note != "" {
			text += " (" + t.Note + ")"
		}
		fmt.Fprintf(w, "  %s: %s\n", cell(t.Command), cell(text))
	}
	for _, c := range r.NotReported {
		fmt.Fprintf(w, "  %s: NOT REPORTED, although the design names it\n", cell(c))
	}
	if len(r.Tests)+len(r.NotReported) == 0 {
		fmt.Fprintln(w, "  none")
	}

	fmt.Fprintln(w, "Done conditions, with the evidence that is reported:")
	for _, e := range r.Evidence {
		condition := ""
		if i := slices.IndexFunc(v.Conditions, func(c handoff.Condition) bool { return c.ID == e.Condition }); i >= 0 {
			condition = v.Conditions[i].Text
		}
		fmt.Fprintf(w, "  %s  %s\n", e.Condition, cell(condition))
		if e.Text == "" {
			fmt.Fprintln(w, "      NO EVIDENCE")
			continue
		}
		fmt.Fprintf(w, "      evidence: %s\n", cell(e.Text))
		for _, c := range e.Commands {
			fmt.Fprintf(w, "      %s: %s\n", cell(c), reported[c])
		}
	}
	writeResultFiles(w, r)
}

func writeResultFiles(w io.Writer, r handoff.Result) {
	f := r.Files
	if f == nil {
		why := "the work was started or submitted outside git"
		if r.NoFiles == handoff.NoFilesNoCommit {
			why = "the repository does not have the commit of the start any more"
		}
		fmt.Fprintf(w, "Changed files: not known, because %s.\n", why)
		return
	}
	base := f.Base
	if base == "" {
		base = "before the first commit"
	}
	fmt.Fprintf(w, "Compared with the start (%s), now on %s\n", base, cell(gitBase(*r.Git)))
	fmt.Fprintf(w, "Files changed since the start: %d\n", len(f.Changed))
	writeFileList(w, f.Changed)
	if len(f.Earlier) > 0 {
		fmt.Fprintf(w, "Files changed before the start, and as far as known not since: %d\n", len(f.Earlier))
		writeFileList(w, f.Earlier)
	}
	if f.NotListed > 0 {
		fmt.Fprintf(w, "%d more files are not listed: there is no room for them.\n", f.NotListed)
	}
	if f.EarlierUnknown > 0 {
		fmt.Fprintf(w, "%d files that were changed before the start were not recorded then. They may be among the files above.\n", f.EarlierUnknown)
	}
	if f.Hidden > 0 {
		fmt.Fprintf(w, "WARNING: the lists may be incomplete: git is told not to look at %d files (assume-unchanged or skip-worktree).\n", f.Hidden)
	}
	if f.Outside > 0 {
		fmt.Fprintf(w, "WARNING: %d files are outside the paths of the design. Nothing was reverted.\n", f.Outside)
	}
	if f.Filters {
		fmt.Fprintln(w, "Git filters are not run here, so a file they convert can be listed without a change.")
	}
}

func writeFileList(w io.Writer, files []handoff.ResultFile) {
	for _, f := range files {
		// The exact bytes of a name that is not UTF-8.
		name := f.Path
		if f.Raw != nil {
			name = string(f.Raw)
		}
		fmt.Fprintf(w, "  %-9s  %s", f.State, cell(name))
		if f.Kind != "" {
			fmt.Fprintf(w, " (%s)", cell(f.Kind))
		}
		for _, note := range []struct {
			set  bool
			text string
		}{
			{f.Outside, "OUTSIDE THE DESIGN"},
			{f.Before, "changed before the start too"},
			{f.Unknown, "cannot be told whether it changed since"},
			{f.Kept, "still in the checkout, where git ignores it"},
			{f.Committed, "committed"},
			{f.Uncommitted, "not committed"},
		} {
			if note.set {
				fmt.Fprintf(w, ", %s", note.text)
			}
		}
		fmt.Fprintln(w)
	}
}
