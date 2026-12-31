package handoffcli

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
)

const (
	// defaultWait ends before the two minutes after which an agent's shell tool
	// commonly kills a command.
	defaultWait = 90 * time.Second
	// maxWait is far from where adding to a time overflows.
	maxWait = 24 * time.Hour
	// waitStep is the time between two looks at the log.
	waitStep = 500 * time.Millisecond
)

// valueOption takes one option with a value out of args. What is left is for
// options.
func valueOption(args []string, name string) (rest []string, value string, set bool, err error) {
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--":
			return append(rest, args[i:]...), value, set, nil
		case name:
			if set {
				return nil, "", false, Invalid("%s is given twice", name)
			}
			if i++; i == len(args) {
				return nil, "", false, Invalid("%s needs a value", name)
			}
			value, set = args[i], true
		default:
			rest = append(rest, args[i])
		}
	}
	return rest, value, set, nil
}

// waitingInfo is a task that the caller can accept.
type waitingInfo struct {
	sentInfo
	Designer handoff.Party `json:"designer"`
}

// blocked says why nothing can be sent to the peer over this link, or "".
func (s scene) blocked(l handoff.Link, peer handoff.Party) string {
	if why := l.Reason(s.server); why != "" {
		return why
	}
	if s.gone(peer) {
		return "session " + s.name(peer) + " has ended"
	}
	return ""
}

// timeoutOption takes --timeout out of args.
func timeoutOption(args []string) (rest []string, timeout time.Duration, err error) {
	rest, value, set, err := valueOption(args, "--timeout")
	if err != nil || !set {
		return rest, defaultWait, err
	}
	if timeout, err = time.ParseDuration(value); err != nil || timeout < 0 || timeout > maxWait {
		return nil, 0, Invalid("--timeout needs a time such as 90s or 10m, at most 24h, not %q", value)
	}
	return rest, timeout, nil
}

func runTaskWait(in invocation) (result, error) {
	if err := noEmpty(in.args); err != nil {
		return result{}, err
	}
	args, timeout, err := timeoutOption(in.args)
	if err != nil {
		return result{}, err
	}
	if args, _, err = options(args); err != nil {
		return result{}, err
	}
	if len(args) > 1 {
		return result{}, Invalid("unexpected argument %q", args[1])
	}
	who, err := claimedActor(in.ctx)
	if err != nil {
		return result{}, err
	}
	if who.user {
		return result{}, Refused("only an implementer session can wait for a task")
	}
	if len(args) == 1 {
		return waitForAnswer(in, who, args[0], timeout)
	}
	return waitForTasks(in, who, timeout)
}

// pollGrace is what a look may take beyond the timeout. A look with the timeout 0
// needs some time too.
const pollGrace = time.Second

// poll returns the state in which ready said yes, or the error of ready. It writes
// nothing. After the timeout, late says why nothing came.
//
// It looks at the state and not at arrivals, so nothing can come unseen between
// two looks. The whole log is only read again when something was added to it.
func poll(ctx context.Context, store *handoff.Store, timeout time.Duration, ready func(*handoff.State) (bool, error), late func(*handoff.State) string) (*handoff.State, error) {
	type answer struct {
		st  *handoff.State
		err error
	}
	done := make(chan answer, 1)
	// Aside, since a look can itself wait for the lock of the mailbox.
	go func() {
		st, err := pollNow(ctx, store, timeout, ready, late)
		done <- answer{st, err}
	}()
	limit := time.NewTimer(timeout + pollGrace)
	defer limit.Stop()
	select {
	case a := <-done:
		return a.st, a.err
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-limit.C:
		return nil, TimedOut("nothing arrived within %s; the last look at the mailbox did not end, as when another process holds its lock", timeout)
	}
}

