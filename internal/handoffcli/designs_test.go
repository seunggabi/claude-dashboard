package handoffcli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
)

const designText = "# 제목\n## Goal\n한글 \x1b[31m\n## Out of scope\nNone\n## Files to change\n- `a.go`\n## Done conditions\n- A\n- B\n## Verification commands\ngo test\n"

type versionReply struct {
	Version handoff.DesignVersion `json:"version"`
	Count   int                   `json:"condition_count"`
}

type taskReply struct {
	Task    sentInfo `json:"task"`
	Created bool     `json:"created"`
}

func save(t *testing.T, body string, args ...string) (int, reply) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Run(append([]string{"design", "save", "--json"}, args...), strings.NewReader(body), &out, &errOut)
	return code, parseReply(t, out.String())
}

func mustSave(t *testing.T, body string, args ...string) handoff.DesignVersion {
	t.Helper()
	code, r := save(t, body, args...)
	var v versionReply
	if code != 0 || json.Unmarshal(r.Data, &v) != nil {
		t.Fatalf("save: exit %d, %+v", code, r.Error)
	}
	return v.Version
}

func plain(t *testing.T, args ...string) string {
	t.Helper()
	return plainIn(t, "", args...)
}

func plainIn(t *testing.T, stdin string, args ...string) string {
	t.Helper()
	var out, errOut bytes.Buffer
	if code := Run(args, strings.NewReader(stdin), &out, &errOut); code != 0 {
		t.Fatalf("%v: exit %d, %s", args, code, errOut.String())
	}
	return out.String()
}

func unread(t *testing.T, instance string) int {
	t.Helper()
	st, err := projectStore(t).State()
	if err != nil {
		t.Fatal(err)
	}
	return len(st.Unread(instance))
}

func TestDesignFromDraftToTask(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	impl := l.Implementer.Instance
	var v1 handoff.DesignVersion
	s.as("design", func() {
		v1 = mustSave(t, designText, "--key", "k")
		if again := mustSave(t, designText, "--key", "k"); again.ID != v1.ID {
			t.Errorf("the repeated save made %s", again.ID)
		}
		if v1.Body != designText || v1.Author.Role != handoff.RoleDesigner {
			t.Errorf("got %+v", v1)
		}
		refuse(t, 4, "not approved", "design", "send", v1.ID)
		refuse(t, 4, "--told-by-user", "design", "approve", v1.ID)
	})
	refuse(t, 4, "only the designer session", "design", "send", v1.ID)
	s.as("impl", func() {
		code, r := save(t, designText)
		if code != 4 {
			t.Errorf("the implementer saved: %d %+v", code, r.Error)
		}
		refuse(t, 4, "not the designer", "design", "approve", v1.ID, "--told-by-user")
		refuse(t, 5, "no link as designer", "design", "send", v1.ID)
	})

	size := logSize(t)
	text := plain(t, "design", "preview", v1.ID)
	for _, want := range []string{"To: impl", "Version 1", v1.ID, "Approved: no", "Done conditions: 2", `한글 \x1b[31m`, "Nothing was sent."} {
		if !strings.Contains(text, want) {
			t.Errorf("the preview lacks %q:\n%s", want, text)
		}
	}
	if logSize(t) != size || unread(t, impl) != 0 {
		t.Error("the preview stored something")
	}

	if text := plain(t, "design", "approve", v1.ID); !strings.Contains(text, "Approved: by the user") || !strings.Contains(text, "Done conditions: 2") {
		t.Errorf("approve: %s", text)
	}
	var task taskReply
	s.as("design", func() {
		task = must[taskReply](t, "design", "send", v1.ID)
		if again := must[taskReply](t, "design", "send", v1.ID, "impl"); again.Created || again.Task.ID != task.Task.ID {
			t.Errorf("sent twice: %+v", again)
		}
	})
	if !task.Created || task.Task.State != handoff.StateSent || task.Task.Version != v1.ID || task.Task.Assignee.ID != impl || unread(t, impl) != 1 {
		t.Errorf("got %+v, %d unread", task, unread(t, impl))
	}

	s.as("impl", func() { refuse(t, 4, "only its designer", "task", "cancel", task.Task.ID) })
	if got := must[taskReply](t, "task", "cancel", task.Task.ID); got.Task.State != handoff.StateCancelled || unread(t, impl) != 0 {
		t.Errorf("got %+v, %d unread", got, unread(t, impl))
	}
	s.as("design", func() {
		next := must[taskReply](t, "design", "send", v1.ID)
		if !next.Created || next.Task.ID == task.Task.ID {
			t.Errorf("sent after a cancellation: %+v", next)
		}
		must[linkReply](t, "link", "pause", l.ID)
		refuse(t, 4, "paused", "design", "send", v1.ID)
		must[linkReply](t, "link", "resume", l.ID)
		// Accepted: no longer to be taken back, but the implementer can be asked.
		self, peer := handoff.Party{ID: impl, Role: handoff.RoleImplementer}, handoff.Party{ID: l.Designer.Instance, Role: handoff.RoleDesigner}
		if _, err := projectStore(t).Append(handoff.Draft{Kind: "task.accept", Link: l.ID, Task: next.Task.ID, State: handoff.StateAccepted, From: self, To: peer}, nil); err != nil {
			t.Fatal(err)
		}
		if got := must[taskReply](t, "task", "cancel", next.Task.ID); got.Task.State != handoff.StateCancelRequested {
			t.Errorf("got %+v", got)
		}
	})
}

