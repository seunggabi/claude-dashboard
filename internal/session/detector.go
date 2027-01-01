package session

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/seunggabi/agent9s/internal/monitor"
	"github.com/seunggabi/agent9s/internal/tmux"
)

// cwdCacheEntry holds a cached CWD result with expiry.
type cwdCacheEntry struct {
	path    string
	expires time.Time
}

var (
	cwdCache    = make(map[string]cwdCacheEntry)
	cwdCacheMu  sync.Mutex
	cwdCacheTTL = 10 * time.Second
)

// Detector discovers Claude Code sessions from tmux.
type Detector struct {
	client *tmux.Client
	brief  bool // see Manager.ListBrief

	// What was seen last, for the times when ps or tmux does not answer.
	mu       sync.Mutex
	last     map[string]seen // by tmux session, see sessionKey
	terminal []Session
}

// seen is what was found out about a tmux session.
type seen struct {
	panes  []string // PIDs
	agent  string   // "" when it was not in the list
	guess  bool     // agent is one, see Session.NoAgent
	status Status
	hung   time.Time // when a call for it last did not end, zero when the last one did
}

// hungAt is seen.hung after the calls for a session, with the hang of the refresh as
// it is now and as it was before them. One that is not asked keeps its time.
func hungAt(hung, before error, last time.Time) time.Time {
	switch {
	case hung == nil:
		return time.Time{}
	case before == nil:
		return time.Now()
	}
	return last
}

// ErrNoProcesses comes with a list that was made without ps: a session outside tmux
// or under a name of its own is only in it if it was in the list before.
var ErrNoProcesses = errors.New("no process data")

// sessionKey tells a session from a later one with the same ID on a new server.
func sessionKey(raw tmux.RawSession) string { return raw.ID + " " + raw.Created.String() }

// NewDetector creates a new session detector.
func NewDetector(client *tmux.Client) *Detector {
	return &Detector{client: client}
}

// Detect finds all Claude sessions: tmux sessions first, then Claude processes
// running in plain terminals. With an error the list may lack sessions, see also
// ErrNoProcesses.
func (d *Detector) Detect(ctx context.Context) ([]Session, error) {
	sessions, _, err := d.detect(ctx)
	return sessions, err
}

