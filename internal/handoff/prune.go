package handoff

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"syscall"
	"time"
)

// maxBatch is the number of files removed in one step, so that their list stays
// far below maxFile. It is lowered in tests.
var maxBatch = 10000

// Plan is what a prune removes.
type Plan struct {
	Before  time.Time `json:"before"`
	Records []Record  `json:"records"` // in sequence order
	// Unread is how many of them their receiver has not marked as read. They
	// belong to tasks that are over.
	Unread int `json:"unread"`
}

// PrunePlan returns what a prune of records older than before would remove. It
// changes nothing.
//
// Removed are finished tasks, and plain messages that were read or had no
// receiver. Of a task that is done, the record that sent it and the one that ended
// it stay, with their read marks: they prove that the design version was used, so
// that it is not sent and built a second time. A task or thread goes in one step, once its
// newest record is old enough, except one of more than 10000 records, which
// could not be removed in one step. Kept are tasks in progress, unread messages,
// damaged files, and every other kind of record (links, designs).
func (s *Store) PrunePlan(before time.Time) (Plan, error) {
	st, err := s.State()
	if err != nil {
		return Plan{}, err
	}
	return st.prunePlan(before), nil
}

// Prune removes exactly the records of plan. If the log has changed so that the
// plan is no longer right, it removes nothing and returns ErrConflict.
//
// A large plan is worked off in steps of whole tasks and threads. After an error
// or a crash the steps not begun are simply still in the log; a new plan lists
// them.
func (s *Store) Prune(plan Plan) error {
	if ok, err := s.exists(); err != nil || !ok && len(plan.Records) == 0 {
		return err
	}
	return s.exclusive(func(project) error {
		st, err := s.current()
		if err != nil {
			return err
		}
		now := st.prunePlan(plan.Before)
		sameID := func(a, b Record) bool { return a.ID == b.ID }
		if !slices.EqualFunc(now.Records, plan.Records, sameID) {
			return fmt.Errorf("%w: the records to remove have changed", ErrConflict)
		}
		if len(now.Records) == 0 {
			return nil
		}
		// The sequence must outlive the files it was worked out from.
		last, err := s.lastSeq(st)
		if err != nil {
			return err
		}
		if err := s.writeFile(s.path("seq"), []byte(strconv.FormatUint(last, 10)+"\n")); err != nil {
			return err
		}
		var names []string
		groups := st.pruneGroups(plan.Before)
		for i, group := range groups {
			for _, r := range group {
				names = append(names, r.logName())
			}
			if i+1 < len(groups) && len(names)+len(groups[i+1]) <= maxBatch {
				continue
			}
			data, err := encode(names)
			if err != nil {
				return err
			}
			// From here on these records are gone for every reader, also if
			// this process dies before the last file is removed.
			if err := s.writeFile(s.path("pruning"), data); err != nil {
				return err
			}
			if err := s.finishPrune(); err != nil {
				return err
			}
			names = nil
		}
		return nil
	})
}

// pendingPrune returns the file names of a prune that has not finished.
func (s *Store) pendingPrune() ([]string, error) {
	data, err := readPrivate(s.path("pruning"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	if json.Unmarshal(data, &names) != nil {
		return nil, fmt.Errorf("%w: %s", ErrDamaged, s.path("pruning"))
	}
	for _, name := range names {
		if _, ok := parseName(name); !ok { // it becomes a path
			return nil, fmt.Errorf("%w: %s", ErrDamaged, s.path("pruning"))
		}
	}
	return names, nil
}

// finishPrune removes the files of a pending prune. The caller holds the lock.
func (s *Store) finishPrune() error {
	names, err := s.pendingPrune()
	if err != nil || names == nil {
		return err
	}
	// The list must be on disk before the first file goes. The process that
	// wrote it may have died or failed before that.
	if err := s.syncDir(s.dir); err != nil {
		return err
	}
	for _, name := range names {
		if err := syscall.Unlink(s.path("log", name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("remove record: %w", err)
		}
	}
	if err := s.syncDir(s.path("log")); err != nil {
		return err
	}
	if err := os.Remove(s.path("pruning")); err != nil {
		return err
	}
	return s.syncDir(s.dir)
}

func (s *State) prunePlan(before time.Time) Plan {
	plan := Plan{Before: before, Records: slices.Concat(s.pruneGroups(before)...)}
	slices.SortFunc(plan.Records, func(a, b Record) int { return cmp.Compare(a.Seq, b.Seq) })
	if plan.Records == nil {
		plan.Records = []Record{}
	}
	unread := map[string]bool{}
	for _, r := range s.AllUnread() {
		unread[r.ID] = true
	}
	for _, r := range plan.Records {
		if unread[r.ID] {
			plan.Unread++
		}
	}
	return plan
}

// pruneGroups returns the records to remove, grouped by what must go in one
// step.
func (s *State) pruneGroups(before time.Time) [][]Record {
	// Records that must go together form a group, named by one of its IDs.
	parent := map[string]string{}
	root := func(id string) string {
		for parent[id] != "" {
			id = parent[id]
		}
		return id
	}
	join := func(a, b string) {
		if a, b = root(a), root(b); a != b {
			parent[a] = b
		}
	}
	threaded := func(r Record) bool {
		return r.Task != "" || r.Kind == KindMessage || r.Kind == KindRead
	}
	for _, r := range s.Records {
		if r.Task != "" {
			join(r.ID, r.Task)
		}
		// A reply to a link or design record does not hold on to the reply; a
		// reply from one keeps what it answers. A read mark always stays with its
		// target, or the target would be unread again.
		if target, ok := s.Record(r.ReplyTo); ok && (threaded(target) || r.Kind == KindRead) {
			join(r.ID, target.ID)
		}
	}
	keep := map[string]bool{}
	for _, r := range s.Records {
		var finished bool
		switch {
		case r.Task != "":
			t := s.tasks[r.Task]
			finished = t.State.Final() && !t.Damaged
		case r.Kind == KindMessage:
			finished = r.To.ID == "" || s.Read(r.ID)
		default:
			finished = r.Kind == KindRead
		}
		if !finished || !r.Time.Before(before) {
			keep[root(r.ID)] = true
		}
	}
	groups := map[string][]Record{}
	var order []string
	for _, r := range s.Records {
		id := root(r.ID)
		if keep[id] || s.provesUse(r) {
			continue
		}
		if groups[id] == nil {
			order = append(order, id)
		}
		groups[id] = append(groups[id], r)
	}
	var out [][]Record
	for _, id := range order {
		if len(groups[id]) <= maxBatch {
			out = append(out, groups[id])
		}
	}
	return out
}

// provesUse reports whether r says that a design version was sent and the task is
// done, or is the read mark of such a record.
func (s *State) provesUse(r Record) bool {
	if target, ok := s.Record(r.ReplyTo); ok && r.Kind == KindRead {
		r = target
	}
	t := s.tasks[r.Task]
	return t != nil && t.State == StateDone && (r.ID == t.ID || r.State == StateDone)
}
