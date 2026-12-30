// Package handoff stores the messages that two sessions of one project pass to
// each other, and works out the current state from them. It knows nothing about
// tmux, the screen or the command line. docs/handoff.md holds the decisions.
//
// Open a project store by directory, then:
//
//	s, err := handoff.Open(root, dir)     // writes nothing
//	err = s.Enable()                      // creates the mailbox
//	rec, err := s.Append(draft, check)    // the only way to add a record
//	page, err := s.List(handoff.Query{})  // records after a cursor
//	st, err := s.State()                  // the fold over the whole log
//	plan, err := s.PrunePlan(cutoff)      // what Prune(plan) would remove
//
// The log is the only truth. State holds the fold: tasks with their history
// and read marks are worked out here; other kinds of record (links, designs,
// reviews) are folded by their own code from State.Records.
//
// The expected scale is a few thousand records in a project, kept there by
// pruning. Append, Ack and State read the whole log each time: about 0.2 s at
// 5,000 records of 2 KB. List reads only its page. For many questions about one
// moment, call State once.
//
// Append runs check under the project lock against the state that the record
// will be added to, so a rule tested there cannot be broken by another process
// in between. check must be quick and must not call the Store: the lock is
// held. Before check, Append itself refuses a task transition that is illegal or
// that the sender may not make, a task record over a link that is not the
// task's or by someone who has no part in it, a reply to a record of another
// link, and a read mark by anyone but the receiver. That a link exists, is
// active and joins the two parties is for check to test.
//
// To make a retry safe, give the draft a Key. A retry must carry the same
// content, so do not put a time or a fresh random ID in it. A record that
// starts a new link or task uses Self and gets its own ID for that. The key is
// forgotten when its record is pruned.
//
// Errors wrap one of the Err values in this package. They never hold body text.
package handoff