// detect is Detect that also tells whether a tmux server answered.
func (d *Detector) detect(ctx context.Context) (_ []Session, answered bool, _ error) {
	// One process table per refresh, shared by every step below.
	psCtx, cancel := ctx, context.CancelFunc(func() {})
	if end, ok := ctx.Deadline(); ok { // leave some time for tmux
		psCtx, cancel = context.WithTimeout(ctx, time.Until(end)*3/4)
	}
	procTable, psErr := monitor.ReadProcessTable(psCtx)
	cancel()
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	d.mu.Lock()
	last, terminal := d.last, d.terminal
	d.mu.Unlock()
	found := map[string]seen{}

	var sessions []Session

	// A tmux failure (e.g. no server running) still leaves terminal sessions to report.
	list := func() ([]tmux.RawSession, error) {
		raws, err := d.client.AnsweredRawSessions(ctx)
		answered = err == nil
		if errors.Is(err, tmux.ErrNoServer) {
			return nil, nil
		}
		return raws, err
	}
	// left says that a session is missing because tmux was not asked about it.
	var left error
	raws, listErr := list()
	if listErr == nil && len(raws) == 0 && len(last) > 0 {
		// A busy tmux says the same as none. Ask again before all sessions are gone.
		time.Sleep(100 * time.Millisecond)
		raws, listErr = list()
	}
	if listErr == nil && len(raws) > 0 {
		procChildren := buildProcChildren(procTable)
		// When this call fails, each session is asked for below.
		sessionPanes, _ := d.client.Panes(ctx, "")

		// A call for one session that does not end: no more are made in this refresh,
		// as each would take the same time.
		var hung error
		// Those that hung are asked last, the latest one at the end, so that they do
		// not keep the others from being read in every refresh.
		order := slices.Clone(raws)
		slices.SortStableFunc(order, func(a, b tmux.RawSession) int {
			return last[sessionKey(a)].hung.Compare(last[sessionKey(b)].hung)
		})
		for _, raw := range order {
			before := hung
			// A call that fails says nothing about the session: it stays what it
			// was. If it ended just now, the next list does not have it.
			key := sessionKey(raw)
			known := last[key]
			panes, listed := sessionPanes[raw.ID]
			if !listed && hung == nil {
				one, err := d.client.Panes(ctx, raw.ID)
				if errors.Is(err, tmux.ErrHangs) {
					hung = err
				}
				panes, listed = one[raw.ID]
			}
			var panePIDs []string
			for _, p := range panes {
				panePIDs = append(panePIDs, p.PID)
			}
			if !listed {
				panePIDs = known.panes
			}
			now := seen{panes: panePIDs, hung: hungAt(hung, before, known.hung)}
			found[key] = now
			agent := panesAgent(panePIDs, procTable, procChildren)
			guess := false
			if psErr != nil || !listed && agent == "" {
				agent, guess = known.agent, known.guess
			}
			if agent == "" {
				// No agent executable found: keep the looser match claude has
				// always had (managed prefix, "claude" in the name or in a command).
				isNameMatch := strings.HasPrefix(raw.Name, SessionPrefix) || strings.Contains(strings.ToLower(raw.Name), "claude")
				if !isNameMatch {
					claude := tmux.HasClaudeProcess(panes, procChildren)
					if !listed {
						claude = known.agent != ""
					}
					if !claude {
						if _, ok := last[key]; !ok && !listed {
							left = cmp.Or(left, hung)
						}
						continue
					}
				}
				if psErr == nil {
					agent, guess = tmux.AgentNames[0], isNameMatch
				}
			}
			status, err := d.detectStatus(ctx, raw.ID, raw.Activity, raw.ClaudeState, hung)
			if errors.Is(err, tmux.ErrHangs) {
				hung = err
			}
			if err != nil && known.status != "" {
				status = known.status // not idle: idle sessions can be killed all at once
			}
			now.agent, now.guess, now.status = agent, guess, status
			now.hung = hungAt(hung, before, known.hung)
			found[key] = now

			s := Session{
				ID:        raw.ID,
				Server:    raw.Server,
				Name:      raw.Name,
				Project:   extractProject(raw.Name, raw.Path),
				Status:    status,
				NoStatus:  err != nil,
				StartedAt: raw.Created,
				Activity:  raw.Activity,
				Attached:  raw.Attached,
				Path:      raw.Path,
				Agent:     agent,
				NoAgent:   guess,
				Managed:   true,
				NoProcess: psErr != nil,
			}
			if len(panePIDs) > 0 {
				s.PID = panePIDs[0]
			}
			sessions = append(sessions, s)
		}
		// Back to the order of tmux.
		at := map[string]int{}
		for i, raw := range raws {
			at[raw.ID] = i
		}
		slices.SortStableFunc(sessions, func(a, b Session) int { return cmp.Compare(at[a.ID], at[b.ID]) })
	}

	// Pane PIDs of the tmux sessions above, so their processes are not listed twice.
	panePIDs := make(map[string]bool)
	for _, s := range sessions {
		if s.PID != "" {
			panePIDs[s.PID] = true
		}
	}
	if psErr == nil {
		terminal = terminalSessions(ctx, procTable, panePIDs, d.brief)
	}
	for _, s := range terminal {
		s.NoProcess = psErr != nil
		sessions = append(sessions, s)
	}

	for i := 0; !d.brief && i < len(sessions); i++ {
		sessions[i].Branch = gitBranch(sessions[i].Path)
		if sessions[i].PID != "" {
			info := monitor.GetChildProcessInfo(sessions[i].PID, procTable)
			sessions[i].CPU = info.CPU
			sessions[i].Memory = info.Memory
		}
	}

	// Calls that were cut short above left something out.
	if err := cmp.Or(ctx.Err(), listErr, left); err != nil {
		return sessions, answered, err
	}
	if psErr != nil {
		return sessions, answered, fmt.Errorf("%w: %w", ErrNoProcesses, psErr)
	}
	d.mu.Lock()
	d.last, d.terminal = found, terminal
	d.mu.Unlock()
	return sessions, answered, nil
}