func pollNow(ctx context.Context, store *handoff.Store, timeout time.Duration, ready func(*handoff.State) (bool, error), late func(*handoff.State) string) (*handoff.State, error) {
	deadline := time.Now().Add(timeout)
	var st *handoff.State
	var seen uint64 // the highest sequence in st
	for {
		// It may be turned off meanwhile, and then nothing arrives any more.
		if on, err := store.Enabled(); err != nil {
			return nil, err
		} else if !on {
			return nil, handoff.ErrNotEnabled
		}
		news := st == nil
		if !news {
			page, err := store.List(handoff.Query{After: seen, Limit: 1})
			if err != nil {
				return nil, err
			}
			news = len(page.Records)+len(page.Damaged) > 0
		}
		if news {
			var err error
			if st, err = store.State(); err != nil {
				return nil, err
			}
			for _, r := range st.Records {
				seen = max(seen, r.Seq)
			}
			for _, d := range st.Damaged {
				seen = max(seen, d.Seq)
			}
			if ok, err := ready(st); ok || err != nil {
				return st, err
			}
		}
		left := time.Until(deadline)
		if left <= 0 {
			return nil, TimedOut("nothing arrived within %s%s", timeout, late(st))
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(min(left, waitStep)):
		}
	}
}

// waitForTasks waits until the session can accept a task, and returns all that it
// can. They are returned again until they are accepted or rejected. A task that
// accept would refuse is not returned, or an agent would ask for it for ever:
//   - One whose link does not deliver may become acceptable, so the wait goes on.
//   - One that is stuck needs the user. If nothing else is left, that is an error.
func waitForTasks(in invocation, who actor, timeout time.Duration) (result, error) {
	self := who.caller.Instance
	mine := func(l handoff.Link) bool { return self != "" && l.Implementer.ID == self }
	// Written by ready and late, and read here only after they have ended.
	var now scene
	var found []waitingInfo
	var held string
	st, err := poll(in.ctx, in.store, timeout, func(st *handoff.State) (bool, error) {
		if err := genuine(in.ctx, st, who.caller); err != nil {
			return false, err
		}
		found, held = nil, ""
		tasks, stuck := st.Waiting(self)
		if len(tasks) > 0 {
			var err error
			if now, err = look(in.ctx); err != nil {
				return false, err
			}
		}
		for _, t := range tasks {
			l, err := st.Link(t.Link)
			if err != nil {
				return false, err
			}
			if why := now.blocked(l, t.Designer); why != "" {
				held += fmt.Sprintf("; task %s waits, but cannot be accepted over link %s: %s", t.ID, l.ID, why)
				continue
			}
			version, err := st.TaskVersion(t.ID)
			if err != nil {
				return false, err
			}
			found = append(found, waitingInfo{sentInfo{t.ID, t.State, t.Link, version, t.Assignee}, t.Designer})
		}
		if len(found) > 0 {
			return true, nil
		}
		var why []string
		for _, err := range stuck {
			why = append(why, err.Error())
		}
		if len(why) > 0 && held == "" {
			return false, Storage("%s", strings.Join(why, "; "))
		}
		for _, w := range why {
			held += "; " + w
		}
		if !slices.ContainsFunc(st.Links(), func(l handoff.Link) bool { return !l.Closed && mine(l) }) {
			if err := lostID(st, who.caller); err != nil {
				return false, err
			}
			return false, Refused("session %s is not the implementer of an open link: nothing can arrive", who.caller.Name)
		}
		return false, nil
	}, func(st *handoff.State) string { return held + whyNone(st, mine) })
	if err != nil || st == nil {
		return result{}, err
	}
	return result{
		data: map[string]any{"tasks": found},
		text: func(w io.Writer) {
			for _, t := range found {
				fmt.Fprintf(w, "Task %s from %s is waiting. Read it with: claude-dashboard handoff task show %s\n", t.ID, cell(now.name(t.Designer)), t.ID)
			}
		},
	}, nil
}

