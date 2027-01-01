package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/seunggabi/agent9s/internal/config"
	"github.com/seunggabi/agent9s/internal/handoff"
	"github.com/seunggabi/agent9s/internal/session"
	"github.com/seunggabi/agent9s/internal/ui"
)

// benchWorld is a number of projects with two linked sessions each.
type benchWorld struct {
	root     string
	sessions []session.Session
	live     ui.HandoffLive
	stores   []*handoff.Store
	pairs    []handoff.LinkEnds
	links    []string
}

func (w *benchWorld) loader() *handoffLoader {
	return &handoffLoader{reader: handoff.Reader{Root: w.root, Wait: time.Minute}, live: func(context.Context) (ui.HandoffLive, error) { return w.live, nil }}
}

// newBenchWorld fills each log with whole tasks: a design, its approval, the
// task, a question with its answer, messages of 2 KB, and the end. The first task
// is written by the store. The others are copies with new IDs, written directly,
// since the store reads the log for each record it adds.
func newBenchWorld(tb testing.TB, projects, records int) *benchWorld {
	tb.Helper()
	must := func(err error) {
		tb.Helper()
		if err != nil {
			tb.Fatal(err)
		}
	}
	home := tb.TempDir()
	w := &benchWorld{root: filepath.Join(home, "handoff"), live: ui.HandoffLive{Server: testServer, Sessions: map[string]string{}}}
	user := handoff.Party{Role: handoff.RoleUser}
	for n := range projects {
		dir := filepath.Join(home, fmt.Sprint("app", n))
		must(os.Mkdir(dir, 0o700))
		s, err := handoff.Open(w.root, dir)
		must(err)
		must(s.Enable())
		ends := handoff.LinkEnds{Server: testServer,
			Designer:    handoff.Party{ID: handoff.NewID(), Name: fmt.Sprint("d", n), Role: handoff.RoleDesigner},
			Implementer: handoff.Party{ID: handoff.NewID(), Name: fmt.Sprint("i", n), Role: handoff.RoleImplementer}}
		for _, p := range []handoff.Party{ends.Designer, ends.Implementer} {
			w.sessions = append(w.sessions, session.Session{Name: p.Name, Path: dir, Managed: true})
			w.live.Sessions[p.ID] = p.Name
		}
		link, _, err := s.CreateLink(user, ends)
		must(err)
		w.stores, w.pairs, w.links = append(w.stores, s), append(w.pairs, ends), append(w.links, link.ID)

		d, i := ends.Designer, ends.Implementer
		v, err := s.SaveDesign(handoff.DesignInput{From: d, Dir: dir, Body: strings.Replace(designText, "목표", strings.Repeat("목표 ", 300), 1)})
		must(err)
		_, err = s.ApproveDesign(v.ID, user, false)
		must(err)
		task, _, err := s.SendDesign(v.ID, link.ID, testServer, d, i)
		must(err)
		_, err = s.AcceptTask(context.Background(), handoff.AcceptInput{Task: task.ID, Server: testServer, By: i, Dir: dir})
		must(err)
		q, _, err := s.AskQuestion(task.ID, testServer, i, "?")
		must(err)
		_, err = s.AnswerQuestion(q, testServer, d, "!")
		must(err)
		for range 12 {
			_, err = s.Append(handoff.Draft{Kind: handoff.KindMessage, Link: link.ID, From: d, To: i, Body: strings.Repeat("x", 2000)}, nil)
			must(err)
		}
		for _, end := range []handoff.Draft{{Kind: "task.submit", State: handoff.StateSubmitted, From: i, To: d}, {Kind: "task.done", State: handoff.StateDone, From: d, To: i}} {
			end.Link, end.Task = link.ID, task.ID
			_, err = s.Append(end, nil)
			must(err)
		}

		st, err := s.State()
		must(err)
		cycle := st.Records[1:]
		text, err := json.Marshal(cycle)
		must(err)
		for seq := len(st.Records); seq < records; {
			var ids []string
			for _, r := range cycle {
				ids = append(ids, r.ID, handoff.NewID())
			}
			var next []handoff.Record
			must(json.Unmarshal([]byte(strings.NewReplacer(ids...).Replace(string(text))), &next))
			for _, r := range next[:min(len(next), records-seq)] {
				seq++
				r.Seq = uint64(seq)
				data, err := json.Marshal(r)
				must(err)
				name := fmt.Sprintf("%012d-%s-%s-%s.json", r.Seq, r.ID, r.Link, r.Task)
				must(os.WriteFile(filepath.Join(w.root, s.ProjectID(), "log", name), data, 0o600))
			}
		}
		if st, err = s.State(); err != nil || len(st.Records) != records || len(st.Damaged) > 0 {
			tb.Fatalf("%d records, %d damaged, %v; want %d", len(st.Records), len(st.Damaged), err, records)
		}
	}
	return w
}

// BenchmarkHandoff measures one refresh of the dashboard ("same": nothing has
// changed since the one before; "first": nothing is known yet) and what the
// notifications add to "status", which starts anew each time.
func BenchmarkHandoff(b *testing.B) {
	for _, records := range []int{100, 1000, 10000} {
		for _, projects := range []int{1, 5} {
			b.Run(fmt.Sprintf("records=%d/projects=%d", records, projects), func(b *testing.B) {
				w := newBenchWorld(b, projects, records)
				age(b, w.root)
				ctx := context.Background()
				b.Run("first", func(b *testing.B) {
					b.ReportAllocs()
					for b.Loop() {
						w.loader().load(ctx, w.sessions)
					}
				})
				b.Run("same", func(b *testing.B) {
					l := w.loader()
					l.load(ctx, w.sessions)
					b.ReportAllocs()
					for b.Loop() {
						l.load(ctx, w.sessions)
					}
				})
				b.Run("status", func(b *testing.B) {
					dir := b.TempDir()
					statusLook(w, dir)
					b.ReportAllocs()
					for b.Loop() {
						statusLook(w, dir)
					}
				})
				b.Run("off", func(b *testing.B) {
					for _, s := range w.stores {
						if err := s.Disable(); err != nil {
							b.Fatal(err)
						}
					}
					b.ReportAllocs()
					for b.Loop() {
						w.loader().load(ctx, w.sessions)
					}
				})
			})
		}
	}
	b.Run("no-mailbox", func(b *testing.B) {
		w := newBenchWorld(b, 1, 100)
		w.root += "-missing"
		b.ReportAllocs()
		for b.Loop() {
			w.loader().load(context.Background(), w.sessions)
		}
	})
}

// age makes the files older than the time in which a change could go unseen.
func age(tb testing.TB, root string) {
	tb.Helper()
	ageBy(tb, root, time.Hour)
}

func ageBy(tb testing.TB, root string, by time.Duration) {
	tb.Helper()
	old := time.Now().Add(-by)
	err := filepath.WalkDir(root, func(path string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Chtimes(path, old, old)
	})
	if err != nil {
		tb.Fatal(err)
	}
}

// statusLook does what "status" does when notifications are on.
func statusLook(w *benchWorld, dir string) {
	l := w.loader()
	l.tell = func(h ui.Handoff) { announce(h, config.DefaultConfig(), dir, func(string) {}) }
	l.reader.Skip = announcedIn(dir)
	l.load(context.Background(), w.sessions)
}
