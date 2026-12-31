package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/seunggabi/claude-dashboard/internal/config"
	"github.com/seunggabi/claude-dashboard/internal/session"
	"github.com/seunggabi/claude-dashboard/internal/tmux"
	"github.com/seunggabi/claude-dashboard/internal/ui"
)

// NotifyCommand is the command that shows a desktop notification, nil on a system
// without one.
func NotifyCommand(goos, text string) []string {
	switch goos {
	case "darwin":
		// The text sits inside an AppleScript string literal.
		quoted := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(text)
		return []string{"osascript", "-e", `display notification "` + quoted + `" with title "claude-dashboard"`}
	case "linux":
		// "--": the text may start with "-".
		return []string{"notify-send", "--", "claude-dashboard", text}
	}
	return nil
}

func sendNotification(text string) {
	if args := NotifyCommand(runtime.GOOS, text); args != nil {
		cmd := exec.Command(args[0], args[1:]...)
		if cmd.Start() == nil {
			go func() { _ = cmd.Wait() }()
		}
	}
}

// announcer returns what tells the user about new questions and review requests,
// nil when that is turned off.
func announcer(cfg *config.Config) func(ui.Handoff) {
	dir := cacheDir()
	if !cfg.Notify || !cfg.NotifyQuestions && !cfg.NotifyReviews || dir == "" {
		return nil
	}
	return func(h ui.Handoff) { announce(h, cfg, dir, sendNotification) }
}

// announce sends one notification for each thing that is new since the last call
// by any claude-dashboard of this user: the dashboard and "status", which the tmux
// status bar runs, both call it. dir holds the last sequence for each project. The
// first call for a project only notes where it stands.
//
// A text names two sessions as tmux does, and nothing that a record says.
func announce(h ui.Handoff, cfg *config.Config, dir string, send func(string)) {
	if len(h.News) == 0 {
		return
	}
	lock, err := os.OpenFile(filepath.Join(dir, "handoff.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return
	}
	defer lock.Close() // also releases the flock
	if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX) != nil {
		return
	}
	for _, news := range h.News {
		file := filepath.Join(dir, "handoff-"+news.Project)
		data, _ := os.ReadFile(file)
		seen, err := strconv.ParseUint(string(data), 10, 64)
		if err == nil && seen == news.Last {
			continue
		}
		// Written before the notification: rather none than the same one again
		// and again when this fails.
		if os.WriteFile(file, []byte(strconv.FormatUint(news.Last, 10)), 0o600) != nil || err != nil {
			continue
		}
		sent := map[string]bool{}
		for _, e := range news.Events {
			text := e.From + " has a question for " + e.To
			wanted := cfg.NotifyQuestions
			if e.Review {
				text, wanted = e.From+" asks "+e.To+" for a review", cfg.NotifyReviews
			}
			if wanted && e.Seq > seen && !sent[text] {
				sent[text] = true
				send(text)
			}
		}
	}
}

// announceFromStatus is for "claude-dashboard status": a user who is attached to a
// session has no dashboard open that could tell.
func announceFromStatus(client *tmux.Client, sessions []session.Session) {
	tell := announcer(config.Load())
	loader := newHandoffLoader(client)
	if tell == nil || loader == nil {
		return
	}
	loader.tell, loader.wait = tell, time.Second
	loader.load(context.Background(), sessions)
}
