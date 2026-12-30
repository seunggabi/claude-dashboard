package handoff

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestBodyLimitCountsBytes(t *testing.T) {
	s := newStore(t)
	// "가" has three bytes; one more byte fills the limit exactly.
	full := strings.Repeat("가", MaxBody/3) + "a"
	if len(full) != MaxBody {
		t.Fatalf("test body has %d bytes", len(full))
	}
	r, err := s.Append(message(full), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := mustState(t, s).Records[0]; got.Body != full || got.ID != r.ID {
		t.Error("the full body did not come back")
	}
	_, err = s.Append(message(full+"가"), nil)
	if !errors.Is(err, ErrTooLarge) || !errors.Is(err, ErrInvalid) {
		t.Errorf("err = %v, want ErrTooLarge", err)
	}
	if strings.Contains(err.Error(), "가") {
		t.Error("the error quotes the body")
	}
	if n := len(mustState(t, s).Records); n != 1 {
		t.Errorf("%d records, want 1: a large body must not be cut and sent", n)
	}
	// The worst case for the size on disk must still be readable.
	d := message(strings.Repeat("\x01", MaxBody))
	d.Key = strings.Repeat("\x01", maxKey)
	d.From.Name, d.To.Name = strings.Repeat("\x01", maxName), strings.Repeat("\x01", maxName)
	d.Data = json.RawMessage(`"` + strings.Repeat("<", MaxData-2) + `"`)
	if _, err := s.Append(d, nil); err != nil {
		t.Fatal(err)
	}
	if st := mustState(t, s); len(st.Records) != 2 || st.Records[1].Body != d.Body {
		t.Errorf("escaped body: %d records, damaged %v", len(st.Records), st.Damaged)
	}
	d.Data = json.RawMessage(`"` + strings.Repeat("x", MaxData) + `"`)
	if _, err := s.Append(d, nil); !errors.Is(err, ErrTooLarge) {
		t.Errorf("large data: err = %v", err)
	}
}

func TestAppendRefusesBadInput(t *testing.T) {
	s := newStore(t)
	for name, edit := range map[string]func(*Draft){
		"kind":            func(d *Draft) { d.Kind = "../x" },
		"body not UTF-8":  func(d *Draft) { d.Body = "a\xffb" },
		"data not JSON":   func(d *Draft) { d.Data = json.RawMessage(`{`) },
		"no sender role":  func(d *Draft) { d.From = Party{} },
		"no target role":  func(d *Draft) { d.To.Role = "" },
		"unknown role":    func(d *Draft) { d.To.Role = "boss" },
		"state, no task":  func(d *Draft) { d.State = StateDone },
		"unknown state":   func(d *Draft) { d.Task, d.State = Self, "asleep" },
		"new, not sent":   func(d *Draft) { d.Task, d.State = Self, StateAccepted },
		"new, no state":   func(d *Draft) { d.Task = Self },
		"sent twice":      func(d *Draft) { d.Task, d.State = linkA, StateSent },
		"long key":        func(d *Draft) { d.Key = strings.Repeat("k", maxKey+1) },
		"key of a mark":   func(d *Draft) { d.Key = "read:" + linkA },
		"mark of nothing": func(d *Draft) { d.Kind = KindRead },
	} {
		d := message("x")
		edit(&d)
		if _, err := s.Append(d, nil); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
	if st := mustState(t, s); len(st.Records) != 0 {
		t.Errorf("stored %d records", len(st.Records))
	}
}

func TestIDsCannotLeaveTheMailbox(t *testing.T) {
	s := newStore(t)
	for _, id := range []string{
		"../../etc/passwd", "..", "/etc/passwd0000", "a/b0000000000000", `a\b0000000000000`,
		"ABCDEFGHIJKLMNOP", "short", "0123456789abcdef0", "0123456789abcde\n", "0123456789abcdef\n", "０123456789abcdef",
	} {
		if ValidID(id) {
			t.Errorf("%q is accepted", id)
		}
		for name, edit := range map[string]func(*Draft){
			"link":     func(d *Draft) { d.Link = id },
			"task":     func(d *Draft) { d.Task = id },
			"reply_to": func(d *Draft) { d.ReplyTo = id },
			"from":     func(d *Draft) { d.From.ID = id },
			"to":       func(d *Draft) { d.To.ID = id },
		} {
			d := message("x")
			edit(&d)
			if _, err := s.Append(d, nil); !errors.Is(err, ErrInvalid) {
				t.Errorf("%s %q: err = %v", name, id, err)
			}
		}
		if err := s.Ack(id, implementer.ID); !errors.Is(err, ErrInvalid) {
			t.Errorf("ack %q: err = %v", id, err)
		}
		for _, q := range []Query{{To: id}, {Link: id}, {Task: id}} {
			if _, err := s.List(q); !errors.Is(err, ErrInvalid) {
				t.Errorf("list %+v: err = %v", q, err)
			}
		}
	}
	seen := map[string]bool{}
	for range 1000 {
		id := NewID()
		if !ValidID(id) || seen[id] {
			t.Fatalf("bad new ID %q", id)
		}
		seen[id] = true
	}
}
