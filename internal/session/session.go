package session

import (
	"fmt"
	"strings"
	"time"
)

// Status represents the session state.
type Status string

const (
	StatusActive   Status = "active"
	StatusIdle     Status = "idle"
	StatusWaiting  Status = "waiting"
	StatusUnknown  Status = "unknown"
	StatusTerminal Status = "terminal"
)

// Session represents a Claude Code tmux session.
type Session struct {
	ID        string // of tmux ("$3"), "" for a terminal process
	Server    int    // PID of the tmux server, 0 when it is not known
	Name      string
	Project   string
	Status    Status
	NoStatus  bool // tmux did not answer: Status is the last known one or a guess
	StartedAt time.Time
	Activity  time.Time // Last activity timestamp from tmux
	Attached  bool
	PID       string
	CPU       float64
	Memory    float64
	Path      string
	Branch    string // git branch checked out in Path, "" outside a repository
	Agent     string // CLI the session runs: one of tmux.AgentNames
	NoAgent   bool   // no agent process was found: Agent is a guess from the session name
	Managed   bool   // true = tmux session (can attach/detach), false = terminal process (read-only)
	NoProcess bool   // ps did not answer: Agent may be "", CPU and Memory are not known
}

// Uptime returns the human-readable uptime string.
func (s *Session) Uptime() string {
	// Terminal sessions have no known start time.
	if s.StartedAt.IsZero() {
		return "-"
	}
	d := time.Since(s.StartedAt)
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("%dh%dm", int(d.Hours()), int(d.Minutes())%60)
	}
	days := int(d.Hours()) / 24
	hours := int(d.Hours()) % 24
	return fmt.Sprintf("%dd%dh", days, hours)
}

// StatusString returns a colored status string.
func (s *Session) StatusString() string {
	switch s.Status {
	case StatusActive:
		return "● active"
	case StatusIdle:
		return "○ idle"
	case StatusWaiting:
		return "◎ waiting"
	case StatusTerminal:
		return "⊘ terminal"
	default:
		return "? unknown"
	}
}

// DisplayName returns the display name without the cd- prefix.
func (s *Session) DisplayName() string {
	return strings.TrimPrefix(s.Name, SessionPrefix)
}

// SessionPrefix is the prefix for claude-dashboard managed sessions.
// main overrides it with session_prefix from the config file.
var SessionPrefix = "cd-"
