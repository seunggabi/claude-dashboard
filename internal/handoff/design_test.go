package handoff

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// designStore returns an enabled store and the top of its repository.
func designStore(t *testing.T) (*Store, string) {
	t.Helper()
	dir := repo(t, t.TempDir(), "repo")
	s := openAt(t, filepath.Join(t.TempDir(), "handoff"), dir)
	if err := s.Enable(); err != nil {
		t.Fatal(err)
	}
	return s, dir
}

func mustSave(t *testing.T, s *Store, in DesignInput) DesignVersion {
	t.Helper()
	v, err := s.SaveDesign(in)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func ids(list []Condition) string {
	var out []string
	for _, c := range list {
		out = append(out, c.ID+"="+c.Text)
	}
	return strings.Join(out, " ")
}

func TestDesignVersions(t *testing.T) {
	s, dir := designStore(t)
	in := func(previous string, conditions ...string) DesignInput {
		return DesignInput{Previous: previous, From: designer, Dir: dir, Body: designBody("g", []string{"a"}, conditions)}
	}
	v1 := mustSave(t, s, in("", "A", "B", "C"))
	v2 := mustSave(t, s, in(v1.ID, "C", "B  is\n  new", "A"))
	v3 := mustSave(t, s, in(v2.ID, "D", "B", "A"))
	other := mustSave(t, s, in("", "A"))

	for _, tc := range []struct {
		v                DesignVersion
		version          int
		design, previous string
		conditions       string
	}{
		{v1, 1, v1.ID, "", "c1=A c2=B c3=C"},
		{v2, 2, v1.ID, v1.ID, "c3=C c4=B is new c1=A"},
		{v3, 3, v1.ID, v2.ID, "c5=D c2=B c1=A"}, // B is what it was, C is not given away
		{other, 1, other.ID, "", "c1=A"},
	} {
		got, err := mustState(t, s).DesignVersion(tc.v.ID)
		if err != nil || !reflect.DeepEqual(got, tc.v) {
			t.Errorf("version %d changed: %+v, %v", tc.version, got, err)
		}
		if got.Version != tc.version || got.Design != tc.design || got.Previous != tc.previous || ids(got.Conditions) != tc.conditions {
			t.Errorf("got %d of %s after %s: %s, want %+v", got.Version, got.Design, got.Previous, ids(got.Conditions), tc)
		}
		if got.Author != designer || got.Git == nil || got.Git.Commit != headOf(t, dir) || got.Title != "제목" {
			t.Errorf("got %+v", got)
		}
	}
	st := mustState(t, s)
	if d := st.Designs(); len(d) != 2 || len(d[0].Versions) != 3 || d[0].Newest().ID != v3.ID {
		t.Errorf("got %+v", d)
	}
	if d, err := st.Design(v2.ID); err != nil || d.ID != v1.ID {
		t.Errorf("design of version 2: %+v, %v", d, err)
	}
	if _, err := s.SaveDesign(in(v1.ID, "A")); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), v3.ID) {
		t.Errorf("a version after an old one: %v", err)
	}

	msg := mustAppend(t, s, message("hi"))
	for _, id := range []string{msg.ID, NewID()} {
		if _, err := s.SaveDesign(in(id, "A")); !errors.Is(err, ErrNotFound) {
			t.Errorf("a version after %s: %v", id, err)
		}
	}
}

func TestDesignSurvivesADamagedVersion(t *testing.T) {
	s, dir := designStore(t)
	in := DesignInput{From: designer, Dir: dir, Body: designBody("g", []string{"a"}, []string{"A"})}
	v1 := mustSave(t, s, in)
	in.Previous = v1.ID
	v2 := mustSave(t, s, in)
	in.Previous, in.Body = v2.ID, designBody("g", []string{"a"}, []string{"A", "B"})
	v3 := mustSave(t, s, in)
	in.Previous, in.Body = v3.ID, designBody("g", []string{"a"}, []string{"A"})
	v4 := mustSave(t, s, in)
	corrupt(t, s, v1.ID)
	corrupt(t, s, v3.ID)
	st := mustState(t, s)
	if _, err := st.DesignVersion(v1.ID); !errors.Is(err, ErrDamaged) {
		t.Errorf("damaged version: %v", err)
	}
	if d, err := st.Design(v1.ID); err != nil || len(d.Versions) != 2 || d.Newest().Version != 4 {
		t.Errorf("got %+v, %v", d, err)
	}
	// c2 was B in the damaged version and is not given to another condition.
	in.Previous, in.Body = v4.ID, designBody("g", []string{"a"}, []string{"A", "C"})
	if v := mustSave(t, s, in); v.Version != 5 || v.Design != v1.ID || ids(v.Conditions) != "c1=A c3=C" {
		t.Errorf("got %+v", v)
	}
}