// waitForAnswer waits until a task of the session neither waits for an answer or a
// review nor is blocked: it can go on, or it is over.
func waitForAnswer(in invocation, who actor, id string, timeout time.Duration) (result, error) {
	st, err := poll(in.ctx, in.store, timeout, func(st *handoff.State) (bool, error) {
		if err := genuine(in.ctx, st, who.caller); err != nil {
			return false, err
		}
		if _, err := st.TaskVersion(id); err != nil {
			return false, err
		}
		t, _ := st.Task(id)
		if who.caller.Instance == "" || t.Assignee.ID != who.caller.Instance {
			if err := lostID(st, who.caller); err != nil {
				return false, err
			}
			return false, Refused("session %s is not the implementer of task %s", who.caller.Name, id)
		}
		if t.Damaged {
			return false, fmt.Errorf("%w: task %s accepts no records", handoff.ErrDamaged, id)
		}
		if !t.State.Waits() {
			return true, nil
		}
		if l, err := st.Link(t.Link); err != nil {
			return false, err
		} else if l.Closed && t.State != handoff.StateSubmitted { // an approval needs no link
			return false, Refused("task %s is %s, and link %s is closed: no answer can arrive", id, t.State, l.ID)
		}
		return false, nil
	}, func(st *handoff.State) string {
		t, _ := st.Task(id)
		text := fmt.Sprintf("; task %s is still %s", id, t.State)
		if l, err := st.Link(t.Link); err == nil && l.Reason(l.Server) != "" {
			text += "; link " + l.ID + " delivers nothing: " + l.Reason(l.Server)
		}
		return text
	})
	if err != nil {
		return result{}, err
	}
	t, _ := st.Task(id)
	replies := st.Replies(id)
	res, err := answeredIn(st, t, func(w io.Writer, _ *handoff.State) {
		fmt.Fprintf(w, "Task %s is %s.\n", id, t.State)
		for _, r := range replies {
			title := "The designer sent"
			switch r.Kind {
			case handoff.KindTaskAnswer:
				title = "Answer to question " + r.ReplyTo
			case handoff.KindTaskResolve:
				title = "The blocker was resolved"
			case handoff.KindTaskChanges:
				title = "Changes requested for result " + r.ReplyTo
			}
			writeQuoted(w, title, r.Text)
		}
		writeNeedsStart(w, t)
		fmt.Fprintf(w, "All about the task: claude-dashboard handoff task show %s\n", id)
	})
	if err != nil {
		return result{}, err
	}
	res.data.(map[string]any)["replies"] = list(replies)
	return res, nil
}

// writeNeedsStart tells a new implementer how to take over after a change request.
func writeNeedsStart(w io.Writer, t handoff.Task) {
	if t.State == handoff.StateChangesRequested && t.NeedsStart() {
		fmt.Fprintf(w, "Its new implementer has not started yet. It does that in its own checkout with: claude-dashboard handoff task accept %s\n", t.ID)
	}
}

// whyNone names what may keep records from a session: those of its links that
// deliver nothing, and damaged tasks.
func whyNone(st *handoff.State, mine func(handoff.Link) bool) string {
	var b strings.Builder
	open := map[string]bool{}
	for _, l := range st.Links() {
		if l.Closed || !mine(l) {
			continue
		}
		open[l.ID] = true
		// The session is alive, so the server is the one it was linked on.
		if why := l.Reason(l.Server); why != "" {
			fmt.Fprintf(&b, "; link %s delivers nothing: %s", l.ID, why)
		}
	}
	damaged := map[string]bool{}
	for _, d := range st.Damaged {
		if d.Task != "" && open[d.Link] && !damaged[d.Task] {
			damaged[d.Task] = true
			fmt.Fprintf(&b, "; task %s is damaged and cannot be used", d.Task)
		}
	}
	return b.String()
}

// taskDetail is a task with its history.
type taskDetail struct {
	sentInfo
	Designer handoff.Party   `json:"designer"`
	Damaged  bool            `json:"damaged"`
	Reason   string          `json:"reason,omitempty"` // why it was rejected
	Events   []handoff.Event `json:"events"`

	// Oldest first.
	Progress  []handoff.Progress `json:"progress"`
	Questions []handoff.Question `json:"questions"`
	Blockers  []handoff.Blocker  `json:"blockers"`
}

// list makes a missing list an empty one in JSON.
func list[T any](l []T) []T {
	if l == nil {
		return []T{}
	}
	return l
}

