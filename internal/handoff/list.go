package handoff

import (
	"cmp"
	"fmt"
	"slices"
)

// DefaultLimit is the page size when a query names none.
const DefaultLimit = 50

// Query selects records. Empty fields select everything.
type Query struct {
	After uint64 // cursor: Page.Next of the page before, 0 to start
	Limit int    // DefaultLimit if not positive
	To    string // instance ID of the receiver
	Link  string
	Task  string
	Kind  string
}

// Page is one part of a listing.
type Page struct {
	Records []Record `json:"records"`
	// Damaged lists the unusable files in this part of the log. The receiver
	// and kind of such a file are not known, so it is listed for every one.
	Damaged []Damaged `json:"damaged,omitempty"`
	Next    uint64    `json:"next"` // cursor for the next page
	More    bool      `json:"more"` // more records match right now
}

// List returns the next records after a cursor, oldest first. It changes
// nothing; in particular it does not mark anything as read. Records added
// between two calls appear on a later page, and none is passed over. It reads
// only up to the end of the page. For unread records see State.Unread.
func (s *Store) List(q Query) (Page, error) {
	for _, f := range []struct{ what, id string }{{"receiver", q.To}, {"link", q.Link}, {"task", q.Task}} {
		if f.id != "" {
			if err := checkID(f.what, f.id); err != nil {
				return Page{}, err
			}
		}
	}
	if q.Limit <= 0 {
		q.Limit = DefaultLimit
	}
	page := Page{Records: []Record{}, Next: q.After}
	err := s.view(func() error {
		return s.scan(q.After, func(r *Record, d *Damaged) bool {
			if d != nil {
				page.Next = max(page.Next, d.Seq)
				if (q.Link == "" || d.Link == q.Link) && (q.Task == "" || d.Task == q.Task) {
					page.Damaged = append(page.Damaged, *d)
				}
				return true
			}
			if q.To != "" && r.To.ID != q.To || q.Link != "" && r.Link != q.Link ||
				q.Task != "" && r.Task != q.Task || q.Kind != "" && r.Kind != q.Kind {
				page.Next = r.Seq
				return true
			}
			// One more match than fits tells that there is another page. What
			// was passed on the way to it need not be read again.
			if len(page.Records) == q.Limit {
				page.More = true
				return false
			}
			page.Records = append(page.Records, *r)
			page.Next = r.Seq
			return true
		})
	})
	if err != nil {
		return Page{}, err
	}
	return page, nil
}

// AllUnread returns what Unread gives for every receiver, in sequence order.
func (s *State) AllUnread() []Record {
	var out []Record
	seen := map[string]bool{}
	for _, r := range s.Records {
		if r.To.ID != "" && !seen[r.To.ID] {
			seen[r.To.ID] = true
			out = append(out, s.Unread(r.To.ID)...)
		}
	}
	slices.SortFunc(out, func(a, b Record) int { return cmp.Compare(a.Seq, b.Seq) })
	return out
}

// Page returns the part of records, which are in sequence order, that follows a
// cursor. The cursor for the next page is the last sequence on this one, so what
// is added later, or read meanwhile, moves nothing past the reader. Damaged files
// are listed as in Store.List; those without a sequence are on the first page.
func (s *State) Page(records []Record, after uint64, limit int) Page {
	if limit <= 0 {
		limit = DefaultLimit
	}
	page := Page{Records: []Record{}, Next: after}
	for _, r := range records {
		if r.Seq <= after {
			continue
		}
		if len(page.Records) == limit {
			page.More = true
			break
		}
		page.Records = append(page.Records, r)
		page.Next = r.Seq
	}
	last := page.Next
	for _, d := range s.Damaged {
		if d.Seq == 0 && after == 0 || d.Seq > after && (!page.More || d.Seq <= last) {
			page.Damaged = append(page.Damaged, d)
			page.Next = max(page.Next, d.Seq)
		}
	}
	return page
}

// Ack marks a record as read by the session with this instance ID. Only the
// receiver of the record can do that. Doing it again changes nothing.
func (s *Store) Ack(id, instance string) error {
	st, err := s.State()
	if err != nil {
		return err
	}
	target, err := st.lookup(id)
	if err != nil {
		return err
	}
	if target.To.ID == "" || target.To.ID != instance {
		return fmt.Errorf("%w: only the receiver can mark record %s as read", ErrRefused, id)
	}
	// The task is left out: a read mark is not part of a task's history. The
	// key makes the second mark return the first.
	_, err = s.Append(Draft{Key: readKey + id, Kind: KindRead, Link: target.Link, From: target.To, ReplyTo: id}, nil)
	return err
}
