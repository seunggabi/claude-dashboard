package handoff

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

var (
	designer    = Party{ID: "designer00000000", Name: "설계", Role: RoleDesigner}
	implementer = Party{ID: "implementer00000", Name: "impl", Role: RoleImplementer}
	linkA       = "linka00000000000"
	linkB       = "linkb00000000000"
)

func message(body string) Draft {
	return Draft{Kind: KindMessage, Link: linkA, From: designer, To: implementer, Body: body}
}

func TestRecordRoundTrip(t *testing.T) {
	id := NewID()
	want := Record{V: Version, ID: id, Seq: 7, Time: time.Now().UTC().Round(0), Draft: Draft{
		Key: "k", Kind: "result", Link: linkA, Task: "task000000000000", State: StateSubmitted,
		From: implementer, To: designer, ReplyTo: linkB,
		Body: "본문 <b>&\x00\x1b[31m\u2028 끝\n", Data: json.RawMessage(`{"files":["a<b"]}`),
	}}
	data, err := encode(want)
	if err != nil {
		t.Fatal(err)
	}
	got, bad := decode(want.logName(), data)
	if bad != nil {
		t.Fatalf("damaged: %+v", bad)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestDecodeRefuses(t *testing.T) {
	r := Record{V: Version, ID: NewID(), Seq: 1, Time: time.Now().UTC(), Draft: message("SECRET")}
	good, _ := encode(r)
	change := func(old, new string) string { return strings.Replace(string(good), old, new, 1) }
	for name, tc := range map[string]struct {
		data  string
		newer bool
	}{
		"newer version":   {change(`"v":1`, `"v":2`), true},
		"newer and other": {`{"v":9,"seq":"x"}`, true},
		"no version":      {change(`"v":1,`, ``), false},
		"cut":             {string(good[:len(good)/2]), false},
		"empty":           {"", false},
		"zeros":           {strings.Repeat("\x00", 100), false},
		"two records":     {string(good) + string(good), false},
		"not UTF-8":       {change("SECRET", "SECRET\xff"), false},
		"wrong type":      {change(`"SECRET"`, `["SECRET"]`), false},
		"other ID":        {change(r.ID, NewID()), false},
		"other seq":       {change(`"seq":1`, `"seq":2`), false},
		"other link":      {change(linkA, linkB), false},
		"unknown state":   {change(`"kind"`, `"task":"`+linkA+`","state":"asleep","kind"`), false},
		"no time":         {change(r.Time.Format(time.RFC3339Nano), "0001-01-01T00:00:00Z"), false},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.data == string(good) {
				t.Fatal("the case changes nothing")
			}
			_, bad := decode(r.logName(), []byte(tc.data))
			if bad == nil {
				t.Fatal("accepted")
			}
			if bad.Blocking != tc.newer || bad.ID != r.ID || bad.Seq != 1 || bad.Link != linkA {
				t.Errorf("got %+v", bad)
			}
			if strings.Contains(bad.Reason, "SECRET") {
				t.Errorf("reason quotes the body: %s", bad.Reason)
			}
		})
	}
}
