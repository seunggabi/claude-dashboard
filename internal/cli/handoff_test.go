package cli

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The handoff commands run before everything that reads the terminal or writes
// under HOME.
func TestHandoffDispatch(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "agent9s")
	// A release version would write the version cache if dispatch came late.
	build := exec.Command("go", "build", "-ldflags", "-X main.version=v9.9.9", "-o", bin, "../../cmd/agent9s")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}
	home := t.TempDir()
	// A file shares its offset with the child, so it shows whether any of stdin
	// was read. No command reads it yet.
	design := filepath.Join(t.TempDir(), "design.md")
	if err := os.WriteFile(design, []byte("a design\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) (string, int) {
		cmd := exec.Command(bin, args...)
		cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "TMUX_TMPDIR=" + home}
		stdin, err := os.Open(design)
		if err != nil {
			t.Fatal(err)
		}
		defer stdin.Close()
		cmd.Stdin = stdin
		out, err := cmd.Output()
		if _, ok := err.(*exec.ExitError); err != nil && !ok {
			t.Fatal(err)
		}
		if read, err := stdin.Seek(0, io.SeekCurrent); err != nil || read != 0 {
			t.Errorf("%v read %d bytes of stdin, %v", args, read, err)
		}
		return string(out), cmd.ProcessState.ExitCode()
	}

	want := `{"version":1,"ok":true,"data":{"external":true}}` + "\n"
	if out, code := run("handoff", "whoami", "--json"); code != 0 || out != want {
		t.Errorf("whoami: exit %d, %q", code, out)
	}
	if out, code := run("handoff", "nope", "--json"); code != 2 || !strings.Contains(out, `"invalid_input"`) {
		t.Errorf("unknown command: exit %d, %q", code, out)
	}
	entries, err := os.ReadDir(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("handoff wrote under HOME: %v", entries)
	}
}
