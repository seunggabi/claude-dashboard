package handoffcli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type listReply struct {
	Tasks []openTask `json:"tasks"`
}

// backdate makes a stored record older.
func backdate(t *testing.T, id string, by time.Duration) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(os.Getenv("HOME"), ".claude-dashboard", "handoff", "*", "log", "*-"+id+"-*"))
	if err != nil || len(files) != 1 {
		t.Fatalf("%v, %v", files, err)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	var r map[string]any
	if err := json.Unmarshal(data, &r); err != nil {
		t.Fatal(err)
	}
	at, err := time.Parse(time.RFC3339Nano, r["time"].(string))
	if err != nil {
		t.Fatal(err)
	}
	r["time"] = at.Add(-by)
	if data, err = json.Marshal(r); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(files[0], data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLateTasksAreOnlyShown(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	if text := plain(t, "task", "list"); text != "No open tasks.\n" {
		t.Errorf("got %q", text)
	}
	late, fresh, going := s.newTask(designText).ID, s.newTask(other("fresh")).ID, s.started(other("going"))
	over := s.newTask(other("over")).ID
	s.as("impl", func() { reject(t, "no", over) })
	for _, id := range []string{late, going, over} {
		backdate(t, id, 2*time.Hour)
	}
	ids := func(args ...string) (out []string) {
		for _, task := range must[listReply](t, append([]string{"task", "list"}, args...)...).Tasks {
			out = append(out, task.ID)
			if (task.WaitingSince != nil) != (task.ID != going) {
				t.Errorf("got %+v", task)
			}
		}
		return out
	}
	size, waiting := logSize(t), unread(t, l.Implementer.Instance)
	for _, session := range []string{"", "design", "impl"} {
		s.as(session, func() {
			if got := ids(); !slices.Equal(got, []string{late, fresh, going}) {
				t.Errorf("open: %v", got)
			}
			if got := ids("--late", "1h"); !slices.Equal(got, []string{late}) {
				t.Errorf("late: %v", got)
			}
		})
	}
	text := plain(t, "task", "list", "--late", "1h")
	if !strings.Contains(text, late) || !strings.Contains(text, "2h0m") || !strings.Contains(text, "not sent again") || strings.Contains(text, fresh) {
		t.Errorf("got %s", text)
	}
	if text := plain(t, "task", "list", "--late", "3h"); text != "No task has waited longer than 3h to be accepted.\n" {
		t.Errorf("got %q", text)
	}
	if logSize(t) != size || unread(t, l.Implementer.Instance) != waiting {
		t.Error("looking at late tasks wrote or sent something")
	}
	for _, args := range [][]string{{"x"}, {""}, {"--late"}, {"--late", ""}, {"--late", "soon"}, {"--late", "-1h"}} {
		refuse(t, 2, "", append([]string{"task", "list"}, args...)...)
	}

	// An interrupted task waits again from the moment it is assigned.
	must[recoverReply](t, "task", "interrupt", going)
	if got := ids("--late", "0d"); slices.Contains(got, going) {
		t.Errorf("not assigned yet: %v", got)
	}
	must[recoverReply](t, "task", "assign", going, "implementer", l.ID)
	going = "" // it waits from now on
	st, err := projectStore(t).State()
	if err != nil {
		t.Fatal(err)
	}
	assigned := st.Records[len(st.Records)-1]
	if got := ids("--late", "1h"); !slices.Equal(got, []string{late}) {
		t.Errorf("just assigned: %v", got)
	}
	backdate(t, assigned.ID, 2*time.Hour)
	if got := ids("--late", "1h"); !slices.Equal(got, []string{late, assigned.Task}) {
		t.Errorf("assigned long ago: %v", got)
	}

	damage(t, late)
	for _, task := range must[listReply](t, "task", "list").Tasks {
		if task.ID == late && !task.Damaged {
			t.Errorf("got %+v", task)
		}
	}
	must[struct{}](t, "disable")
	refuse(t, 4, "not enabled", "task", "list")
}
