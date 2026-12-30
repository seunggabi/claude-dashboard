package handoff

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestDiffDesigns(t *testing.T) {
	s, dir := designStore(t)
	in := DesignInput{From: designer, Dir: dir, Body: designBody("old", []string{"a", "b"}, []string{"A", "B"})}
	diff := func(body string) DesignDiff {
		t.Helper()
		a := mustSave(t, s, in)
		next := in
		next.Previous, next.Body = a.ID, body
		b := mustSave(t, s, next)
		d, err := DiffDesigns(a, b)
		if err != nil || d.From != a.ID || d.To != b.ID {
			t.Fatalf("%+v, %v", d, err)
		}
		d.From, d.To = "", ""
		return d
	}
	for name, tc := range map[string]struct {
		body string
		want DesignDiff
	}{
		"same": {in.Body, DesignDiff{}},
		"all": {designBody("new", []string{"b", "c"}, []string{"B", "A2"}), DesignDiff{
			Goal:            &TextChange{"old", "new"},
			ConditionsAdded: []Condition{{"c3", "A2"}}, ConditionsRemoved: []Condition{{"c1", "A"}},
			PathsAdded: []string{"c"}, PathsRemoved: []string{"a"},
		}},
		"other sections": {strings.NewReplacer("None", "x", "go test", "go vet").Replace(in.Body), DesignDiff{Other: []string{SectionOutOfScope, SectionCommands}}},
		"order only":     {designBody("old", []string{"b", "a"}, []string{"B", "A"}), DesignDiff{Other: []string{"Other text"}}},
		"line ends":      {strings.ReplaceAll(in.Body, "\n", "\r\n"), DesignDiff{Other: []string{"Other text"}}},
	} {
		if got := diff(tc.body); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %+v, want %+v", name, got, tc.want)
		}
	}
	if _, err := DiffDesigns(mustSave(t, s, in), mustSave(t, s, in)); !errors.Is(err, ErrInvalid) {
		t.Errorf("two designs: %v", err)
	}
}
