package handoffcli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
)

func TestNewCommandsRefuseBadInput(t *testing.T) {
	if alone(t) {
		return
	}
	newProject(t)
	id := handoff.NewID()
	for _, args := range [][]string{
		{"inbox", "list", ""}, {"inbox", "list", "x"}, {"inbox", "list", "--x"},
		{"inbox", "list", "--after"}, {"inbox", "list", "--after", ""}, {"inbox", "list", "--after", "-1"}, {"inbox", "list", "--after", "x"},
		{"inbox", "list", "--limit", ""}, {"inbox", "list", "--limit", "0"}, {"inbox", "list", "--limit", "x"},
		{"inbox", "show"}, {"inbox", "show", ""}, {"inbox", "show", "../x"}, {"inbox", "show", id, id},
		{"inbox", "ack"}, {"inbox", "ack", ""}, {"inbox", "ack", "../x"}, {"inbox", "ack", id, id},
		{"inbox", "wait", ""}, {"inbox", "wait", "x"}, {"inbox", "wait", "--timeout", ""}, {"inbox", "wait", "--timeout", "-1s"},
		{"inbox", "wait", "--timeout", "24h0m1s"}, {"task", "wait", "--timeout", "2562047h47m16.8s"}, {"inbox", "wait", "--after", ""},
		{"thread"}, {"thread", ""}, {"thread", "../x"}, {"thread", id, id},
		{"task", "history"}, {"task", "history", ""}, {"task", "history", "../x"}, {"task", "history", id, id},
		{"prune", "preview", ""}, {"prune", "preview", "x"}, {"prune", "preview", "--older", ""}, {"prune", "preview", "--older", "-1d"},
		{"prune", "preview", "--older", "-1h"}, {"prune", "preview", "--older", "soon"}, {"prune", "preview", "--older", "99999999d"},
		{"prune", "run"}, {"prune", "run", ""}, {"prune", "run", "x"}, {"prune", "run", "1-0123456789abcdef", "x"},
	} {
		refuse(t, 2, "", args...)
	}
	for _, args := range [][]string{{"inbox", "show", id}, {"inbox", "ack", id}, {"thread", id}, {"task", "history", id}} {
		refuse(t, 5, id, args...)
	}
	must[struct{}](t, "disable")
	for _, args := range [][]string{{"inbox", "list"}, {"inbox", "show", id}, {"inbox", "ack", id}, {"inbox", "wait"}, {"thread", id},
		{"task", "history", id}, {"prune", "preview"}, {"prune", "run", "1-0123456789abcdef"}} {
		refuse(t, 4, "not enabled", args...)
	}
}

func TestDamagedRecordsAreNamed(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	first := message(t, l.ID, handoff.RoleDesigner, "", "one")
	broken := message(t, l.ID, handoff.RoleDesigner, "", "two")
	damage(t, broken.ID)
	last := message(t, l.ID, handoff.RoleDesigner, "", "three")
	later := message(t, l.ID, handoff.RoleDesigner, "", "four")
	if err := os.WriteFile(newest(t), []byte(`{"v":2,"id":"`+later.ID+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(newest(t)), "note\x1b[1m"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s.as("impl", func() {
		got := must[inboxReply](t, "inbox", "list")
		if !slices.Equal(listIDs(got.Records), []string{first.ID, last.ID}) || len(got.Damaged) != 3 {
			t.Fatalf("got %+v", got)
		}
		text := plain(t, "inbox", "list")
		for _, want := range []string{"Record " + broken.ID + " cannot be used: not a complete record", "Record " + later.ID + " cannot be used: unsupported version 2", `File note\x1b[1m cannot be used`} {
			if !strings.Contains(text, want) {
				t.Errorf("%q is missing in %s", want, text)
			}
		}
		refuse(t, 7, "unsupported version 2", "inbox", "show", later.ID)
		refuse(t, 7, broken.ID, "inbox", "ack", broken.ID)
		refuse(t, 7, later.ID, "inbox", "ack", first.ID) // no writes next to a newer version
	})
}