// writeQuoted prints a text of a session with each line marked, so that it cannot
// pass for output of this program.
func writeQuoted(w io.Writer, title, text string) {
	fmt.Fprintf(w, "%s:\n", title)
	for line := range strings.Lines(Visible(text)) {
		fmt.Fprintf(w, "| %s\n", strings.TrimSuffix(line, "\n"))
	}
}

// oneTask reads the task ID that is the only argument of a command.
func oneTask(args []string) (string, error) {
	args, _, err := options(args)
	if err != nil {
		return "", err
	}
	if len(args) != 1 {
		return "", Invalid("name one task by its ID")
	}
	return args[0], noEmpty(args)
}

// runTaskAnswer is given the question, which tells the task.
func runTaskAnswer(in invocation) (result, error) {
	args, _, err := options(in.args)
	if err != nil {
		return result{}, err
	}
	if len(args) != 1 {
		return result{}, Invalid("name one question by its ID: see \"handoff task show\"")
	}
	if err := noEmpty(args); err != nil {
		return result{}, err
	}
	st, err := in.store.State()
	if err != nil {
		return result{}, err
	}
	question := args[0]
	task, err := st.QuestionTask(question)
	if err != nil {
		return result{}, err
	}
	in.args = []string{task}
	return tell(in, handoff.RoleDesigner, func(_, server string, by handoff.Party, body string) (handoff.Task, error) {
		return in.store.AnswerQuestion(question, server, by, body)
	}, "The answer")
}

func runTaskShow(in invocation) (result, error) {
	id, err := oneTask(in.args)
	if err != nil {
		return result{}, err
	}
	st, err := in.store.State()
	if err != nil {
		return result{}, err
	}
	version, err := st.TaskVersion(id)
	if err != nil {
		return result{}, err
	}
	t, _ := st.Task(id)
	p, err := st.PreviewDesign(version, t.Assignee)
	if err != nil {
		return result{}, fmt.Errorf("task %s: %w", id, err)
	}
	data := map[string]any{
		"task":            taskDetail{sentInfo{t.ID, t.State, t.Link, version, t.Assignee}, t.Designer, t.Damaged, st.Rejection(id), t.Events, list(st.Progress(id)), list(st.Questions(id)), list(st.Blockers(id))},
		"version":         p.Version,
		"newest":          p.Newest,
		"condition_count": len(p.Version.Conditions),
		"pruned":          t.Pruned,
	}
	if start, ok := st.TaskStart(id); ok {
		data["start"] = start
	}
	sessions := taskSessions(in.ctx, st, t)
	if sessions != nil {
		sessionData(data, sessions)
	}
	if c, ok := st.Cancellation(id); ok {
		data["cancellation"] = c
	}
	results := st.Results(id)
	data["results"] = list(results)
	changes, approved := st.ChangeRequests(id), st.Approved(id)
	data["change_requests"], data["approved"] = list(changes), approved
	var outdated *handoff.DesignDiff
	var unknown error
	if !t.State.Final() {
		outdated, unknown = st.Outdated(version)
	}
	data["outdated"] = outdated
	if unknown != nil {
		data["outdated_unknown"] = unknown.Error()
	}
	return result{
		data: data,
		text: func(w io.Writer) {
			fmt.Fprintf(w, "Task %s is %s, from %s to %s over link %s\n", t.ID, t.State, cell(t.Designer.Name), cell(t.Assignee.Name), t.Link)
			if t.Damaged {
				fmt.Fprintln(w, "One of its records is damaged: this is the last known state, and it accepts no records.")
			}
			writeRecovery(w, t, sessions)
			writeNeedsStart(w, t)
			writeCancellation(w, st, id)
			if t.Pruned {
				fmt.Fprintln(w, prunedNote)
			}
			if why := st.Rejection(id); why != "" {
				writeQuoted(w, "Reason", why)
			}
			writeStart(w, st, id)
			if all := st.Progress(id); len(all) > 0 {
				last := all[len(all)-1]
				fmt.Fprintf(w, "Progress, report %d of %s: %s\n", len(all), last.Time.Local().Format(time.DateTime), cell(last.Step))
				writeQuoted(w, "Left", last.Left)
			}
			for _, q := range st.Questions(id) {
				writeQuoted(w, "Question "+q.ID, q.Text)
				if q.Answer == nil {
					fmt.Fprintln(w, "No answer yet.")
				} else {
					writeQuoted(w, "Answer", q.Answer.Text)
				}
			}
			for _, b := range st.Blockers(id) {
				fmt.Fprintf(w, "Blocked at: %s\n", cell(b.Step))
				writeQuoted(w, "Needed", b.Needed)
				if b.Resolved == nil {
					fmt.Fprintln(w, "Not resolved.")
				} else {
					writeQuoted(w, "Resolved by the "+string(b.Resolved.By), b.Resolved.Text)
				}
			}
			writeResults(w, results, p.Version)
			writeReview(w, changes, approved)
			if len(results) > 0 {
				writeOutdated(w, outdated, unknown)
			}
			writeVersionHead(w, p.Version)
			if p.Newest != version {
				fmt.Fprintf(w, "There is a newer version, which is not part of this task: %s\n", p.Newest)
			}
			writeBody(w, p.Version)
		},
	}, nil
}