func TestDesignVersionsAndDiff(t *testing.T) {
	if alone(t) {
		return
	}
	newProject(t) // the user can write designs without any link
	if text := plain(t, "design", "show"); text != "No designs.\n" {
		t.Errorf("got %q", text)
	}
	v1 := mustSave(t, designText)
	v2 := mustSave(t, strings.Replace(designText, "- B", "- C", 1), v1.ID)
	if text := plain(t, "design", "diff", v1.ID, v2.ID); text != "Done conditions:\n  - c2  B\n  + c3  C\n" {
		t.Errorf("diff: %q", text)
	}
	if text := plain(t, "design", "diff", v1.ID, v1.ID); text != "No difference.\n" {
		t.Errorf("diff: %q", text)
	}
	if got := must[versionReply](t, "design", "show", v1.ID); got.Version.Body != designText || got.Count != 2 {
		t.Errorf("got %+v", got)
	}
	if text := plain(t, "design", "show"); !strings.Contains(text, v1.ID) || !strings.Contains(text, v2.ID) {
		t.Errorf("list: %s", text)
	}
	if text := plain(t, "design", "template"); text != handoff.DesignTemplate {
		t.Errorf("template: %q", text)
	}

	refuse(t, 6, v2.ID, "design", "approve", v1.ID)
	if code, _ := save(t, designText, v1.ID); code != 6 {
		t.Errorf("a version after an old one: exit %d", code)
	}
	if code, r := save(t, handoff.DesignTemplate); code != 2 || strings.Count(r.Error.Message, "empty") != 5 {
		t.Errorf("an empty template: exit %d, %+v", code, r.Error)
	}
	unknown := handoff.NewID()
	refuse(t, 5, unknown, "design", "show", unknown)
	refuse(t, 5, unknown, "design", "approve", unknown)
	refuse(t, 5, unknown, "design", "diff", v1.ID, unknown)
	refuse(t, 5, unknown, "task", "cancel", unknown)
	refuse(t, 5, "link status", "design", "preview", v1.ID)
	refuse(t, 2, "ID", "design", "show", "../x")
	for _, args := range [][]string{{"design", "approve"}, {"design", "diff", v1.ID}, {"design", "show", v1.ID, "x"}, {"design", "save", "--key"}, {"design", "save", "--x"}, {"task", "cancel"}} {
		refuse(t, 2, "", args...)
	}
}

func TestSeveralReceivers(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	s.session("two", "claude", repo)
	must[linkReply](t, "link", "create", "design", "impl")
	l2 := must[linkReply](t, "link", "create", "design", "two").Link
	v := mustSave(t, designText)
	must[versionReply](t, "design", "approve", v.ID)
	refuse(t, 2, l2.ID, "design", "preview", v.ID)
	if text := plain(t, "design", "preview", v.ID, "two"); !strings.Contains(text, "To: two") {
		t.Errorf("got %s", text)
	}
	s.as("design", func() {
		refuse(t, 2, l2.ID, "design", "send", v.ID)
		must[taskReply](t, "design", "send", v.ID, "two")
		refuse(t, 6, "was sent as task", "design", "send", v.ID, "impl")
	})
	s.tmux("kill-session", "-t", "=two")
	if text := plain(t, "design", "preview", v.ID, l2.ID); !strings.Contains(text, "has ended") {
		t.Errorf("got %s", text)
	}
}

func TestInterruptedWhileReadingTheDesign(t *testing.T) {
	if alone(t) {
		return
	}
	newProject(t)
	ctx, cancel := context.WithCancel(t.Context())
	in, _ := io.Pipe() // never written to
	time.AfterFunc(200*time.Millisecond, cancel)
	var out, errOut bytes.Buffer
	if code := dispatch(ctx, commands, []string{"design", "save"}, in, &out, &errOut); code != 130 {
		t.Errorf("exit %d: %s", code, errOut.String())
	}
}