func TestNumbersOfADamagedVersionAreNotUsedAgain(t *testing.T) {
	s, dir := designStore(t)
	in := func(previous string, conditions ...string) DesignInput {
		return DesignInput{Previous: previous, From: designer, Dir: dir, Body: designBody("g", []string{"a"}, conditions)}
	}
	old := mustSave(t, s, in("", "A"))
	mustAppend(t, s, message("not a design"))
	v1 := mustSave(t, s, in("", "A"))
	v2 := mustSave(t, s, in(v1.ID, "A", "B"))
	msg := mustAppend(t, s, message("not a design"))
	corrupt(t, s, msg.ID) // it has a link, so it is no design
	v3 := mustSave(t, s, in(v2.ID, "A", "B", "C"))

	corrupt(t, s, v3.ID)
	files := len(dirNames(t, s.path("log")))
	// It could be a version of either design.
	for _, previous := range []string{v2.ID, old.ID} {
		if _, err := s.SaveDesign(in(previous, "A", "D")); !errors.Is(err, ErrDamaged) || !strings.Contains(err.Error(), v3.ID) {
			t.Errorf("a version after %s: %v", previous, err)
		}
	}
	if n := len(dirNames(t, s.path("log"))); n != files {
		t.Errorf("%d files, want %d", n, files)
	}
	// Approval names a version by its ID, which is never used twice.
	if _, err := s.ApproveDesign(v2.ID, user, false); err != nil {
		t.Error(err)
	}
	fresh := mustSave(t, s, in("", "A", "D"))
	if v := mustSave(t, s, in(fresh.ID, "D")); v.Version != 2 || ids(v.Conditions) != "c2=D" {
		t.Errorf("a new design: %+v", v)
	}
}

func TestUnusableVersionKeepsItsNumber(t *testing.T) {
	s, dir := designStore(t)
	in := DesignInput{From: designer, Dir: dir, Body: designBody("g", []string{"a"}, []string{"A"})}
	v1 := mustSave(t, s, in)
	in.Previous = v1.ID
	v2 := mustSave(t, s, in)
	in.Previous = v2.ID
	v3 := mustSave(t, s, in)
	r, _ := mustState(t, s).Record(v3.ID)
	other := mustSave(t, s, DesignInput{From: designer, Dir: dir, Body: in.Body})

	for name, data := range map[string]string{
		"other digest": strings.Replace(string(r.Data), `"digest":"`, `"digest":"0`, 1),
		"other data":   `{"version":"x"}`,
	} {
		d := r.Draft
		d.Data = []byte(data)
		d.ReplyTo = mustState(t, s).mustNewest(t, v1.ID)
		bad := mustAppend(t, s, d)
		st := mustState(t, s)
		got, err := st.Design(bad.ID)
		if err != nil || got.ID != v1.ID || len(got.Versions) != 3 || got.Unusable[len(got.Unusable)-1].ID != bad.ID {
			t.Fatalf("%s: got %+v, %v", name, got, err)
		}
		if _, err := st.DesignVersion(bad.ID); !errors.Is(err, ErrDamaged) || !strings.Contains(err.Error(), bad.ID) {
			t.Errorf("%s: read: %v", name, err)
		}
		in.Previous = v3.ID
		if _, err := s.SaveDesign(in); !errors.Is(err, ErrDamaged) || !strings.Contains(err.Error(), bad.ID) {
			t.Errorf("%s: a new version: %v", name, err)
		}
		if _, err := s.ApproveDesign(v3.ID, user, false); !errors.Is(err, ErrDamaged) || !strings.Contains(err.Error(), bad.ID) {
			t.Errorf("%s: approval of the version before: %v", name, err)
		}
		if p, err := st.PreviewDesign(v3.ID, implementer); err != nil || p.Newest != bad.ID {
			t.Errorf("%s: preview: newest %s, %v", name, p.Newest, err)
		}
	}

	// Another design is not affected, and one with no usable version is listed.
	in.Previous = other.ID
	mustSave(t, s, in)
	lone := r.Draft
	lone.ReplyTo, lone.Data = "", []byte(`{}`)
	id := mustAppend(t, s, lone).ID
	d, err := mustState(t, s).Design(id)
	if err != nil || len(d.Versions) != 0 || d.Newest().ID != "" || len(d.Unusable) != 1 {
		t.Errorf("got %+v, %v", d, err)
	}
	in.Previous = id
	if _, err := s.SaveDesign(in); !errors.Is(err, ErrDamaged) {
		t.Errorf("a version after an unusable one: %v", err)
	}
}

