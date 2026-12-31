package handoffcli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
)

// oneRecord reads the record ID that is the only argument of a command.
func oneRecord(args []string) (string, error) {
	args, _, err := options(args)
	if err != nil {
		return "", err
	}
	if len(args) != 1 {
		return "", Invalid("name one record by its ID")
	}
	return args[0], noEmpty(args)
}

// thread returns a record and the replies to it. The error for a damaged one
// tells what is wrong with it.
func thread(st *handoff.State, id string) ([]handoff.Record, error) {
	records, err := st.Thread(id)
	if errors.Is(err, handoff.ErrDamaged) {
		for _, d := range st.Damaged {
			if d.ID == id {
				return nil, fmt.Errorf("%w: %s", err, d.Reason)
			}
		}
	}
	return records, err
}

func writeRecord(w io.Writer, r handoff.Record) {
	fmt.Fprintf(w, "Record %s, %s, %s", r.ID, r.Kind, r.Time.Local().Format(time.DateTime))
	fmt.Fprintf(w, ", from %s", partyName(r.From))
	if r.To.Role != "" {
		fmt.Fprintf(w, " to %s", partyName(r.To))
	}
	fmt.Fprintln(w)
	if r.State != "" {
		fmt.Fprintf(w, "It made the task %s.\n", r.State)
	}
	if r.ReplyTo != "" {
		fmt.Fprintf(w, "It is a reply to record %s.\n", r.ReplyTo)
	}
	if r.Body != "" {
		writeQuoted(w, "Text", r.Body)
	}
}

func runInboxShow(in invocation) (result, error) {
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
	r := records[0]
	if !who.user && (r.To.ID == "" || r.To.ID != who.caller.Instance) {
		return result{}, Refused("record %s was not sent to session %s", id, who.caller.Name)
	}
	read := st.Read(id)
	return result{
		data: map[string]any{"record": r, "read": read},
		text: func(w io.Writer) {
			writeRecord(w, r)
			if len(r.Data) > 0 {
				var data bytes.Buffer
				if json.Indent(&data, r.Data, "", "  ") == nil {
					writeQuoted(w, "Data", data.String())
				}
			}
			if r.Task != "" {
				fmt.Fprintf(w, "See its task with: claude-dashboard handoff task show %s\n", r.Task)
			}
			switch {
			case read:
				fmt.Fprintln(w, "It is marked as read.")
			case !who.user:
				fmt.Fprintf(w, "Mark it as read with: claude-dashboard handoff inbox ack %s\n", id)
			}
		},
	}, nil
}

func runInboxAck(in invocation) (result, error) {
	id, err := oneRecord(in.args)
	if err != nil {
		return result{}, err
	}
	who, err := currentActor(in.ctx)
	if err != nil {
		return result{}, err
	}
	// Without an instance ID, as for the user, the store refuses it.
	if err := in.store.Ack(id, who.caller.Instance); err != nil {
		return result{}, err
	}
	return result{
		data: map[string]any{"record": id, "read": true},
		text: func(w io.Writer) { fmt.Fprintf(w, "Record %s is marked as read.\n", id) },
	}, nil
}
