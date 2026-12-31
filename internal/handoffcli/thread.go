package handoffcli

import (
	"fmt"
	"io"
	"slices"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
)

// runThread shows a record with all replies to it to its sender, its receiver and
// the two sessions that its task belongs to now.
func runThread(in invocation) (result, error) {
	id, err := oneRecord(in.args)
	if err != nil {
		return result{}, err
	}
	who, err := currentActor(in.ctx)
	if err != nil {
		return result{}, err
	}
	st, err := in.store.State()
	if err != nil {
		return result{}, err
	}
	records, err := thread(st, id)
	if err != nil {
		return result{}, err
	}
	root := records[0]
	t, _ := st.Task(root.Task)
	parties := []string{root.From.ID, root.To.ID, t.Designer.ID, t.Assignee.ID}
	if me := who.caller.Instance; !who.user && (me == "" || !slices.Contains(parties, me)) {
		return result{}, Refused("session %s has no part in record %s", who.caller.Name, id)
	}
	// What a damaged record answers is not known, only where it belongs.
	var damaged []handoff.Damaged
	for _, d := range st.Damaged {
		if d.Seq > root.Seq && d.Task == root.Task && (d.Task != "" || d.Link == root.Link) {
			damaged = append(damaged, d)
		}
	}
	return result{
		data: map[string]any{"records": records, "damaged": list(damaged), "pruned": t.Pruned},
		text: func(w io.Writer) {
			for _, r := range records {
				writeRecord(w, r)
			}
			if t.Pruned {
				fmt.Fprintln(w, prunedNote)
			}
			writeDamaged(w, damaged)
			if len(damaged) > 0 {
				fmt.Fprintln(w, "A reply may be missing here.")
			}
		},
	}, nil
}