// mustNewest returns the ID of the newest version that can be used.
func (s *State) mustNewest(t *testing.T, id string) string {
	t.Helper()
	d, err := s.Design(id)
	if err != nil {
		t.Fatal(err)
	}
	return d.Newest().ID
}

func TestOnlyRecordsStopANewVersion(t *testing.T) {
	s, dir := designStore(t)
	in := DesignInput{From: designer, Dir: dir, Body: designBody("g", []string{"a"}, []string{"A"})}
	in.Previous = mustSave(t, s, in).ID
	for _, name := range []string{"notes.txt", "20261231-notes.txt", "0000000000x9-a", "000000000099"} {
		write(t, "x", s.path("log"), name)
	}
	in.Previous = mustSave(t, s, in).ID
	v3 := mustSave(t, s, in)
	path := logFile(t, s, v3.ID)
	if err := os.Rename(path, path+".bak"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveDesign(in); !errors.Is(err, ErrDamaged) || !strings.Contains(err.Error(), v3.ID) {
		t.Errorf("after a renamed record: %v", err)
	}
}

func TestTextThatReadsDifferentlyIsNotUsed(t *testing.T) {
	s, dir := designStore(t)
	v := mustSave(t, s, DesignInput{From: designer, Dir: dir, Body: designBody("g", []string{"a"}, []string{"A"})})
	r, _ := mustState(t, s).Record(v.ID)
	for _, change := range [][2]string{{"- `a`", "- `b`"}, {"- A", "- B"}} {
		d := r.Draft
		d.Body = strings.Replace(d.Body, change[0], change[1], 1)
		other := mustAppend(t, s, d)
		if _, err := mustState(t, s).DesignVersion(other.ID); !errors.Is(err, ErrDamaged) {
			t.Errorf("%s: %v", change[1], err)
		}
	}
}

func TestSavingTwice(t *testing.T) {
	s, dir := designStore(t)
	write(t, "one", dir, "n.txt")
	in := DesignInput{Key: "k", From: designer, Dir: dir, Body: designBody("g", []string{"a"}, []string{"A", "B"}), Attach: []string{"n.txt"}}
	v1 := mustSave(t, s, in)
	next := in
	next.Key, next.Previous, next.Body = "k2", v1.ID, designBody("g", []string{"a"}, []string{"C", "B"})
	v2 := mustSave(t, s, next)
	git(t, dir, "commit", "-q", "--allow-empty", "-m", "later") // a new base
	mustSave(t, s, DesignInput{Previous: v2.ID, From: designer, Dir: dir, Body: in.Body})
	for want, in := range map[string]DesignInput{v1.ID: in, v2.ID: next} {
		if got := mustSave(t, s, in); got.ID != want {
			t.Errorf("the repeated request made %s", got.ID)
		}
	}
	changed := []DesignInput{in, in, in}
	changed[0].Body += "more"
	changed[1].Attach = nil
	changed[2].Previous = v1.ID
	for i, in := range changed {
		if _, err := s.SaveDesign(in); !errors.Is(err, ErrConflict) {
			t.Errorf("%d: the key was used with other content: %v", i, err)
		}
	}
	if n := len(mustState(t, s).Records); n != 3 {
		t.Errorf("%d records", n)
	}
}

func TestTwoRevisionsAtOnce(t *testing.T) {
	s, dir := designStore(t)
	in := DesignInput{From: designer, Dir: dir, Body: designBody("g", []string{"a"}, []string{"A"})}
	in.Previous = mustSave(t, s, in).ID
	errs := make([]error, 6)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = s.SaveDesign(in)
		}()
	}
	wg.Wait()
	saved := 0
	for _, err := range errs {
		if err == nil {
			saved++
		} else if !errors.Is(err, ErrConflict) {
			t.Error(err)
		}
	}
	if d := mustState(t, s).Designs(); saved != 1 || len(d[0].Versions) != 2 {
		t.Errorf("%d saved, versions %+v", saved, d)
	}
}

