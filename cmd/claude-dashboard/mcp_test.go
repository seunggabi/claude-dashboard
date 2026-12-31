package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// buildInto puts the real program into the sandbox, as a release is built: with a version,
// which makes the other commands write the version cache.
func (s *sandbox) buildInto() {
	s.t.Helper()
	path := filepath.Join(s.bin, "claude-dashboard")
	if err := os.Remove(path); err != nil {
		s.t.Fatal(err)
	}
	if out, err := exec.Command("go", "build", "-ldflags", "-X main.version=v9.9.9", "-o", path, ".").CombinedOutput(); err != nil {
		s.t.Fatalf("go build: %v\n%s", err, out)
	}
}

// files lists everything in HOME, with size and time.
func (s *sandbox) files() []string {
	s.t.Helper()
	var files []string
	err := filepath.WalkDir(s.home, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == filepath.Join(s.home, "tmux.log") { // of the tmux wrapper
			return err
		}
		info, err := d.Info()
		if err == nil {
			files = append(files, fmt.Sprint(path, info.Size(), info.ModTime()))
		}
		return err
	})
	if err != nil {
		s.t.Fatal(err)
	}
	return files
}

// The protocol by hand, line by line, with nothing between the test and stdout.
func TestMCPRoundTrip(t *testing.T) {
	s := newSandbox(t)
	s.isolate()
	s.run("new", "api")
	s.run("new", "rev", "--cli", "codex")
	if got := s.sessions(); len(got) != 2 {
		t.Fatalf("sessions: %v", got)
	}
	s.buildInto()
	before := s.files()

	cmd := exec.Command(filepath.Join(s.bin, "claude-dashboard"), "mcp")
	cmd.Dir = s.work
	for _, v := range s.env {
		if !strings.HasPrefix(v, "CLAUDE_DASHBOARD_NO_SETUP=") { // a first run
			cmd.Env = append(cmd.Env, v)
		}
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	limit := time.AfterFunc(time.Minute, func() { _ = cmd.Process.Kill() })
	defer limit.Stop()

	in, out := json.NewEncoder(stdin), bufio.NewReader(stdout)
	id := 0
	request := func(method string, params any, result any) {
		t.Helper()
		id++
		if err := in.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
			t.Fatal(err)
		}
		line, err := out.ReadBytes('\n')
		var answer struct {
			Version string          `json:"jsonrpc"`
			ID      int             `json:"id"`
			Result  json.RawMessage `json:"result"`
		}
		if err != nil || json.Unmarshal(line, &answer) != nil || answer.Version != "2.0" || answer.ID != id ||
			json.Unmarshal(answer.Result, result) != nil {
			t.Fatalf("%s: got %q, %v, stderr %q", method, line, err, stderr.String())
		}
	}

	var hello struct {
		ServerInfo struct{ Name, Version string }
	}
	request("initialize", map[string]any{
		"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "test", "version": "1"},
	}, &hello)
	if hello.ServerInfo.Name != "claude-dashboard" || hello.ServerInfo.Version != "v9.9.9" {
		t.Errorf("server: %+v", hello)
	}
	if err := in.Encode(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}); err != nil {
		t.Fatal(err)
	}

	var list struct {
		Tools []struct {
			Name        string
			Annotations struct{ ReadOnlyHint bool }
		}
	}
	request("tools/list", map[string]any{}, &list)
	var tools []string
	for _, tool := range list.Tools {
		tools = append(tools, tool.Name)
		if !tool.Annotations.ReadOnlyHint {
			t.Errorf("%s is not marked as read-only", tool.Name)
		}
	}
	if slices.Sort(tools); strings.Join(tools, " ") != "get_session list_sessions session_counts" {
		t.Errorf("tools: %v", tools)
	}

	type info struct{ Name, CLI, Status, Path string }
	var answer struct {
		IsError           bool
		StructuredContent struct {
			Sessions []info
			Session  info
			Total    int
			Complete bool
		}
	}
	tool := func(name string, args any) {
		t.Helper()
		request("tools/call", map[string]any{"name": name, "arguments": args}, &answer)
		if answer.IsError || !answer.StructuredContent.Complete {
			t.Errorf("%s: %+v", name, answer)
		}
	}
	work, err := filepath.EvalSymlinks(s.work)
	if err != nil {
		t.Fatal(err)
	}
	tool("list_sessions", map[string]any{})
	if got := answer.StructuredContent.Sessions; len(got) != 2 || got[0].Name != "cd-api" || got[0].CLI != "claude" ||
		got[1].Name != "cd-rev" || got[1].CLI != "codex" {
		t.Errorf("sessions: %+v", got)
	}
	tool("get_session", map[string]any{"name": "cd-rev"})
	if got := answer.StructuredContent.Session; got.Name != "cd-rev" || got.Status == "unknown" || got.Path != work && got.Path != s.work {
		t.Errorf("session: %+v", got)
	}
	tool("session_counts", map[string]any{})
	if got := answer.StructuredContent.Total; got != 2 {
		t.Errorf("total: %d", got)
	}

	closed := time.Now()
	_ = stdin.Close()
	rest, _ := io.ReadAll(out)
	if err := cmd.Wait(); err != nil || len(rest) > 0 || stderr.Len() > 0 {
		t.Errorf("the end: %v, stdout %q, stderr %q", err, rest, stderr.String())
	}
	if took := time.Since(closed); took > 5*time.Second {
		t.Errorf("the server ended %s after stdin", took)
	}
	if after := s.files(); !slices.Equal(before, after) {
		t.Errorf("files before: %v\nafter: %v", before, after)
	}
	if got := s.sessions(); len(got) != 2 {
		t.Errorf("sessions afterwards: %v", got)
	}
}

