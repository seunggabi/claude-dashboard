package handoffcli

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"text/tabwriter"
	"time"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
)

// recordInfo is a record in a list: everything but its text and data.
type recordInfo struct {
	ID      string            `json:"id"`
	Seq     uint64            `json:"seq"`
	Time    time.Time         `json:"time"`
	Kind    string            `json:"kind"`
	Link    string            `json:"link,omitempty"`
	Task    string            `json:"task,omitempty"`
	State   handoff.TaskState `json:"state,omitempty"`
	From    handoff.Party     `json:"from"`
	To      handoff.Party     `json:"to"`
	ReplyTo string            `json:"reply_to,omitempty"`
}

func infos(records []handoff.Record) []recordInfo {
	out := make([]recordInfo, len(records))
	for i, r := range records {
		out[i] = recordInfo{r.ID, r.Seq, r.Time, r.Kind, r.Link, r.Task, r.State, r.From, r.To, r.ReplyTo}
	}
	return out
}

// partyName is a session, or the user, as it was when the record was written.
func partyName(p handoff.Party) string {
	switch {
	case p.Role == "":
		return "-"
	case p.Name == "":
		return string(p.Role)
	}
	return string(p.Role) + " " + cell(p.Name)
}

func writeRecords(w io.Writer, records []recordInfo) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "RECORD\tTIME\tKIND\tFROM\tTO\tTASK")
	for _, r := range records {
		task := r.Task
		if task == "" {
			task = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", r.ID, r.Time.Local().Format(time.DateTime), r.Kind, partyName(r.From), partyName(r.To), task)
	}
	_ = tw.Flush()
}

func writeDamaged(w io.Writer, damaged []handoff.Damaged) {
	for _, d := range damaged {
		name := "Record " + d.ID
		if d.ID == "" {
			name = "File " + cell(d.File)
		}
		fmt.Fprintf(w, "%s cannot be used: %s.\n", name, cell(d.Reason))
	}
}

// unread returns the unread records that the caller may see: a session those sent
// to it, the user those of every session.
func (a actor) unread(st *handoff.State) []handoff.Record {
	if a.user {
		return st.AllUnread()
	}
	return st.Unread(a.caller.Instance) // none without an instance ID
}

// afterOption takes --after out of args.
func afterOption(args []string) (rest []string, after uint64, err error) {
	rest, value, set, err := valueOption(args, "--after")
	if err != nil || !set {
		return rest, 0, err
	}
	if after, err = strconv.ParseUint(value, 10, 64); err != nil {
		return nil, 0, Invalid("--after needs the cursor of an earlier list, not %q", value)
	}
	return rest, after, nil
}

// noMore refuses what is left after all options were taken out.
func noMore(args []string) error {
	args, _, err := options(args)
	if err == nil && len(args) > 0 {
		err = Invalid("unexpected argument %q", args[0])
	}
	return err
}

func pageResult(page handoff.Page) result {
	records := infos(page.Records)
	return result{
		data: map[string]any{"records": records, "damaged": list(page.Damaged), "next": page.Next, "more": page.More},
		text: func(w io.Writer) {
			if len(records) == 0 {
				fmt.Fprintln(w, "No unread records.")
			} else {
				writeRecords(w, records)
				fmt.Fprintln(w, "Read one with: claude-dashboard handoff inbox show <record>")
			}
			writeDamaged(w, page.Damaged)
			if page.More {
				fmt.Fprintf(w, "There are more: use --after %d.\n", page.Next)
			}
		},
	}
}

func runInboxList(in invocation) (result, error) {
	if err := noEmpty(in.args); err != nil {
		return result{}, err
	}
	args, after, err := afterOption(in.args)
	if err != nil {
		return result{}, err
	}
	args, value, set, err := valueOption(args, "--limit")
	if err != nil {
		return result{}, err
	}
	limit := handoff.DefaultLimit
	if set {
		if limit, err = strconv.Atoi(value); err != nil || limit < 1 {
			return result{}, Invalid("--limit needs a number above 0, not %q", value)
		}
	}
	if err := noMore(args); err != nil {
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
	res := pageResult(st.Page(who.unread(st), after, limit))
	if err := lostID(st, who.caller); !who.user && err != nil {
		res.data.(map[string]any)["warning"] = err.Error()
		res.text = func(w io.Writer) { fmt.Fprintf(w, "Warning: %s\n", cell(err.Error())) }
	}
	return res, nil
}

// runInboxWait waits until an unread record of the session follows the cursor.
// It marks nothing, so the same record is returned until it is marked as read or
// the cursor is moved. A damaged file does not end the wait: it cannot be marked, so
// every wait would end at once.
func runInboxWait(in invocation) (result, error) {
	if err := noEmpty(in.args); err != nil {
		return result{}, err
	}
	args, after, err := afterOption(in.args)
	if err != nil {
		return result{}, err
	}
	args, timeout, err := timeoutOption(args)
	if err != nil {
		return result{}, err
	}
	if err := noMore(args); err != nil {
		return result{}, err
	}
	who, err := claimedActor(in.ctx)
	if err != nil {
		return result{}, err
	}
	if who.user {
		return result{}, Refused("only a session can wait for a record: nothing is sent to the user")
	}
	mine := func(l handoff.Link) bool {
		_, _, ok := l.Sides(who.caller.Instance)
		return ok
	}
	var page handoff.Page
	_, err = poll(in.ctx, in.store, timeout, func(st *handoff.State) (bool, error) {
		if err := genuine(in.ctx, st, who.caller); err != nil {
			return false, err
		}
		if page = st.Page(who.unread(st), after, handoff.DefaultLimit); len(page.Records) > 0 {
			return true, nil
		}
		if !slices.ContainsFunc(st.Links(), func(l handoff.Link) bool { return !l.Closed && mine(l) }) {
			if err := lostID(st, who.caller); err != nil {
				return false, err
			}
			return false, Refused("session %s has no open link: nothing can arrive", who.caller.Name)
		}
		return false, nil
	}, func(st *handoff.State) string { return whyNone(st, mine) })
	if err != nil {
		return result{}, err // page may still be written to
	}
	return pageResult(page), nil
}