func TestWhoMayDesign(t *testing.T) {
	s, dir := designStore(t)
	in := DesignInput{From: user, Dir: dir, Body: designBody("g", []string{"a"}, []string{"A"})}
	v := mustSave(t, s, in)
	for _, p := range []Party{implementer, {Role: RoleImplementer}, {Role: RoleDesigner}, {ID: implementer.ID, Role: RoleUser}, {}} {
		in.From = p
		if _, err := s.SaveDesign(in); !errors.Is(err, ErrRefused) {
			t.Errorf("%+v can write: %v", p, err)
		}
		if _, err := s.ApproveDesign(v.ID, p, true); !errors.Is(err, ErrRefused) {
			t.Errorf("%+v can approve: %v", p, err)
		}
	}
	// A record that got around SaveDesign and ApproveDesign does not count.
	mustAppend(t, s, Draft{Kind: KindApproval, From: implementer, ReplyTo: v.ID, Data: []byte(`{}`)})
	if _, err := mustState(t, s).ApprovedDesign(v.ID); !errors.Is(err, ErrRefused) {
		t.Errorf("approved by the implementer: %v", err)
	}

	in.From, in.Dir = designer, repo(t, t.TempDir(), "other")
	if _, err := s.SaveDesign(in); !errors.Is(err, ErrInvalid) {
		t.Errorf("a design for another project: %v", err)
	}
	if err := s.Disable(); err != nil {
		t.Fatal(err)
	}
	in.Dir = dir
	if _, err := s.SaveDesign(in); !errors.Is(err, ErrNotEnabled) {
		t.Errorf("save while off: %v", err)
	}
	if _, err := s.ApproveDesign(v.ID, user, false); !errors.Is(err, ErrNotEnabled) {
		t.Errorf("approve while off: %v", err)
	}
}

func TestApprovalIsForOneVersion(t *testing.T) {
	s, dir := designStore(t)
	in := DesignInput{From: designer, Dir: dir, Body: designBody("g", []string{"a"}, []string{"A"})}
	v1 := mustSave(t, s, in)
	sendable := func(id string) bool {
		_, err := mustState(t, s).ApprovedDesign(id)
		if err != nil && !errors.Is(err, ErrRefused) {
			t.Fatal(err)
		}
		return err == nil
	}
	if sendable(v1.ID) {
		t.Error("a draft can be sent")
	}
	if _, err := s.ApproveDesign(v1.ID, designer, false); !errors.Is(err, ErrRefused) {
		t.Errorf("the designer approved by itself: %v", err)
	}
	a1, err := s.ApproveDesign(v1.ID, designer, true)
	if err != nil || a1.By != designer || !a1.Told {
		t.Fatalf("got %+v, %v", a1, err)
	}
	if again, err := s.ApproveDesign(v1.ID, user, false); err != nil || again != a1 {
		t.Errorf("a second approval replaced the first: %+v, %v", again, err)
	}

	in.Previous = v1.ID // the same text: still another version
	v2 := mustSave(t, s, in)
	if !sendable(v1.ID) || sendable(v2.ID) {
		t.Errorf("version 1 %v, version 2 %v", sendable(v1.ID), sendable(v2.ID))
	}
	a2, err := s.ApproveDesign(v2.ID, user, true)
	if err != nil || a2.By != user || a2.Told || !sendable(v2.ID) {
		t.Errorf("got %+v, %v", a2, err)
	}

	in.Previous = v2.ID
	v3 := mustSave(t, s, in)
	in.Previous = v3.ID
	mustSave(t, s, in)
	if _, err := s.ApproveDesign(v3.ID, user, false); !errors.Is(err, ErrConflict) {
		t.Errorf("an old draft was approved: %v", err)
	}
	if _, err := s.ApproveDesign(NewID(), user, false); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown version: %v", err)
	}
}

func TestPreviewStoresNothing(t *testing.T) {
	s, dir := designStore(t)
	in := DesignInput{From: designer, Dir: dir, Body: designBody("본문", []string{"a"}, []string{"A"})}
	v1 := mustSave(t, s, in)
	in.Previous = v1.ID
	v2 := mustSave(t, s, in)
	before := dirNames(t, s.path("log"))
	p, err := mustState(t, s).PreviewDesign(v1.ID, implementer)
	if err != nil || p.To != implementer || p.Version.Version != 1 || p.Version.Body != in.Body || p.Newest != v2.ID {
		t.Errorf("got %+v, %v", p, err)
	}
	if after := dirNames(t, s.path("log")); !reflect.DeepEqual(after, before) {
		t.Errorf("the log changed: %v", after)
	}
	page, err := s.List(Query{To: implementer.ID})
	if err != nil || len(page.Records) != 0 {
		t.Errorf("the implementer has %+v, %v", page.Records, err)
	}
	if _, err := mustState(t, s).PreviewDesign(v1.ID, designer); !errors.Is(err, ErrInvalid) {
		t.Errorf("preview for a designer: %v", err)
	}
}

