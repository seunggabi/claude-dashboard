package handoffcli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
)

type reply struct {
	Version int             `json:"version"`
	OK      bool            `json:"ok"`
	Data    json.RawMessage `json:"data"`
	Error   *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func parseReply(t *testing.T, out string) reply {
	t.Helper()
	var r reply
	dec := json.NewDecoder(strings.NewReader(out))
	if err := dec.Decode(&r); err != nil {
		t.Fatalf("not JSON: %v: %q", err, out)
	}
	if dec.More() {
		t.Fatalf("more than one JSON value: %q", out)
	}
	if r.Version != 1 {
		t.Fatalf("version = %d in %q", r.Version, out)
	}
	return r
}

func failing(err error) map[string]command {
	return map[string]command{"thing do": {withoutEnable: true, run: func(invocation) (result, error) { return result{}, err }}}
}

func TestExitCodes(t *testing.T) {
	cases := []struct {
		err  error
		exit int
		code string
	}{
		{errors.New("boom"), 1, "error"},
		{Invalid("bad"), 2, "invalid_input"},
		{TimedOut("slow"), 3, "timeout"},
		{Refused("no"), 4, "refused"},
		{NotFound("gone"), 5, "not_found"},
		{Conflict("taken"), 6, "conflict"},
		{Storage("full"), 7, "storage"},
		{context.Canceled, 130, "interrupted"},
		{fmt.Errorf("task abc: %w", Refused("no")), 4, "refused"},
	}
	for _, c := range cases {
		var out, errOut bytes.Buffer
		got := dispatch(context.Background(), failing(c.err), []string{"thing", "do", "--json"}, nil, &out, &errOut)
		r := parseReply(t, out.String())
		if got != c.exit || r.OK || r.Error == nil || r.Error.Code != c.code {
			t.Errorf("%v: exit %d, reply %s; want exit %d, code %s", c.err, got, out.String(), c.exit, c.code)
		}
		if errOut.Len() != 0 {
			t.Errorf("%v: --json wrote to stderr: %q", c.err, errOut.String())
		}
	}
}

func TestSuccessAlwaysHasData(t *testing.T) {
	var out bytes.Buffer
	if got := dispatch(context.Background(), failing(nil), []string{"thing", "do", "--json"}, nil, &out, io.Discard); got != 0 {
		t.Errorf("exit = %d", got)
	}
	if want := `{"version":1,"ok":true,"data":{}}` + "\n"; out.String() != want {
		t.Errorf("reply = %q, want %q", out.String(), want)
	}
}

func TestInterruptWinsOverTheFailureItCaused(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out bytes.Buffer
	if got := dispatch(ctx, failing(errors.New("signal: killed")), []string{"thing", "do"}, nil, io.Discard, &out); got != 130 {
		t.Errorf("exit = %d, want 130", got)
	}
}

func TestDispatch(t *testing.T) {
	var seen []string
	table := map[string]command{
		"note":     {withoutEnable: true, run: func(in invocation) (result, error) { seen = append([]string{"note"}, in.args...); return result{}, nil }},
		"note add": {withoutEnable: true, run: func(in invocation) (result, error) { seen = append([]string{"add"}, in.args...); return result{}, nil }},
	}
	for args, want := range map[string]string{
		"note add x":         "add x",
		"--json note add x":  "add x",
		"note x":             "note x",
		"note add -- --json": "add -- --json",
	} {
		if got := dispatch(context.Background(), table, strings.Fields(args), nil, io.Discard, io.Discard); got != 0 {
			t.Errorf("%q: exit %d", args, got)
		}
		if strings.Join(seen, " ") != want {
			t.Errorf("%q: ran %q, want %q", args, seen, want)
		}
	}
}

func TestUnknownCommandAndHelp(t *testing.T) {
	for _, args := range [][]string{nil, {"nope"}} {
		var out, errOut bytes.Buffer
		if got := Run(args, nil, &out, &errOut); got != 2 {
			t.Errorf("%v: exit %d, want 2", args, got)
		}
		if out.Len() != 0 || !strings.Contains(errOut.String(), "Usage:") {
			t.Errorf("%v: stdout %q, stderr %q", args, out.String(), errOut.String())
		}
		out.Reset()
		if got := Run(append(args, "--json"), nil, &out, io.Discard); got != 2 {
			t.Errorf("%v --json: exit %d, want 2", args, got)
		}
		if r := parseReply(t, out.String()); r.Error == nil || r.Error.Code != "invalid_input" {
			t.Errorf("%v --json: %s", args, out.String())
		}
	}
	var out bytes.Buffer
	if got := Run([]string{"--help"}, nil, &out, io.Discard); got != 0 || !strings.Contains(out.String(), "Usage:") {
		t.Errorf("--help: exit %d, %q", got, out.String())
	}
}

func TestVisible(t *testing.T) {
	for in, want := range map[string]string{
		"plain 한글 ✓\n\tnext":                         "plain 한글 ✓\n\tnext",
		"\x1b[31mred":                                `\x1b[31mred`,
		"a\rb\x00c\x07\x7f":                          `a\x0db\x00c\x07\x7f`,
		"\u009b2J\u0085":                             `\u009b2J\u0085`,
		"\u202egnp.exe\u2066x":                       `\u202egnp.exe\u2066x`,
		"\u200e\u200f\u061c":                         `\u200e\u200f\u061c`,
		"a\u2028b\u2029c\u200bd\ufeffe\u00adf":       `a\u2028b\u2029c\u200bd\ufeffe\u00adf`,
		"a\u3164b\u115f\u1160c\uffa0d\u2800":         `a\u3164b\u115f\u1160c\uffa0d\u2800`,
		"⠁\U000e00ff\U000e0100\U000e01ef\U000e01f0ㅏ": "⠁\U000e00ff" + `\U000e0100\U000e01ef` + "\U000e01f0ㅏ",
		"x\U000e0041\U000e007f":                      `x\U000e0041\U000e007f`,
		"\u1112\u1161\u11ab 한글 👍🏽 ❤\ufe0f 🇰🇷":        "\u1112\u1161\u11ab 한글 👍🏽 ❤\ufe0f 🇰🇷",
		"👨\u200d👩":                                   `👨\u200d👩`,
		"raw\x9b\xff":                                `raw\x9b\xff`,
		"already \ufffd replaced":                    "already \ufffd replaced",
	} {
		if got := Visible(in); got != want {
			t.Errorf("Visible(%q) = %q, want %q", in, got, want)
		}
	}
	if got := cell("a\nb\tc"); got != `a\x0ab\x09c` {
		t.Errorf("cell = %q", got)
	}
}

func TestJSONKeepsExactTextEscaped(t *testing.T) {
	text := "\x1b[31m\x7f\u009b\u202e한글\u2028\u200b\u3164\U000e0100\U000e0041👍\n"
	out, err := marshal(map[string]string{"body": text})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range strings.TrimSuffix(string(out), "\n") {
		if isHidden(r) {
			t.Errorf("raw %U in %q", r, out)
		}
	}
	var back map[string]string
	if err := json.Unmarshal(out, &back); err != nil || back["body"] != text {
		t.Errorf("round trip = %q, %v", back["body"], err)
	}
}

func TestErrorTextIsMadeVisible(t *testing.T) {
	var errOut bytes.Buffer
	dispatch(context.Background(), failing(errors.New("bad \x1b]0;x\x07")), []string{"thing", "do"}, nil, io.Discard, &errOut)
	if strings.ContainsAny(errOut.String(), "\x1b\x07") {
		t.Errorf("stderr = %q", errOut.String())
	}
}
