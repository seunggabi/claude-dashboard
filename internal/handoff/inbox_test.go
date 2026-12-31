package handoff

import (
	"slices"
	"testing"
)

func recordIDs(records []Record) []string {
	out := make([]string, len(records))
	for i, r := range records {
		out[i] = r.ID
	}
	return out
}

// Records and damaged files that are added between two pages move nothing past
// the reader.
func TestPageOfUnread(t *testing.T) {
	a, b := NewID(), NewID()
	record := func(seq uint64, to string) Record {
		return Record{ID: NewID(), Seq: seq, Draft: Draft{Kind: KindMessage, To: Party{ID: to, Role: RoleDesigner}}}
	}
	records := []Record{record(1, a), record(2, b), record(4, a), record(6, a), record(8, "")}
	damaged := []Damaged{{File: "x"}, {ID: NewID(), Seq: 3}, {ID: NewID(), Seq: 5}, {ID: NewID(), Seq: 7}}
	st := fold(records, damaged)

	if got := recordIDs(st.AllUnread()); !slices.Equal(got, recordIDs(records[:4])) {
		t.Errorf("all: %v", got)
	}
	if got := st.Unread(""); got != nil {
		t.Errorf("without a receiver: %v", got)
	}

	first := st.Page(st.Unread(a), 0, 2)
	if !first.More || first.Next != 4 || !slices.Equal(recordIDs(first.Records), []string{records[0].ID, records[2].ID}) || len(first.Damaged) != 2 {
		t.Fatalf("first page: %+v", first)
	}
	records = append(records, record(9, a))
	st = fold(records, damaged)
	second := st.Page(st.Unread(a), first.Next, 2)
	if second.More || second.Next != 9 || !slices.Equal(recordIDs(second.Records), []string{records[3].ID, records[5].ID}) || len(second.Damaged) != 2 {
		t.Fatalf("second page: %+v", second)
	}
	if last := st.Page(st.Unread(a), second.Next, 2); last.More || last.Next != 9 || len(last.Records)+len(last.Damaged) != 0 {
		t.Errorf("last page: %+v", last)
	}
}