func TestPruneKeepsDesigns(t *testing.T) {
	s, dir := designStore(t)
	v := mustSave(t, s, DesignInput{From: designer, Dir: dir, Body: designBody("g", []string{"a"}, []string{"A"})})
	if _, err := s.ApproveDesign(v.ID, user, false); err != nil {
		t.Fatal(err)
	}
	if err := s.Prune(mustPlan(t, s, time.Now().Add(time.Hour))); err != nil {
		t.Fatal(err)
	}
	if _, err := mustState(t, s).ApprovedDesign(v.ID); err != nil {
		t.Error(err)
	}
}

func TestTextIsKeptByteForByte(t *testing.T) {
	s, dir := designStore(t)
	for name, body := range map[string]string{
		"korean and code": designBody("한글 \u1112\u1161\u11ab 🙂 <b>&\n\n```go\nfunc main() {\n\t// ## 목표\n}\n```", []string{"가/나.go"}, []string{"된다"}),
		"CRLF":            strings.ReplaceAll(designBody("a\n\n```\n한\n```", []string{"a"}, []string{"b"}), "\n", "\r\n"),
		"mixed, BOM":      "\ufeff" + designBody("a\r\nb\rc\u2028\x00\x1b[31m \t", []string{"a"}, []string{"b"}),
		"no last newline": strings.TrimSuffix(designBody("a", []string{"a"}, []string{"b"}), "\n"),
		"extra newlines":  "\n\n" + designBody("a", []string{"a"}, []string{"b"}) + "\n\n\n",
	} {
		t.Run(name, func(t *testing.T) {
			text, err := ReadDesign(strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			v, err := s.SaveDesign(DesignInput{From: designer, Dir: dir, Body: text})
			if err != nil {
				t.Fatal(err)
			}
			got, err := mustState(t, s).DesignVersion(v.ID)
			if err != nil || got.Body != body {
				t.Errorf("got %q, %v\nwant %q", got.Body, err, body)
			}
		})
	}
}

func TestLargestDesignIsStored(t *testing.T) {
	s, dir := designStore(t)
	var many []string
	for i := range maxConditions {
		many = append(many, strings.Repeat(`"`, i+1))
	}
	body := designBody("g", []string{"a"}, many)
	body += strings.Repeat("\x01", MaxBody-len(body))
	v, err := s.SaveDesign(DesignInput{From: designer, Dir: dir, Body: body})
	if err != nil || v.Body != body || len(v.Conditions) != maxConditions {
		t.Fatalf("%d conditions, %v", len(v.Conditions), err)
	}
}

func TestPathsStayInsideTheRepository(t *testing.T) {
	s, dir := designStore(t)
	out := mkdir(t, t.TempDir(), "out")
	write(t, "x", dir, "src", "a.go")
	mkdir(t, dir, ".git", "hooks")
	for name, target := range map[string]string{
		"abs": out, "rel": "../" + filepath.Base(dir) + "/..", "gone": "nowhere", "loop": "loop", "in": "src", "hooks": ".git/hooks", "src/deep": out,
	} {
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	save := func(dir, path string) error {
		_, err := s.SaveDesign(DesignInput{From: designer, Dir: dir, Body: designBody("g", []string{"ok", path}, []string{"c"})})
		return err
	}
	for _, path := range []string{"src/a.go", "src/new/file.go", "in/a.go", "src/*.go", "**", ".", "a*b/x"} {
		if err := save(dir, path); err != nil {
			t.Errorf("%s: %v", path, err)
		}
	}
	for _, path := range []string{"abs", "abs/x", "abs/*.go", "abs/new/x", "rel/x", "gone", "gone/x", "loop/x", "hooks/x", "src/deep/**", "src/a.go/x", "../x", "/etc"} {
		if p := problemsOf(t, save(dir, path)); len(p) != 1 || p[0].Line != 14 || p[0].Section != SectionFiles {
			t.Errorf("%s: %v", path, p)
		}
	}
	// The top of the checkout counts, not the directory of the caller.
	if err := save(filepath.Join(dir, "src"), "abs/x"); err == nil {
		t.Error("the path was tested against the working directory")
	}
}
