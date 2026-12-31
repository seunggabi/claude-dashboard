package tmux

import (
	"strconv"
	"strings"
	"time"
)

// RawSession holds parsed tmux session data.
type RawSession struct {
	// ID ("$3") is an exact target for any name, so a refresh needs no lookup.
	ID       string
	Name     string
	Created  time.Time
	Server   int // PID of the server, 0 when it is not known
	Attached bool
	Windows  int
	Activity time.Time
	Path     string
	// ClaudeState is the @claude_state session option set by the
	// claude-dashboard hook command, or "" when hooks are not installed.
	ClaudeState string
}

// NameFormat and SessionFormat are the tmux format strings for listing
// sessions, one after the other. A name and a path may both hold "|", which no
// line with both could be split on, so names have lines of their own.
// The activity field is window_activity: it follows pane output, whereas
// session_activity only follows client input and stays still while detached.
const (
	NameFormat    = "N|#{session_id}|#{session_name}"
	SessionFormat = "S|#{session_id}|#{session_created}:#{pid}|#{session_attached}|#{session_windows}|#{window_activity}|#{@claude_state}|#{session_path}"
)

// ParseSessions parses the output of listing NameFormat and then
// SessionFormat. A session that is only in one of the two is left out.
func ParseSessions(output string) []RawSession {
	if output == "" {
		return nil
	}

	lines := strings.Split(output, "\n")
	nameOf := make(map[string]string)
	// Names hold no newline and come first. A path may hold one, so what
	// follows the first other line is never read as a name.
	for len(lines) > 0 {
		rest, ok := strings.CutPrefix(lines[0], "N|")
		if !ok {
			break
		}
		if id, name, ok := strings.Cut(rest, "|"); ok {
			nameOf[id] = name
		}
		lines = lines[1:]
	}

	sessions := make([]RawSession, 0, len(lines))

	for _, line := range lines {
		// Not trimmed: a path may end in a space.
		line, ok := strings.CutPrefix(line, "S|")
		if !ok {
			continue
		}

		parts := strings.Split(line, "|")
		if len(parts) < 6 {
			continue
		}

		id := parts[0]
		name, ok := nameOf[id]
		if !ok {
			continue
		}
		created, pid, _ := strings.Cut(parts[1], ":")
		server, _ := strconv.Atoi(pid)
		attached := parts[2] == "1"
		windows, _ := strconv.Atoi(parts[3])
		activity := parseUnixTimestamp(parts[4])

		raw := RawSession{
			ID:       id,
			Name:     name,
			Created:  parseUnixTimestamp(created),
			Server:   server,
			Attached: attached,
			Windows:  windows,
			Activity: activity,
			Path:     parts[5],
		}
		// Path comes last and may itself contain "|".
		if len(parts) > 6 {
			raw.ClaudeState = parts[5]
			raw.Path = strings.Join(parts[6:], "|")
		}
		sessions = append(sessions, raw)
	}

	return sessions
}

func parseUnixTimestamp(s string) time.Time {
	ts, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.Unix(ts, 0)
}
