package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// fake is a tmux and a ps that say what the files in dir hold. tmux lists the file
// "list.N" for its Nth list, or else "list", see row.
type fake struct {
	t   *testing.T
	dir string
}

const fakeTmux = `case "$*" in
*list-sessions*)
	n=$(($(cat "$D/lists" 2>/dev/null || echo 0) + 1)); echo $n >"$D/lists"
	if [ -f "$D/list.$n" ]; then sed "s/|NOW|/|$(date +%s)|/" "$D/list.$n"; else cat "$D/list"; fi ;;
*list-panes*) for n in 0 1 2 3; do echo "\$$n 1 100 zsh"; done ;;
*capture-pane*) cat "$D/screen" ;;
esac`

func newFake(t *testing.T) *fake {
	t.Helper()
	f := &fake{t: t, dir: t.TempDir()}
	t.Setenv("HOME", f.dir)
	t.Setenv("TMUX", "")
	t.Setenv("PATH", filepath.Join(f.dir, "bin")+":/usr/bin:/bin")
	f.program("tmux", fakeTmux)
	f.program("ps", `cat "$D/ps"`)
	f.write("ps", "PID PPID TTY %CPU %MEM ARGS\n100 1 ttys900 0.0 0.0 claude\n")
	f.write("screen", "SECRET-SCREEN done\n")
	f.write("list", "")

	limit, pause := lookTimeout, secondLook
	lookTimeout, secondLook = 5*time.Second, 50*time.Millisecond
	t.Cleanup(func() { lookTimeout, secondLook = limit, pause })
	return f
}

func (f *fake) write(name, text string) {
	f.t.Helper()
	path := filepath.Join(f.dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fake) program(name, script string) {
	f.t.Helper()
	f.write("bin/"+name, "#!/bin/sh\nD='"+f.dir+"'\n"+script+"\n")
}

type row struct {
	name, state, path string
	quiet             time.Duration // since the last output
	now               bool          // instead of quiet: output as the list is read
}

func listing(rows ...row) string {
	var names, rest strings.Builder
	for i, r := range rows {
		fmt.Fprintf(&names, "N|$%d|%s\n", i, r.name)
		at := strconv.FormatInt(time.Now().Add(-r.quiet).Unix(), 10)
		if r.now {
			at = "NOW" // fakeTmux writes the time
		}
		fmt.Fprintf(&rest, "S|$%d|1700000000:77|0|1|%s|%s|%s\n", i, at, r.state, r.path)
	}
	return names.String() + rest.String()
}

func (f *fake) connect() *mcp.ClientSession {
	f.t.Helper()
	ctx := context.Background()
	r := &reader{}
	here, there := mcp.NewInMemoryTransports()
	server, err := newServer("v1", r).Connect(ctx, there, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	client, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "v1"}, nil).Connect(ctx, here, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() {
		_ = client.Close()
		_ = server.Wait()
		r.close()
	})
	return client
}

// call returns the text of the answer, and decodes it into out unless it is an error.
func call(t *testing.T, c *mcp.ClientSession, tool string, args map[string]any, out any) (text string, failed bool) {
	t.Helper()
	res, err := c.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Errorf("%s: %v", tool, err)
		return "", true
	}
	text = res.Content[0].(*mcp.TextContent).Text
	if !res.IsError && out != nil {
		if err := json.Unmarshal([]byte(text), out); err != nil {
			t.Errorf("%s: %v in %s", tool, err, text)
		}
	}
	return text, res.IsError
}

func names(l listOutput) string {
	var out []string
	for _, s := range l.Sessions {
		out = append(out, s.Name+"="+s.Status)
	}
	return strings.Join(out, " ")
}

func now(state string) string { return state + ":" + strconv.FormatInt(time.Now().Unix(), 10) }