// terminalSessions finds Claude processes running outside the tmux sessions
// identified by panePIDs, without their directories when brief.
func terminalSessions(ctx context.Context, table monitor.ProcessTable, panePIDs map[string]bool, brief bool) []Session {
	var sessions []Session
	for _, p := range table {
		agent := agentOf(p.Args)
		if agent == "" {
			continue
		}

		// An agent started by another one (a node launcher that stays alive,
		// or claude calling codex) belongs to that one's session.
		if hasAgentAncestor(p.PID, table) {
			continue
		}

		// Skip background/detached processes (no TTY)
		if p.TTY == "??" || p.TTY == "?" {
			continue
		}

		// Skip Claude running in a tracked tmux pane, directly or under its shell
		if hasAncestorIn(p.PID, table, panePIDs) {
			continue
		}

		// Get working directory via lsof
		cwd, project := "", ""
		if !brief {
			cwd = getProcessCWD(ctx, p.PID)
		}
		if cwd != "" {
			project = extractProject(cwd, cwd)
		}

		sessions = append(sessions, Session{
			Name:    "terminal/" + p.TTY,
			Project: project,
			Status:  StatusTerminal,
			PID:     p.PID,
			Path:    cwd,
			Agent:   agent,
			Managed: false,
		})
	}

	// The process table is a map; sort so rows keep their place between refreshes.
	sort.Slice(sessions, func(i, j int) bool {
		if sessions[i].Name != sessions[j].Name {
			return sessions[i].Name < sessions[j].Name
		}
		return sessions[i].PID < sessions[j].PID
	})

	return sessions
}

// hasAncestorIn reports whether pid, or any of its ancestors, is in set.
func hasAncestorIn(pid string, table monitor.ProcessTable, set map[string]bool) bool {
	// The depth cap guards against a PPID cycle in a malformed table.
	for depth := 0; pid != "" && depth < 64; depth++ {
		if set[pid] {
			return true
		}
		pid = table[pid].PPID
	}
	return false
}

// getProcessCWD gets the current working directory of a process.
// Results are cached with a 10-second TTL to avoid repeated lsof calls.
func getProcessCWD(ctx context.Context, pid string) string {
	cwdCacheMu.Lock()
	entry, ok := cwdCache[pid]
	if ok && time.Now().Before(entry.expires) {
		cwdCacheMu.Unlock()
		return entry.path
	}
	cwdCacheMu.Unlock()

	cmd := exec.CommandContext(ctx, "lsof", "-a", "-p", pid, "-d", "cwd", "-Fn")
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "" // not known, so not cached
	}
	result := entry.path // what lsof said before, if it fails now
	if err == nil {
		result = ""
		for _, line := range strings.Split(string(out), "\n") {
			if strings.HasPrefix(line, "n/") {
				result = line[1:]
				break
			}
		}
	}

	cwdCacheMu.Lock()
	cwdCache[pid] = cwdCacheEntry{path: result, expires: time.Now().Add(cwdCacheTTL)}
	cwdCacheMu.Unlock()

	return result
}

// agentOf names the agent a process runs, from its executable or from the
// script a node launcher runs. It returns "" for any other process.
func agentOf(args string) string {
	fields := strings.Fields(args)
	if len(fields) > 1 && path.Base(fields[0]) == "node" {
		fields = fields[1:]
		// node's own flags come before the script
		for len(fields) > 1 && strings.HasPrefix(fields[0], "-") {
			fields = fields[1:]
		}
	}
	if len(fields) == 0 {
		return ""
	}
	base := strings.TrimSuffix(path.Base(fields[0]), ".js")
	if slices.Contains(tmux.AgentNames, base) {
		return base
	}
	return ""
}

// hasAgentAncestor reports whether a process was started, directly or not,
// by an agent.
func hasAgentAncestor(pid string, table monitor.ProcessTable) bool {
	// The depth cap guards against a PPID cycle in a malformed table.
	for depth := 0; depth < 64; depth++ {
		pid = table[pid].PPID
		if pid == "" {
			return false
		}
		if agentOf(table[pid].Args) != "" {
			return true
		}
	}
	return false
}

// paneAgent names the agent nearest a pane process, "" when there is none.
func paneAgent(panePID string, table monitor.ProcessTable, children map[string][]tmux.ProcEntry) string {
	queue := []tmux.ProcEntry{{PID: panePID, Args: table[panePID].Args}}
	seen := map[string]bool{}
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		if seen[p.PID] {
			continue
		}
		seen[p.PID] = true
		if a := agentOf(p.Args); a != "" {
			return a
		}
		queue = append(queue, children[p.PID]...)
	}
	return ""
}

// panesAgent names the agent running in any of a session's panes, "" when
// there is none.
func panesAgent(panePIDs []string, table monitor.ProcessTable, children map[string][]tmux.ProcEntry) string {
	for _, pid := range panePIDs {
		if agent := paneAgent(pid, table, children); agent != "" {
			return agent
		}
	}
	return ""
}

