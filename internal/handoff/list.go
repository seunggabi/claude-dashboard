package handoff

import "fmt"

// DefaultLimit is the page size when a query names none.
const DefaultLimit = 50

// Query selects records. Empty fields select everything.
type Query struct {
	After  uint64 // cursor: Page.Next of the page before, 0 to start
	Limit  int    // DefaultLimit if not positive
	To     string // instance ID of the receiver
	Link   string
	Task   string
	Kind   string
	Unread bool // only records that the receiver has not marked as read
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
// between two calls appear on a later page, and none is passed over.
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
	records, damaged, err := s.view(q.After)
	if err != nil {
		return Page{}, err
	}
	page := Page{Records: []Record{}, Next: q.After}
	read := map[string]bool{}
	for _, r := range records {
		page.Next = r.Seq
		if r.Kind == KindRead {
			read[r.ReplyTo] = true // always after the record it marks
		}
	}
	for _, d := range damaged {
		page.Next = max(page.Next, d.Seq)
	}
	for _, r := range records {
		if q.To != "" && r.To.ID != q.To || q.Link != "" && r.Link != q.Link ||
			q.Task != "" && r.Task != q.Task || q.Kind != "" && r.Kind != q.Kind ||
			q.Unread && (read[r.ID] || r.Kind == KindRead) {
			continue
		}
		if len(page.Records) == q.Limit {
			page.Next, page.More = page.Records[q.Limit-1].Seq, true
			break
		}
		page.Records = append(page.Records, r)
	}
	for _, d := range damaged {
		if d.Seq <= page.Next && (q.Link == "" || d.Link == q.Link) && (q.Task == "" || d.Task == q.Task) {
			page.Damaged = append(page.Damaged, d)
		}
	}
	return page, nil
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