func TestMCPArguments(t *testing.T) {
	s := newSandbox(t)
	if out := s.run("mcp", "--help"); !strings.HasPrefix(out, "claude-dashboard - ") {
		t.Errorf("mcp --help: %s", out)
	}
	for _, arg := range []string{"serve", "--port", "--"} {
		if out := s.run("mcp", arg); !strings.HasPrefix(out, "Error: ") || !strings.Contains(out, arg) {
			t.Errorf("mcp %s: %s", arg, out)
		}
	}
}

// The end of the built program, and its answer to a line that is no JSON.
func TestMCPEnd(t *testing.T) {
	s := newSandbox(t)
	s.buildInto()
	pidFile := filepath.Join(s.home, "tmux.pid")
	for name, text := range map[string]string{
		"tmux": `echo $$ >"$HOME/pid.new"; mv "$HOME/pid.new" "$HOME/tmux.pid"; exec sleep 60`,
		"ps":   "echo PID PPID TTY CPU MEM ARGS",
	} {
		if err := os.WriteFile(filepath.Join(s.bin, name), []byte("#!/bin/sh\n"+text+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	const hello = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
`
	start := func(t *testing.T) (cmd *exec.Cmd, send func(string), read func() string) {
		cmd = exec.Command(filepath.Join(s.bin, "claude-dashboard"), "mcp")
		cmd.Env, cmd.Dir = s.env, s.work
		stdin, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		limit := time.AfterFunc(20*time.Second, func() { _ = cmd.Process.Kill() })
		t.Cleanup(func() { limit.Stop(); _ = cmd.Process.Kill() })
		out := bufio.NewReader(stdout)
		send = func(text string) {
			if _, err := io.WriteString(stdin, text); err != nil {
				t.Error(err)
			}
		}
		read = func() string { line, _ := out.ReadString('\n'); return line }
		send(hello)
		if line := read(); !strings.Contains(line, `"id":1`) {
			t.Fatalf("initialize: %q", line)
		}
		return cmd, send, read
	}

	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT} {
		t.Run(sig.String(), func(t *testing.T) {
			_ = os.Remove(pidFile)
			cmd, send, _ := start(t)
			send(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"session_counts","arguments":{}}}` + "\n")
			pid := 0
			for begin := time.Now(); pid == 0 && time.Since(begin) < 4*time.Second; time.Sleep(10 * time.Millisecond) {
				b, _ := os.ReadFile(pidFile)
				pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
			}
			if pid == 0 {
				t.Fatal("tmux was not started")
			}
			signalled := time.Now()
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			if err := cmd.Wait(); err != nil {
				t.Errorf("the end: %v", err)
			}
			if took := time.Since(signalled); took > time.Second {
				t.Errorf("the server ended after %s", took)
			}
			if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
				t.Errorf("tmux still runs: %v", err)
			}
		})
	}

	t.Run("broken JSON", func(t *testing.T) {
		_, send, read := start(t)
		send("{\"jsonrpc\":\n")
		if line := read(); !strings.Contains(line, `"id":null`) || !strings.Contains(line, "-32700") {
			t.Errorf("a broken line: %q", line)
		}
		send(`{"jsonrpc":"2.0","id":2,"method":"ping"}` + "\n")
		if line := read(); !strings.Contains(line, `"id":2`) || !strings.Contains(line, `"result"`) {
			t.Errorf("the next request: %q", line)
		}
	})
}