func TestTools(t *testing.T) {
	f := newFake(t)
	f.write("list", listing(
		row{name: "cd-ask", state: now("waiting"), path: "/w/ask"},
		row{name: "cd-api", state: now("active"), path: "/w/api"},
		row{name: "cd-old", quiet: time.Hour, path: "/w/old"},
	))
	c := f.connect()

	tools, err := c.ListTools(context.Background(), nil)
	if err != nil || len(tools.Tools) != 3 {
		t.Fatalf("tools: %v, %v", tools, err)
	}
	for _, tool := range tools.Tools {
		if a := tool.Annotations; a == nil || !a.ReadOnlyHint || a.DestructiveHint == nil || *a.DestructiveHint {
			t.Errorf("%s is not marked as read-only", tool.Name)
		}
	}

	for _, tt := range []struct {
		args map[string]any
		want string
	}{
		{nil, "cd-ask=waiting cd-api=active cd-old=idle"},
		{map[string]any{"status": "waiting"}, "cd-ask=waiting"},
		{map[string]any{"text": "W/API"}, "cd-api=active"},
		{map[string]any{"cli": "codex"}, ""},
		{map[string]any{"cli": "claude", "status": "idle"}, "cd-old=idle"},
	} {
		var got listOutput
		if text, _ := call(t, c, "list_sessions", tt.args, &got); names(got) != tt.want || !got.Complete || got.Sessions == nil {
			t.Errorf("%v: got %s, want %q", tt.args, text, tt.want)
		}
	}
	for _, args := range []map[string]any{{"status": "working"}, {"cli": "gemini"}} {
		if text, failed := call(t, c, "list_sessions", args, nil); !failed || !strings.Contains(text, "want one of") {
			t.Errorf("%v: got %s", args, text)
		}
	}

	var counts countOutput
	call(t, c, "session_counts", nil, &counts)
	if counts.Waiting != 1 || counts.Active != 1 || counts.Idle != 1 || counts.Total != 3 {
		t.Errorf("counts: %+v", counts)
	}
	if text, failed := call(t, c, "get_session", map[string]any{"name": "cd-none"}, nil); !failed || !strings.Contains(text, "cd-none") {
		t.Errorf("a session that does not exist: %s", text)
	}
}

// What another session wrote is named as such, is short and has nothing hidden in it. Its
// screen and its last prompt are never shown.
func TestTextOfAnotherSession(t *testing.T) {
	f := newFake(t)
	work := filepath.Join(f.dir, "work")
	f.write("list", listing(row{name: "cd-api", quiet: time.Hour, path: work}, row{name: "cd-two", quiet: time.Hour, path: work + "2"}))
	c := f.connect()

	var got getOutput
	if text, _ := call(t, c, "get_session", map[string]any{"name": "cd-api"}, &got); got.Conversation != nil || !strings.Contains(text, "not known") {
		t.Errorf("without a log: %s", text)
	}

	todos := []map[string]string{{"content": "done long ago", "status": "completed"}}
	for i := range maxTodos + 5 {
		todos = append(todos, map[string]string{"content": fmt.Sprintf("step %d\nnext\u202e line", i), "status": "pending"})
	}
	var log strings.Builder
	for _, line := range []any{
		map[string]any{"type": "user", "message": map[string]any{"content": "SECRET-PROMPT"}},
		map[string]any{"type": "ai-title", "aiTitle": "Fix\x1b[31m the\U000e0041 API " + strings.Repeat("x", 1000)},
		map[string]any{"type": "assistant", "message": map[string]any{"content": []any{
			map[string]any{"type": "tool_use", "id": "1", "name": "TodoWrite", "input": map[string]any{"todos": todos}}}}},
	} {
		b, _ := json.Marshal(line)
		log.Write(append(b, '\n'))
	}
	project := regexp.MustCompile("[^a-zA-Z0-9]").ReplaceAllString(work, "-")
	f.write(".claude/projects/"+project+"/a.jsonl", log.String())

	got = getOutput{}
	text, _ := call(t, c, "get_session", map[string]any{"name": "cd-api"}, &got)
	if got.Conversation == nil {
		t.Fatalf("no title: %s", text)
	}
	title := got.Conversation.Title
	if !strings.HasPrefix(title, "Fix[31m the API xxx") || len([]rune(title)) != maxText {
		t.Errorf("title %q", title)
	}
	if n := len(got.Conversation.Todos); n != maxTodos || got.Conversation.MoreTodos != 5 || got.Conversation.Todos[0].Text != "step 0 next line" {
		t.Errorf("%d todos and %d more: %+v", n, got.Conversation.MoreTodos, got.Conversation.Todos)
	}
	if !strings.Contains(text, `"text_from_that_session"`) || strings.Contains(text, "SECRET") {
		t.Errorf("answer: %s", text)
	}
}

