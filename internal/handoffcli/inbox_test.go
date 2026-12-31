package handoffcli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
)

type inboxReply struct {
	Records []recordInfo      `json:"records"`
	Damaged []handoff.Damaged `json:"damaged"`
	Next    uint64            `json:"next"`
	More    bool              `json:"more"`
}

type recordReply struct {
	Record handoff.Record `json:"record"`
	Read   bool           `json:"read"`
}

func listIDs(records []recordInfo) []string {
	out := make([]string, len(records))
	for i, r := range records {
		out[i] = r.ID
	}
	return out
}

// message sends a plain message over the link as one of its sessions.
func message(t *testing.T, link string, role handoff.Role, replyTo, body string) handoff.Record {
	t.Helper()
	store := projectStore(t)
	st, err := store.State()
	if err != nil {
		t.Fatal(err)
	}
	l, err := st.Link(link)
	if err != nil {
		t.Fatal(err)
	}
	from, to := l.Designer, l.Implementer
	if role == handoff.RoleImplementer {
		from, to = to, from
	}
	r, err := store.Append(handoff.Draft{Kind: handoff.KindMessage, Link: link, From: from, To: to, ReplyTo: replyTo, Body: body}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestInboxOfEachCaller(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	s.session("other", "claude", repo)
	s.as("other", func() { // it has no instance ID yet
		if got := must[inboxReply](t, "inbox", "list"); len(got.Records) != 0 {
			t.Errorf("got %+v", got)
		}
		refuse(t, 4, "no open link", "inbox", "wait")
	})
	second := must[linkReply](t, "link", "create", "design", "other").Link
	toImpl := message(t, l.ID, handoff.RoleDesigner, "", "one\x1b[1m\ntwo")
	toOther := message(t, second.ID, handoff.RoleDesigner, "", "other")
	toDesign := message(t, l.ID, handoff.RoleImplementer, toImpl.ID, "back")

	size := logSize(t)
	for session, want := range map[string][]string{
		"": {toImpl.ID, toOther.ID, toDesign.ID}, "impl": {toImpl.ID}, "other": {toOther.ID}, "design": {toDesign.ID},
	} {
		s.as(session, func() {
			for range 2 { // listing marks nothing
				if got := must[inboxReply](t, "inbox", "list"); !slices.Equal(listIDs(got.Records), want) || got.More {
					t.Errorf("%q: got %+v, want %v", session, got, want)
				}
			}
		})
	}
	s.as("impl", func() {
		if got := must[recordReply](t, "inbox", "show", toImpl.ID); got.Record.Body != toImpl.Body || got.Read {
			t.Errorf("got %+v", got)
		}
		text := plain(t, "inbox", "show", toImpl.ID)
		if !strings.Contains(text, "from designer design to implementer impl") || !strings.Contains(text, "Text:\n| one\\x1b[1m\n| two\n") || strings.Contains(text, "\x1b") {
			t.Errorf("got %q", text)
		}
		refuse(t, 4, "was not sent to session impl", "inbox", "show", toOther.ID)
		refuse(t, 4, "was not sent to session impl", "inbox", "show", toDesign.ID)
	})
	must[recordReply](t, "inbox", "show", toOther.ID)
	if n := logSize(t); n != size {
		t.Errorf("reading wrote %d records", n-size)
	}

	refuse(t, 4, "only the receiver", "inbox", "ack", toImpl.ID)
	s.as("design", func() { refuse(t, 4, "only the receiver", "inbox", "ack", toImpl.ID) })
	must[linkReply](t, "link", "pause", l.ID)
	s.as("impl", func() {
		for range 2 {
			must[struct{}](t, "inbox", "ack", toImpl.ID)
		}
		if n := logSize(t); n != size+2 { // the pause and one mark
			t.Errorf("%d records were written", n-size)
		}
		if got := must[inboxReply](t, "inbox", "list"); len(got.Records) != 0 {
			t.Errorf("got %+v", got)
		}
		if got := must[recordReply](t, "inbox", "show", toImpl.ID); !got.Read {
			t.Error("it is not marked as read")
		}
		refuse(t, 3, "paused by the user", "inbox", "wait", "--timeout", "0s")
	})
	must[linkReply](t, "link", "close", l.ID)
	s.as("impl", func() { refuse(t, 4, "no open link", "inbox", "wait") })
	must[linkReply](t, "link", "close", second.ID)
	s.as("design", func() { // what came before the end can still be read and marked
		if got := must[inboxReply](t, "inbox", "wait"); !slices.Equal(listIDs(got.Records), []string{toDesign.ID}) {
			t.Errorf("got %+v", got)
		}
		must[struct{}](t, "inbox", "ack", toDesign.ID)
	})

	// An agent without a session is nobody.
	startedBy = func() (string, error) { return "codex", nil }
	for _, args := range [][]string{{"inbox", "list"}, {"inbox", "show", toImpl.ID}, {"inbox", "ack", toImpl.ID}, {"inbox", "wait"}} {
		refuse(t, 4, "started by codex", args...)
	}
}

func TestInboxPagesWhileRecordsArrive(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	const n = 24
	sent := make(chan []string)
	store := projectStore(t)
	st, err := store.State()
	if err != nil {
		t.Fatal(err)
	}
	link, err := st.Link(l.ID)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		var ids []string
		for i := range n {
			r, err := store.Append(handoff.Draft{Kind: handoff.KindMessage, Link: l.ID, From: link.Designer, To: link.Implementer, Body: fmt.Sprint(i)}, nil)
			if err != nil {
				t.Error(err)
				break
			}
			ids = append(ids, r.ID)
		}
		sent <- ids
	}()
	var got, want []string
	s.as("impl", func() {
		after := "0"
		for deadline := time.Now().Add(20 * time.Second); len(got) < n && time.Now().Before(deadline); {
			page := must[inboxReply](t, "inbox", "list", "--limit", "3", "--after", after)
			if len(page.Records) > 3 {
				t.Fatalf("%d records on a page of 3", len(page.Records))
			}
			for i, id := range listIDs(page.Records) {
				got = append(got, id)
				if i == 0 { // marking moves nothing past the reader
					must[struct{}](t, "inbox", "ack", id)
				}
			}
			after = fmt.Sprint(page.Next)
		}
	})
	if want = <-sent; !slices.Equal(got, want) {
		t.Errorf("got %d of %d records: %v, want %v", len(got), len(want), got, want)
	}
}

func TestInboxWaitEnds(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	refuse(t, 4, "only a session", "inbox", "wait")
	args := []string{"inbox", "wait", "--timeout", "60s", "--json"}
	s.as("design", func() { refuse(t, 3, "within 0s", "inbox", "wait", "--timeout", "0s") })

	wait := s.start("design", args...)
	time.Sleep(2 * waitStep)
	wait.running()
	if err := wait.cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	if code, r := wait.end(); code != 130 || r.Error == nil || r.Error.Code != "interrupted" {
		t.Errorf("interrupted: exit %d, %+v", code, r.Error)
	}

	wait = s.start("design", args...)
	time.Sleep(2 * waitStep)
	wait.running()
	size := logSize(t)
	r := message(t, l.ID, handoff.RoleImplementer, "", "x")
	code, out := wait.end()
	var got inboxReply
	if code != 0 || json.Unmarshal(out.Data, &got) != nil || !slices.Equal(listIDs(got.Records), []string{r.ID}) {
		t.Errorf("exit %d, %s, %+v", code, out.Data, out.Error)
	}
	if n := logSize(t); n != size+1 {
		t.Errorf("waiting wrote %d records", n-size-1)
	}
	s.as("design", func() { refuse(t, 3, "", "inbox", "wait", "--timeout", "0s", "--after", fmt.Sprint(got.Next)) })

	wait = s.start("impl", args...)
	time.Sleep(2 * waitStep)
	wait.running()
	must[linkReply](t, "link", "close", l.ID)
	if code, r := wait.end(); code != 4 || !strings.Contains(r.Error.Message, "no open link") {
		t.Errorf("closed: exit %d, %+v", code, r.Error)
	}
}

// A record that arrives at any moment around the start of a wait ends it.
func TestInboxWaitMissesNothing(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	after := uint64(0)
	s.as("design", func() {
		for i := range 10 {
			sent := make(chan handoff.Record, 1)
			go func() {
				time.Sleep(time.Duration(i) * 15 * time.Millisecond)
				sent <- message(t, l.ID, handoff.RoleImplementer, "", "x")
			}()
			got := must[inboxReply](t, "inbox", "wait", "--timeout", "20s", "--after", fmt.Sprint(after))
			if r := <-sent; !slices.Equal(listIDs(got.Records), []string{r.ID}) {
				t.Fatalf("got %+v, want %s", got, r.ID)
			}
			after = got.Next
		}
	})
}

// The designer learns about a question by waiting, reads it and answers it.
func TestDesignerWaitsForAQuestion(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	must[linkReply](t, "link", "create", "design", "impl")
	task := s.started(designText)
	var cursor uint64
	s.as("design", func() { cursor = must[inboxReply](t, "inbox", "list").Next })
	wait := s.start("design", "inbox", "wait", "--after", fmt.Sprint(cursor), "--timeout", "60s", "--json")
	time.Sleep(2 * waitStep)
	wait.running()
	question := s.ask(task, "Which port?")
	code, r := wait.end()
	var got inboxReply
	if code != 0 || json.Unmarshal(r.Data, &got) != nil || len(got.Records) != 1 {
		t.Fatalf("exit %d, %s, %+v", code, r.Data, r.Error)
	}
	if q := got.Records[0]; q.ID != question || q.Kind != handoff.KindTaskQuestion || q.Task != task || q.State != handoff.StateWaitingAnswer {
		t.Errorf("got %+v", q)
	}
	s.as("design", func() {
		if got := must[recordReply](t, "inbox", "show", question); got.Record.Body != "Which port?" {
			t.Errorf("got %+v", got)
		}
		mustSay(t, "8080", "task", "answer", question)
		must[struct{}](t, "inbox", "ack", question)
		refuse(t, 3, "", "inbox", "wait", "--timeout", "0s", "--after", fmt.Sprint(cursor))
	})
	s.as("impl", func() {
		list := must[inboxReply](t, "inbox", "list").Records
		if len(list) == 0 || list[len(list)-1].Kind != handoff.KindTaskAnswer {
			t.Errorf("got %+v", list)
		}
	})
}

// A damaged file cannot be marked as read, so it must not end a wait. Neither may a
// locked mailbox hold it.
func TestInboxWaitWithDamageAndALock(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	task := s.started(designText)
	s.as("impl", func() {
		if got := must[inboxReply](t, "inbox", "list"); len(got.Records) != 0 { // it accepted the task
			t.Errorf("got %+v", got)
		}
	})
	damage(t, s.ask(task, "Which port?"))
	s.as("design", func() {
		for _, r := range must[inboxReply](t, "inbox", "list").Records {
			must[struct{}](t, "inbox", "ack", r.ID)
		}
		if got := must[inboxReply](t, "inbox", "list"); len(got.Records) != 0 || len(got.Damaged) != 1 {
			t.Fatalf("got %+v", got)
		}
		refuse(t, 3, "task "+task+" is damaged", "inbox", "wait", "--timeout", "1s")
	})
	r := message(t, l.ID, handoff.RoleImplementer, "", "x")
	s.as("design", func() {
		if got := must[inboxReply](t, "inbox", "wait"); !slices.Equal(listIDs(got.Records), []string{r.ID}) {
			t.Errorf("got %+v", got)
		}
	})

	lock, err := os.OpenFile(filepath.Join(os.Getenv("HOME"), ".claude-dashboard", "handoff", projectStore(t).ProjectID(), "lock"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	s.as("design", func() {
		from := time.Now()
		refuse(t, 3, "holds its lock", "inbox", "wait", "--timeout", "1s")
		if took := time.Since(from); took < time.Second || took > 5*time.Second {
			t.Errorf("it took %s", took)
		}
	})
}
