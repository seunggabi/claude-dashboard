package handoffcli

import (
	"bytes"
	"strings"
	"testing"
)

// Help has no effect, wherever it stands, and an unknown option is never taken for
// something else.
func TestOptionsOfEveryCommand(t *testing.T) {
	if alone(t) {
		return
	}
	newProject(t)
	size := logSize(t)
	for name := range commands {
		for _, args := range [][]string{{"--help"}, {"-h"}, {"x", "--help"}} {
			var out, errOut bytes.Buffer
			if code := Run(append(strings.Fields(name), args...), strings.NewReader("x"), &out, &errOut); code != 0 || !strings.HasPrefix(out.String(), "Usage: ") {
				t.Errorf("%s %v: exit %d, %s%s", name, args, code, out.String(), errOut.String())
			}
		}
		refuse(t, 2, "", append(strings.Fields(name), "--nope")...)
	}
	if n := logSize(t); n != size {
		t.Errorf("%d records were written", n-size)
	}
	var out, errOut bytes.Buffer // a session with that name
	if code := Run([]string{"link", "create", "--", "-h", "impl"}, nil, &out, &errOut); code != 5 || !strings.Contains(errOut.String(), "-h") {
		t.Errorf("after --: exit %d, %s%s", code, out.String(), errOut.String())
	}
}