// answering finds out which session acts on the task, in this role or with "" in
// the one it has there, and refuses
// when the other one is not there to get what it sends. The rest is checked by the
// store under its lock.
func answering(in invocation, id string, role handoff.Role) (by handoff.Party, now scene, err error) {
	who, err := currentActor(in.ctx)
	if err != nil {
		return
	}
	if who.user {
		only := "a"
		if role != "" {
			only = "the " + string(role)
		}
		err = Refused("only %s session of task %s can do this", only, id)
		return
	}
	if now, err = look(in.ctx); err != nil {
		return
	}
	st, err := in.store.State()
	if err != nil {
		return
	}
	if err = lostID(st, who.caller); err != nil {
		return
	}
	t, _ := st.Task(id)
	if role == "" {
		role = handoff.RoleImplementer
		if who.caller.Instance == t.Designer.ID {
			role = handoff.RoleDesigner
		}
	}
	by = handoff.Party{ID: who.caller.Instance, Name: who.caller.Name, Role: role}
	self, peer := t.Assignee, t.Designer
	if role == handoff.RoleDesigner {
		self, peer = peer, self
	}
	if self.ID == by.ID && peer.ID != "" && now.gone(peer) {
		err = Refused("nothing can be sent about task %s: session %s has ended", id, peer.Name)
	}
	if err != nil && role == handoff.RoleDesigner && t.State == handoff.StateSubmitted {
		err = Refused("%v; the user can give the task to another one: claude-dashboard handoff task assign %s implementer <link>", err, id)
	}
	return
}

// readBody reads the text of a record from stdin.
func readBody(in invocation) (string, error) {
	return readText(in.ctx, func() (string, error) {
		// One byte more than fits, so that the store refuses it.
		data, err := io.ReadAll(io.LimitReader(in.stdin, handoff.MaxBody+1))
		return string(data), err
	})
}

// tell runs a command that names a task and sends the text on stdin.
func tell(in invocation, role handoff.Role, send func(id, server string, by handoff.Party, body string) (handoff.Task, error), done string) (result, error) {
	id, err := oneTask(in.args)
	if err != nil {
		return result{}, err
	}
	by, now, err := answering(in, id, role)
	if err != nil {
		return result{}, err
	}
	body, err := readBody(in)
	if err != nil {
		return result{}, err
	}
	t, err := send(id, now.server, by, body)
	if err != nil {
		return result{}, err
	}
	return answered(in, t, func(w io.Writer, _ *handoff.State) {
		peer := t.Designer
		if by.Role == handoff.RoleDesigner {
			peer = t.Assignee
		}
		fmt.Fprintf(w, "Task %s is %s. %s was sent to %s.\n", t.ID, t.State, done, cell(now.name(peer)))
	})
}

func runTaskReject(in invocation) (result, error) {
	return tell(in, handoff.RoleImplementer, in.store.RejectTask, "The reason")
}

func runTaskProgress(in invocation) (result, error) {
	return tell(in, handoff.RoleImplementer, in.store.ReportProgress, "The progress")
}