// detectStatus determines session status. When Claude Code hooks report a
// state (see "agent9s hook"), that state wins. Otherwise it guesses
// from the activity timestamp and pane content: recent output is active, a
// visible question is waiting, anything else is idle. With an error it is not known.
// With hung the pane is not read, and that is the error.
func (d *Detector) detectStatus(ctx context.Context, id string, lastActivity time.Time, hookState string, hung error) (Status, error) {
	if s, ok := statusFromHook(hookState, lastActivity); ok {
		return s, nil
	}

	// If activity is very recent (within 2 seconds), consider it active
	// This handles cases where output is streaming but prompt is not visible yet
	idleThreshold := 2 * time.Second
	if !lastActivity.IsZero() && time.Since(lastActivity) < idleThreshold {
		return StatusActive, nil
	}

	// If no recent activity, check pane content to distinguish idle vs waiting
	if hung != nil {
		return StatusIdle, hung
	}
	content, err := d.client.CaptureTarget(ctx, id, 20)
	if err != nil {
		return StatusIdle, err
	}

	// Check the last 20 lines for a question or confirmation prompt. The capture
	// is padded with blank lines up to the pane height; drop those first.
	lines := strings.Split(strings.TrimRight(content, " \t\n"), "\n")
	for i := len(lines) - 1; i >= 0 && i >= len(lines)-20; i-- {
		line := strings.TrimSpace(lines[i])
		if strings.HasSuffix(line, "?") ||
			strings.Contains(line, "Y/n") || strings.Contains(line, "y/N") ||
			strings.Contains(line, "(y/n)") {
			return StatusWaiting, nil
		}
	}

	return StatusIdle, nil
}

// staleActive is how long a session reported active by hooks may show no
// output before the report is distrusted. Claude Code fires no hook when the
// user interrupts it, so "active" can outlive the work.
const staleActive = 30 * time.Second

// staleWaiting is how long after a "waiting" report the pane may keep
// producing output before the report is distrusted. Answering or cancelling
// a prompt redraws the pane, and a denied or cancelled prompt fires no hook.
const staleWaiting = 5 * time.Second

// statusFromHook maps the "STATE:UNIXTIME" value written by
// "agent9s hook" to a Status. ok is false when there is no usable
// state.
func statusFromHook(value string, lastActivity time.Time) (Status, bool) {
	state, at, _ := strings.Cut(value, ":")
	ts, _ := strconv.ParseInt(at, 10, 64)
	reportedAt := time.Unix(ts, 0)

	switch state {
	case "active":
		if time.Since(lastActivity) > staleActive {
			return "", false
		}
		return StatusActive, true
	case "waiting":
		if lastActivity.After(reportedAt.Add(staleWaiting)) {
			return "", false
		}
		return StatusWaiting, true
	}
	// "idle" (Claude finished its turn) falls back to the pane check, which
	// still tells a question to the user apart from a finished task.
	return "", false
}

// buildProcChildren converts a monitor.ProcessTable into the children map
// format expected by tmux.Client.HasClaudeProcess.
func buildProcChildren(table monitor.ProcessTable) map[string][]tmux.ProcEntry {
	entries := make([]struct{ PID, PPID, Args string }, 0, len(table))
	for _, e := range table {
		entries = append(entries, struct{ PID, PPID, Args string }{
			PID:  e.PID,
			PPID: e.PPID,
			Args: e.Args,
		})
	}
	return tmux.BuildProcChildren(entries)
}

// resolvedHomes keeps what each HOME resolves to, so that a refresh does not ask
// the file system for every session.
var resolvedHomes sync.Map

// resolveHome returns home without symbolic links, or home if that fails.
func resolveHome(home string) string {
	if real, ok := resolvedHomes.Load(home); ok {
		return real.(string)
	}
	real, err := filepath.EvalSymlinks(home)
	if err != nil {
		real = home
	}
	resolvedHomes.Store(home, real)
	return real
}

// extractProject returns the name of the directory of the session, or, when that is
// not known, the session name without its prefix. The home directory is "~": its
// name is the account name.
func extractProject(name, path string) string {
	trimmed := strings.TrimRight(path, "/")
	if home, err := os.UserHomeDir(); err == nil && trimmed != "" &&
		(trimmed == strings.TrimRight(home, "/") || trimmed == strings.TrimRight(resolveHome(home), "/")) {
		return "~"
	}
	parts := strings.Split(trimmed, "/")
	if dir := parts[len(parts)-1]; dir != "" {
		return dir
	}
	return strings.TrimPrefix(name, SessionPrefix)
}
