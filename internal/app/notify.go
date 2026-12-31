package app

import (
	"context"
	"fmt"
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
		// "--": the text may start with "-". Desktops read it as markup, after
		// notify-send has replaced escapes such as "\n".
		quoted := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `\`, `\\`).Replace(text)
		return []string{"notify-send", "--", "claude-dashboard", quoted}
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
// status bar runs, both call it. dir holds the last sequence for each project and the
// print of its log. The first call for a project only notes where it stands.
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
	// Not waited for: a stopped process may hold it. Nothing is noted then, so the
	// next look tells it.
	if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return
	}
	for _, news := range h.News {
		file := filepath.Join(dir, "handoff-"+news.Project)
		seen, print, err := announced(file)
		if err == nil && seen >= news.Last && print == news.Print {
			continue
		}
		// This look may be older than one that another process has told about. The
		// sequence never goes back, or that would be told again.
		last := max(seen, news.Last)
		// Written before the notification: rather none than the same one again
		// and again when this fails.
		if note(file, fmt.Sprintln(last, news.Print)) != nil || err != nil {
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

// note replaces the file in one step: "status" reads it without the lock, and a
// process that dies here must not leave it empty. The caller holds the lock.
func note(file, text string) error {
	if err := os.WriteFile(file+".new", []byte(text), 0o600); err != nil {
		return err
	}
	return os.Rename(file+".new", file)
}

// announced reads what announce noted for a project.
func announced(file string) (seen uint64, print string, err error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return 0, "", err
	}
	last, print, _ := strings.Cut(strings.TrimSpace(string(data)), " ")
	seen, err = strconv.ParseUint(last, 10, 64)
	return seen, print, err
}

// announceFromStatus is for "claude-dashboard status": a user who is attached to a
// session has no dashboard open that could tell.
func announceFromStatus(client *tmux.Client, sessions []session.Session) {
	tell := announcer(config.Load())
	loader := newHandoffLoader(client)
	if tell == nil || loader == nil {
		return
	}
	loader.tell, loader.skip, loader.wait = tell, announcedIn(cacheDir()), time.Second
	loader.load(context.Background(), sessions)
}

// announcedIn returns the skip of a loader that only looks for news: a log with the
// print that was noted holds none.
func announcedIn(dir string) func(project, print string) bool {
	return func(project, print string) bool {
		_, noted, err := announced(filepath.Join(dir, "handoff-"+project))
		return err == nil && noted == print
	}
}