// The first answer of a fresh server has no earlier look to correct it.
func TestFirstAnswer(t *testing.T) {
	quiet := []row{{name: "cd-api", quiet: 5 * time.Second, path: "/w/api"}}
	for _, tt := range []struct {
		name          string
		first, second []row
		screen        string // "" is a pane that cannot be read
		want          string
	}{
		{"a short silence", quiet, []row{{name: "cd-api", now: true, path: "/w/api"}}, "x", "cd-api=active"},
		{"silent only the second time", []row{{name: "cd-api", quiet: -time.Second, path: "/w/api"}, {name: "cd-b", quiet: 5 * time.Second}}, []row{{name: "cd-api", quiet: 3 * time.Second, path: "/w/api"}, {name: "cd-b", quiet: 5 * time.Second}}, "x", "cd-api=active cd-b=idle"},
		{"really idle", quiet, quiet, "x", "cd-api=idle"},
		{"no pane", quiet, quiet, "", "cd-api=unknown"},
		{"a busy tmux looks like none", nil, quiet, "x", "cd-api=idle"},
		{"no session in tmux", nil, nil, "x", "terminal/ttys900=terminal"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFake(t)
			if tt.screen == "" {
				f.program("tmux", strings.Replace(fakeTmux, `cat "$D/screen"`, "exit 1", 1))
			}
			c := f.connect()
			// Only now: a session is active for two seconds from these times.
			f.write("list.1", listing(tt.first...))
			f.write("list.2", listing(tt.second...))
			var got listOutput
			text, failed := call(t, c, "list_sessions", nil, &got)
			if failed || names(got) != tt.want {
				t.Errorf("got %s, want %q", text, tt.want)
			}
			// An empty tmux answered, so nothing is missing.
			if !got.Complete || (tt.screen == "") != (len(got.Notes) > 0) {
				t.Errorf("complete and notes: %s", text)
			}
		})
	}
}

func TestNoAnswer(t *testing.T) {
	all := map[string]map[string]any{"list_sessions": nil, "get_session": {"name": "cd-api"}, "session_counts": nil}

	t.Run("hangs", func(t *testing.T) {
		f := newFake(t)
		lookTimeout = time.Second
		f.program("tmux", `echo x >>"$D/started"; exec sleep 60`)
		c := f.connect()
		start := time.Now()
		var wg sync.WaitGroup
		for range 5 {
			for tool, args := range all {
				wg.Go(func() {
					if text, failed := call(t, c, tool, args, nil); !failed || !strings.Contains(text, "did not answer in time") {
						t.Errorf("%s: %s", tool, text)
					}
				})
			}
		}
		wg.Wait()
		if took := time.Since(start); took > 4*time.Second {
			t.Errorf("the calls took %s", took)
		}
		if b, _ := os.ReadFile(filepath.Join(f.dir, "started")); len(b) > 4 {
			t.Errorf("15 calls at once started tmux %d times", len(b)/2)
		}
	})

	// A list that lacks a session, or the status of one, is not given as if it did not.
	t.Run("a session hangs", func(t *testing.T) {
		f := newFake(t)
		lookTimeout = 8 * time.Second // longer than tmux gets for one call
		f.program("tmux", `case "$*" in
*'list-panes -a'*) exit 1 ;;
*'list-panes -s -t $1'*) exec sleep 60 ;;
*list-panes*) echo '$0 1 100 zsh'; exit ;;
esac
`+fakeTmux)
		f.write("list", listing(row{name: "cd-api", path: "/w/api"}, row{name: "own", path: "/w/own"}))
		c := f.connect()
		var wg sync.WaitGroup
		for tool, args := range all {
			wg.Go(func() {
				if text, failed := call(t, c, tool, args, nil); !failed || !strings.Contains(text, "did not answer in time") {
					t.Errorf("%s: %s", tool, text)
				}
			})
		}
		wg.Wait()
	})

	t.Run("no screen", func(t *testing.T) {
		f := newFake(t)
		f.program("tmux", strings.Replace(fakeTmux, `cat "$D/screen"`, "exit 1", 1))
		f.write("list", listing(row{name: "cd-api", quiet: time.Hour, path: "/w/api"}))
		var counts countOutput
		if text, failed := call(t, f.connect(), "session_counts", nil, &counts); failed || counts.Unknown != 1 || counts.Idle != 0 || counts.Total != 1 {
			t.Errorf("session_counts: %s", text)
		}
	})

	t.Run("fails", func(t *testing.T) {
		f := newFake(t)
		f.program("tmux", `echo "protocol version mismatch" >&2; exit 1`)
		c := f.connect()
		for tool, args := range all {
			if text, failed := call(t, c, tool, args, nil); !failed || !strings.Contains(text, "protocol version mismatch") {
				t.Errorf("%s: %s", tool, text)
			}
		}
	})

	t.Run("no server", func(t *testing.T) {
		f := newFake(t)
		f.write("ps", "PID PPID TTY %CPU %MEM ARGS\n")
		none := `{ echo "no server running on /tmp/x" >&2; exit 1; }`
		f.program("tmux", none)
		c := f.connect()
		const note = "No tmux server was found"
		var list listOutput
		if text, failed := call(t, c, "list_sessions", nil, &list); failed || list.Sessions == nil || len(list.Sessions) > 0 || list.Complete || !strings.Contains(text, note) {
			t.Errorf("list_sessions: %s", text)
		}
		var counts countOutput
		if text, failed := call(t, c, "session_counts", nil, &counts); failed || counts.Total != 0 || counts.Complete || !strings.Contains(text, note) {
			t.Errorf("session_counts: %s", text)
		}
		if text, failed := call(t, c, "get_session", map[string]any{"name": "cd-api"}, nil); !failed || !strings.Contains(text, note) {
			t.Errorf("get_session: %s", text)
		}

		// Sessions outside tmux are listed all the same.
		f.write("ps", "PID PPID TTY %CPU %MEM ARGS\n100 1 ttys900 0.0 0.0 claude\n")
		list = listOutput{}
		if text, failed := call(t, c, "list_sessions", nil, &list); failed || names(list) != "terminal/ttys900=terminal" || list.Complete || !strings.Contains(text, note) {
			t.Errorf("with a session outside tmux: %s", text)
		}

		// The second look finds the server that was too busy for the first.
		f.program("tmux", `[ -f "$D/asked" ] || { : >"$D/asked"; `+strings.Trim(none, "{}")+" }\n"+fakeTmux)
		f.write("list", listing(row{name: "cd-api", quiet: time.Hour, path: "/w/api"}))
		list = listOutput{}
		if text, failed := call(t, c, "list_sessions", nil, &list); failed || names(list) != "cd-api=idle" || !list.Complete || len(list.Notes) > 0 {
			t.Errorf("after a busy moment: %s", text)
		}
	})

	t.Run("not installed", func(t *testing.T) {
		f := newFake(t)
		c := f.connect()
		t.Setenv("PATH", "/nowhere/bin")
		for tool, args := range all {
			if text, failed := call(t, c, tool, args, nil); !failed || !strings.Contains(text, "tmux was not found in PATH: install tmux, or set PATH") || strings.Contains(text, "/nowhere") {
				t.Errorf("%s: %s", tool, text)
			}
		}
	})

	t.Run("no processes", func(t *testing.T) {
		f := newFake(t)
		f.program("ps", "exit 1")
		f.write("list", listing(row{name: "cd-api", path: "/w/api"}, row{name: "own", path: "/w/own"}))
		var got listOutput
		text, failed := call(t, f.connect(), "list_sessions", nil, &got)
		if failed || got.Complete || len(got.Notes) == 0 || names(got) != "cd-api=active" || got.Sessions[0].CLI != "unknown" {
			t.Errorf("got %s", text)
		}
	})
}

