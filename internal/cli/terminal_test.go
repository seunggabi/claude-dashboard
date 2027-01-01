package cli

import (
	"os"
	"testing"

	"github.com/seunggabi/agent9s/internal/handoffcli"
)

// Nobody answers a prompt there, even though these are character devices. Treating
// /dev/null as a terminal made the first-run offer "decline" itself permanently.
func TestIsTerminalRejectsOtherDevices(t *testing.T) {
	for _, path := range []string{os.DevNull, "/dev/zero"} {
		f, err := os.OpenFile(path, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if handoffcli.IsTerminal(f) {
			t.Errorf("%s must not count as a terminal", path)
		}
	}
}

func TestIsTerminalRejectsPipesAndFiles(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if handoffcli.IsTerminal(r) || handoffcli.IsTerminal(w) {
		t.Fatal("a pipe must not count as a terminal")
	}

	file, err := os.CreateTemp(t.TempDir(), "plain")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if handoffcli.IsTerminal(file) {
		t.Fatal("a regular file must not count as a terminal")
	}
}
