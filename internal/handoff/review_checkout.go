package handoff

import (
	"cmp"
	"context"
	"time"
)

// CheckoutDiff says how the checkout differs from a submitted result, and what an
// approval of the result would do now.
type CheckoutDiff struct {
	Result string    `json:"result"`
	Time   time.Time `json:"time"` // when the comparison began
	// Commit is checked out, Submitted was when the result was given. Both are empty
	// without a commit. When the checkout is gone, Commit is that of the result.
	Commit    string `json:"commit,omitempty"`
	Submitted string `json:"submitted_commit,omitempty"`
	// Changed are the files that are not as submitted and that no new commit has so.
	// With one of them the result cannot be approved.
	Changed []string `json:"changed,omitempty"`
	// Committed are the files that differ in the commit that is checked out now.
	Committed []string `json:"committed,omitempty"`
	// NoHash is as in ResultApproval.
	NoHash bool `json:"no_hash,omitempty"`
	// Unknown says in words why the files cannot be compared, or not all of them.
	Unknown string `json:"unknown,omitempty"`
	// Head is what the approval has to confirm with ApproveInput.Head, or empty.
	Head string `json:"head,omitempty"`
	// Refused says why the result cannot be approved, whatever is confirmed.
	Refused string `json:"refused,omitempty"`
}

// CompareCheckout does what ApproveResult does for the designer of the task up to
// the point where that would write. It stores nothing. An error means that there is
// no comparison, and unless ctx ended it, an approval would fail as well.
func (s *Store) CompareCheckout(ctx context.Context, result string) (CheckoutDiff, error) {
	out := CheckoutDiff{Result: result, Time: time.Now()}
	st, err := s.stateWithin(ctx)
	if err != nil {
		return out, err
	}
	task, err := st.ResultTask(result)
	if err != nil {
		return out, err
	}
	if r, _ := st.Record(result); !readable(r) {
		return out, st.approvable(result)
	}
	t, _ := st.Task(task)
	in := ApproveInput{Result: result, By: t.Designer}
	in.By.Role = RoleDesigner
	if err := cmp.Or(st.admit(approvalDraft(t, in)), st.approvable(result)); err != nil {
		out.Refused = err.Error()
	}
	approval, err := s.compareSubmitted(ctx, st, in, &out)
	if ctx.Err() != nil {
		return out, ctx.Err() // whatever git could not say in time
	}
	out.Commit, out.Submitted, out.NoHash = approval.Commit, approval.Submitted, approval.NoHash
	if approval.Unknown != "" {
		out.Unknown = whyUnknown(approval.Unknown)
	}
	switch {
	case err == nil || out.Head != "":
		return out, nil
	case len(out.Changed) > 0:
		out.Refused = cmp.Or(out.Refused, err.Error())
		return out, nil
	}
	return out, err
}

// asSubmitted is compareSubmitted for the approval itself.
func (s *Store) asSubmitted(ctx context.Context, st *State, in ApproveInput) (ResultApproval, error) {
	return s.compareSubmitted(ctx, st, in, &CheckoutDiff{})
}

func readable(r Record) bool {
	_, ok := readResultRecord(r)
	return ok
}

func approvalDraft(t Task, in ApproveInput) Draft {
	return Draft{Kind: KindTaskApprove, Link: t.Link, Task: t.ID, State: StateDone, From: in.By, To: t.Assignee, ReplyTo: in.Result}
}