// A call that the client cancels leaves no tmux behind, and the next one works.
func TestCancel(t *testing.T) {
	f := newFake(t)
	f.program("tmux", `echo $$ >"$D/pid.new"; mv "$D/pid.new" "$D/pid"; exec sleep 60`)
	c := f.connect()
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	go func() {
		_, err := c.CallTool(ctx, &mcp.CallToolParams{Name: "list_sessions"})
		ended <- err
	}()
	pid := 0
	for start := time.Now(); pid == 0 && time.Since(start) < 4*time.Second; time.Sleep(10 * time.Millisecond) {
		b, _ := os.ReadFile(filepath.Join(f.dir, "pid"))
		pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
	}
	if pid == 0 {
		t.Fatal("tmux was not started")
	}
	cancel()
	if err := <-ended; !errors.Is(err, context.Canceled) {
		t.Errorf("the call ended with %v", err)
	}
	for start := time.Now(); !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH); time.Sleep(10 * time.Millisecond) {
		if time.Since(start) > 2*time.Second {
			t.Fatal("tmux still runs")
		}
	}
	f.program("tmux", fakeTmux)
	f.write("list", listing(row{name: "cd-api", path: "/w/api"}))
	var got listOutput
	if text, _ := call(t, c, "list_sessions", nil, &got); names(got) != "cd-api=active" {
		t.Errorf("the next call: %s", text)
	}
}