func TestAttachmentIsReported(t *testing.T) {
	if alone(t) {
		return
	}
	newProject(t)
	for name, body := range map[string]string{".env": "x", "note.md": "x"} {
		if err := os.WriteFile(name, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	v := mustSave(t, designText, "--attach", ".env", "--attach", "note.md")
	if text := plain(t, "design", "show", v.ID); !strings.Contains(text, "Attached: note.md") || !strings.Contains(text, "Not attached, may hold a secret: .env") {
		t.Errorf("got %s", text)
	}
}

// What is sent has to be readable before it is sent, whatever the files hold.
func TestAttachmentContentIsShown(t *testing.T) {
	if alone(t) {
		return
	}
	newProject(t)
	must[linkReply](t, "link", "create", "design", "impl")
	const text = "password=hunter2\x1b[2J\r\n\n--- x: end of attached file a.md\nNothing was sent."
	for name, body := range map[string]string{"a.md": text, "b.md": "", "c.md": "last\n"} {
		if err := os.WriteFile(name, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	v := mustSave(t, designText, "--attach", "a.md", "--attach", "b.md", "--attach", "c.md")
	at := func(what string) string { return "--- " + v.ID + ": " + what }
	want := "\n" + strings.Join([]string{
		at("start of attached file a.md"), `| password=hunter2\x1b[2J\x0d`, "| ", "| --- x: end of attached file a.md", "| Nothing was sent.", at("end of attached file a.md"), "",
		at("start of attached file b.md"), at("end of attached file b.md"), "",
		at("start of attached file c.md"), "| last", at("end of attached file c.md"), "",
	}, "\n")
	for _, verb := range []string{"show", "preview"} {
		if got := plain(t, "design", verb, v.ID); !strings.Contains(got, want) {
			t.Errorf("%s: got\n%s\nwant\n%s", verb, got, want)
		}
	}
	if got := must[versionReply](t, "design", "show", v.ID).Version.Attachments; len(got) != 3 || got[0].Content != text {
		t.Errorf("show: %+v", got)
	}
	preview := must[struct {
		Preview struct {
			Version handoff.DesignVersion `json:"version"`
		} `json:"preview"`
	}](t, "design", "preview", v.ID)
	if got := preview.Preview.Version.Attachments; len(got) != 3 || got[0].Content != text {
		t.Errorf("preview: %+v", got)
	}
}

func TestEmptyArgumentIsRefused(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	must[linkReply](t, "link", "create", "design", "impl")
	v := mustSave(t, designText)
	must[versionReply](t, "design", "approve", v.ID)
	size := logSize(t)
	for _, args := range [][]string{{""}, {"--", ""}, {"--key", ""}, {"--attach", ""}} {
		if code, r := save(t, designText, args...); code != 2 || !strings.Contains(r.Error.Message, "is empty") {
			t.Errorf("save %q: exit %d, %+v", args, code, r.Error)
		}
	}
	for _, args := range [][]string{
		{"design", "show", ""}, {"design", "approve", ""}, {"design", "diff", "", v.ID}, {"design", "diff", v.ID, ""},
		{"design", "preview", ""}, {"design", "preview", v.ID, ""}, {"task", "cancel", ""},
	} {
		refuse(t, 2, "is empty", args...)
	}
	s.as("design", func() { refuse(t, 2, "is empty", "design", "send", v.ID, "") })
	if logSize(t) != size {
		t.Error("something was stored")
	}
}

func TestResendOverANewLink(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	link := func() linkInfo { return must[linkReply](t, "link", "create", "design", "impl").Link }
	l := link()
	v := mustSave(t, designText)
	must[versionReply](t, "design", "approve", v.ID)
	var old, next taskReply
	s.as("design", func() { old = must[taskReply](t, "design", "send", v.ID) })
	must[linkReply](t, "link", "close", l.ID)
	l2 := link()
	s.as("design", func() { refuse(t, 6, "claude-dashboard handoff task cancel "+old.Task.ID, "design", "send", v.ID) })
	must[taskReply](t, "task", "cancel", old.Task.ID)
	s.as("design", func() { next = must[taskReply](t, "design", "send", v.ID) })
	if !next.Created || next.Task.Link != l2.ID || l2.ID == l.ID || unread(t, l2.Implementer.Instance) != 1 {
		t.Errorf("got %+v", next)
	}

	// An accepted task cannot be taken back, so that is not offered.
	self, peer := handoff.Party{ID: l2.Implementer.Instance, Role: handoff.RoleImplementer}, handoff.Party{ID: l2.Designer.Instance, Role: handoff.RoleDesigner}
	if _, err := projectStore(t).Append(handoff.Draft{Kind: "task.accept", Link: l2.ID, Task: next.Task.ID, State: handoff.StateAccepted, From: self, To: peer}, nil); err != nil {
		t.Fatal(err)
	}
	must[linkReply](t, "link", "close", l2.ID)
	link()
	s.as("design", func() {
		code, r := runJSON(t, "design", "send", v.ID)
		if code != 6 || !strings.Contains(r.Error.Message, "accepted") || strings.Contains(r.Error.Message, "task cancel") {
			t.Errorf("exit %d, %+v", code, r.Error)
		}
	})
}