func runTaskBlock(in invocation) (result, error) {
	return tell(in, handoff.RoleImplementer, in.store.ReportBlocker, "The reason")
}

func runTaskResolve(in invocation) (result, error) {
	return tell(in, "", in.store.ResolveBlocker, "The answer")
}

func runTaskAsk(in invocation) (result, error) {
	var question string
	res, err := tell(in, handoff.RoleImplementer, func(id, server string, by handoff.Party, body string) (t handoff.Task, err error) {
		question, t, err = in.store.AskQuestion(id, server, by, body)
		return t, err
	}, "The question")
	if err != nil {
		return result{}, err
	}
	res.data.(map[string]any)["question"] = question
	sent := res.text
	res.text = func(w io.Writer) {
		sent(w)
		fmt.Fprintf(w, "The question is %s. Wait for the answer with: claude-dashboard handoff task wait %s\n", question, in.args[0])
	}
	return res, nil
}

func runTaskAccept(in invocation) (result, error) {
	if err := noEmpty(in.args); err != nil {
		return result{}, err
	}
	args, head, _, err := valueOption(in.args, "--head")
	if err != nil {
		return result{}, err
	}
	id, err := oneTask(args)
	if err != nil {
		return result{}, err
	}
	by, now, err := answering(in, id, handoff.RoleImplementer)
	if err != nil {
		return result{}, err
	}
	dir, err := os.Getwd()
	if err != nil {
		return result{}, err
	}
	t, err := in.store.AcceptTask(in.ctx, handoff.AcceptInput{Task: id, Server: now.server, By: by, Dir: dir, Head: head})
	if err != nil {
		return result{}, err
	}
	return answered(in, t, func(w io.Writer, st *handoff.State) {
		fmt.Fprintf(w, "Task %s is accepted: this session does it.\n", t.ID)
		writeStart(w, st, t.ID)
	})
}

// writeStart shows how the work on a task was started, if it was.
func writeStart(w io.Writer, st *handoff.State, task string) {
	start, ok := st.TaskStart(task)
	if !ok {
		return
	}
	fmt.Fprintf(w, "Started in %s", cell(start.Checkout))
	if start.Git != nil {
		fmt.Fprintf(w, ", on %s", cell(gitBase(*start.Git)))
	}
	fmt.Fprintln(w)
	if start.OtherBase {
		fmt.Fprintln(w, "That is not the commit the design was written on; the start here was confirmed.")
	}
	if start.Changes != nil {
		writeChanges(w, "Files that were changed before the start", *start.Changes)
	}
}

func writeChanges(w io.Writer, title string, c handoff.Changes) {
	fmt.Fprintf(w, "%s: %d\n", title, len(c.Files)+c.NotListed)
	for _, f := range c.Files {
		// The exact bytes of a name that is not UTF-8.
		name := f.Path
		if f.Raw != nil {
			name = string(f.Raw)
		}
		fmt.Fprintf(w, "  %-9s  %s", f.State, cell(name))
		if f.Kind != "" {
			fmt.Fprintf(w, " (%s)", cell(f.Kind))
		}
		fmt.Fprintln(w)
	}
	if c.NotListed > 0 {
		fmt.Fprintf(w, "  %d more were not recorded: there is no room for them\n", c.NotListed)
	}
	if c.Filters {
		fmt.Fprintln(w, "  Git filters are not run here, so a file they convert can be listed without a change.")
	}
}

// answered is the result of a command that changed a task.
func answered(in invocation, t handoff.Task, text func(io.Writer, *handoff.State)) (result, error) {
	st, err := in.store.State()
	if err != nil {
		return result{}, err
	}
	return answeredIn(st, t, text)
}

func answeredIn(st *handoff.State, t handoff.Task, text func(io.Writer, *handoff.State)) (result, error) {
	version, err := st.TaskVersion(t.ID)
	if err != nil {
		return result{}, err
	}
	data := map[string]any{"task": sentInfo{t.ID, t.State, t.Link, version, t.Assignee}}
	if start, ok := st.TaskStart(t.ID); ok {
		data["start"] = start
	}
	return result{data: data, text: func(w io.Writer) { text(w, st) }}, nil
}