// Callers that come and go do not end the look of one that stays.
func TestCancelOfOthers(t *testing.T) {
	f := newFake(t)
	f.write("list", listing(row{name: "cd-api", path: "/w/api"}))
	c := f.connect()
	var wg sync.WaitGroup
	for i := range 60 {
		wg.Go(func() {
			if i%2 == 0 {
				ctx, cancel := context.WithTimeout(context.Background(), time.Duration(i)*time.Millisecond)
				defer cancel()
				_, _ = c.CallTool(ctx, &mcp.CallToolParams{Name: "list_sessions"})
				return
			}
			time.Sleep(time.Duration(i) * time.Millisecond)
			var got listOutput
			if text, _ := call(t, c, "list_sessions", nil, &got); names(got) != "cd-api=active" {
				t.Errorf("got %s", text)
			}
		})
	}
	wg.Wait()
}

// The shell of a codex session stays when codex ends. Its name says nothing about the CLI.
func TestEndedAgent(t *testing.T) {
	f := newFake(t)
	f.write("list", listing(row{name: "cd-rev", quiet: time.Hour, path: "/w/rev"}))
	c := f.connect()
	clis := func(cli string) string {
		var got listOutput
		call(t, c, "list_sessions", map[string]any{"cli": cli}, &got)
		out := ""
		for _, s := range got.Sessions {
			out += s.Name + "=" + s.CLI
		}
		return out
	}
	f.write("ps", "PID PPID TTY %CPU %MEM ARGS\n100 1 ttys900 0.0 0.0 sh\n101 100 ttys900 0.0 0.0 codex\n")
	if got := clis("codex"); got != "cd-rev=codex" {
		t.Errorf("while codex runs: %q", got)
	}
	f.write("ps", "PID PPID TTY %CPU %MEM ARGS\n100 1 ttys900 0.0 0.0 sh\n")
	for range 2 {
		if got := clis("claude") + clis("codex") + clis("unknown"); got != "cd-rev=unknown" {
			t.Errorf("after codex ended: %q", got)
		}
		f.program("ps", "exit 1") // what was a guess stays one
	}
	var got getOutput
	if text, _ := call(t, c, "get_session", map[string]any{"name": "cd-rev"}, &got); got.Session.CLI != "unknown" || !strings.Contains(text, "may have ended") {
		t.Errorf("get_session: %s", text)
	}
}

// The log is found by directory, so a session whose CLI is not known may have written it.
func TestNeighbours(t *testing.T) {
	f := newFake(t)
	work := filepath.Join(f.dir, "work")
	project := regexp.MustCompile("[^a-zA-Z0-9]").ReplaceAllString(work, "-")
	f.write(".claude/projects/"+project+"/a.jsonl", `{"type":"ai-title","aiTitle":"Fix the API"}`+"\n")
	f.program("tmux", strings.Replace(fakeTmux, `*list-panes*)`, `*list-panes*) printf '$0 1 100 zsh\n$1 1 200 zsh\n' ;;`+"\n*list-panes*)", 1))
	c := f.connect()
	for _, tt := range []struct {
		other, path string
		want        bool
	}{
		{"claude", work, true},
		{"sh", work, true},
		{"codex", work, false},
		{"sh", work + "2", false},
	} {
		f.write("ps", "PID PPID TTY %CPU %MEM ARGS\n100 1 ttys900 0.0 0.0 claude\n200 1 ttys901 0.0 0.0 "+tt.other+"\n")
		f.write("list", listing(row{name: "cd-api", quiet: time.Hour, path: work}, row{name: "cd-two", quiet: time.Hour, path: tt.path}))
		var got getOutput
		text, failed := call(t, c, "get_session", map[string]any{"name": "cd-api"}, &got)
		if failed || got.Conversation == nil || strings.Contains(text, "may belong to one of them") != tt.want {
			t.Errorf("%s in %s: %s", tt.other, tt.path, text)
		}
	}
}

func TestLineReader(t *testing.T) {
	long := `"` + strings.Repeat("x", 100_000) + `"`
	for _, tt := range []struct {
		in, want string
		errors   int
	}{
		{"{}\n[1]\r\n\n \n" + long + "\n2", "{}\n[1]\n" + long + "\n2\n", 0},
		{"{\n{} {}\nwords\n{}\n{\"a\":", "{}\n", 4},
	} {
		var out strings.Builder
		got, err := io.ReadAll(newLineReader(io.NopCloser(strings.NewReader(tt.in)), &out))
		if err != nil || string(got) != tt.want || out.String() != strings.Repeat(parseError, tt.errors) {
			t.Errorf("%.40q: got %.80q, %v, errors %q", tt.in, got, err, out.String())
		}
	}
	tooLong := strings.NewReader(strings.Repeat("x", mcp.DefaultMaxLineLength+1))
	if _, err := io.ReadAll(newLineReader(io.NopCloser(tooLong), io.Discard)); err == nil {
		t.Error("a line without an end is read forever")
	}
}
