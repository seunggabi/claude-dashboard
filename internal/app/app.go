package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/seunggabi/agent9s/internal/brand"
	"github.com/seunggabi/agent9s/internal/config"
	"github.com/seunggabi/agent9s/internal/conversation"
	"github.com/seunggabi/agent9s/internal/monitor"
	"github.com/seunggabi/agent9s/internal/session"
	"github.com/seunggabi/agent9s/internal/styles"
	"github.com/seunggabi/agent9s/internal/tmux"
	"github.com/seunggabi/agent9s/internal/ui"
)

// validSessionName matches only safe tmux session name characters.
var validSessionName = regexp.MustCompile(`^[a-zA-Z0-9_./-]+$`)

// Version is set by main.go at build time.
var Version = "dev"

// View represents the current view.
type View int

const (
	ViewDashboard View = iota
	ViewLogs
	ViewDetail
	ViewCreate
	ViewHelp
	ViewOverview
	ViewDoc // a text of a task, opened from the detail view
)

// Model is the main Bubble Tea model.
type Model struct {
	// Core
	manager  *session.Manager
	sessions []session.Session
	cfg      *config.Config

	// Only one query for the sessions runs at a time. stopRefresh ends it and is nil
	// while none runs, refreshSeq counts them, and listedAt is when the list was read.
	stopRefresh context.CancelFunc
	refreshSeq  int
	listedAt    time.Time
	noProcesses bool // the list was made without ps

	// UI state
	view         View
	cursor       int
	scrollOffset int
	width        int
	height       int
	err          error

	// Kill confirmation. killTargets holds the sessions named in confirmMsg;
	// it is non-nil only while the prompt is shown.
	confirmMsg  string
	killTargets []session.Session
	onlyIdle    bool // of these, kill the ones that are idle when the answer comes

	// Sub-views
	logView    ui.LogView
	logSeq     int // counts log views opened, see LogsMsg.Seq
	createForm ui.CreateForm
	filterText textinput.Model
	filtering  bool

	// Filter
	filterQuery string

	// Overview: conversation summaries by session name. loadingSummaries is
	// true while a load runs, so slow loads never overlap.
	summaries        map[string]conversation.Summary
	loadingSummaries bool

	// Collaboration of the sessions, see handoff.go. loader is nil in a model
	// that never shows any.
	handoff        ui.Handoff
	loader         *handoffLoader
	loadingHandoff bool
	taskFilter     ui.TaskFilter
	doc            ui.DocView
	helpRow        int                // the first row of the help on the screen
	detailField    int                // the first field of the detail view on the screen
	reviewSeq      int                // of the last loadReview
	stopReview     context.CancelFunc // nil when none is running
	reviewPrint    string             // of the log that it was for
	viewed         string             // session of the detail view
	item           string             // key of the item chosen there
	origins        []place            // where the jumps to a partner started

	// Attach target (set when user wants to attach, triggers Quit)
	attachTarget string
}

// SessionsMsg carries refreshed session list.
type SessionsMsg struct {
	Sessions []session.Session
	Err      error
	Seq      int // query it is the result of
}

// refreshMsg asks for a query unless one is running.
type refreshMsg struct{}

// KillMsg signals session was killed.
type KillMsg struct {
	Err error
}

// CreateMsg signals session was created.
type CreateMsg struct {
	Err error
}

// SummariesMsg carries conversation summaries for the overview.
type SummariesMsg map[string]conversation.Summary

// LogsMsg carries log content.
type LogsMsg struct {
	Content string
	Err     error
	Top     bool // show the start of the content instead of its end
	Seq     int  // log view the content was loaded for
}

// New creates a new app model.
func New() (Model, error) {
	client, err := tmux.NewClient()
	if err != nil {
		return Model{}, fmt.Errorf("tmux is required: %w", err)
	}

	cfg := config.Load()
	mgr := session.NewManager(client)

	m := Model{
		manager:    mgr,
		cfg:        cfg,
		view:       ViewDashboard,
		filterText: newFilterInput(),
		loader:     newHandoffLoader(client),
	}
	if m.loader != nil {
		m.loader.tell = announcer(cfg)
	}

	return m, nil
}

func newFilterInput() textinput.Model {
	filterInput := textinput.New()
	filterInput.Placeholder = "filter..."
	filterInput.CharLimit = 50
	filterInput.Width = 30
	return filterInput
}

// Init implements tea.Model.
func (m Model) Init() tea.Cmd {
	return tea.Batch(
		func() tea.Msg { return refreshMsg{} },
		monitor.TickCmd(m.cfg.RefreshInterval),
	)
}

// Update implements tea.Model.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		if m.view == ViewLogs {
			m.logView.SetSize(m.width, m.textHeight())
		}
		if m.view == ViewDoc {
			m.doc.SetSize(m.width, m.textHeight())
		}
		if m.linked() {
			m.showCursor()
		}
		return m, nil

	case monitor.TickMsg:
		cmds := []tea.Cmd{m.startRefresh(false), monitor.TickCmd(m.cfg.RefreshInterval)}
		if m.view == ViewOverview {
			cmds = append(cmds, m.startSummaries())
		}
		return m, tea.Batch(cmds...)

	case SummariesMsg:
		m.summaries = msg
		m.loadingSummaries = false
		return m, nil

	case refreshMsg:
		cmd := m.startRefresh(false)
		return m, cmd

	case SessionsMsg:
		if msg.Seq < m.refreshSeq {
			return m, nil // a newer query was started since
		}
		m.stopRefresh = nil
		noProcesses := errors.Is(msg.Err, session.ErrNoProcesses)
		if noProcesses {
			msg.Err = nil // the list is good, and View says what is missing
		}
		switch {
		case msg.Err == nil:
			if m.listedAt.IsZero() {
				m.err = nil // of queries that failed before the first list
			}
			m.listedAt, m.noProcesses = time.Now(), noProcesses
			m.keepSelection(func() { m.sessions = msg.Sessions })
		case m.listedAt.IsZero():
			m.err = msg.Err
			m.keepSelection(func() { m.sessions = msg.Sessions })
		} // else the last good list stays, and View says when it is old
		m.clampCursor()
		m.leaveEnded()
		cmd := m.startHandoff()
		return m, cmd

	case HandoffMsg:
		m.loadingHandoff = false
		if msg.Err == nil {
			m.keepSelection(func() { m.setHandoff(msg.Handoff) })
			cmd := m.refreshDoc()
			m.clampCursor()
			return m, cmd
		}
		m.clampCursor()
		return m, nil

	case reviewMsg:
		m.showReview(msg)
		return m, nil

	case KillMsg:
		if msg.Err != nil {
			m.err = msg.Err
		}
		cmd := m.startRefresh(true)
		return m, cmd

	case CreateMsg:
		if msg.Err != nil {
			m.createForm.Err = msg.Err.Error()
			return m, nil
		}
		m.view = ViewDashboard
		cmd := m.startRefresh(true)
		return m, cmd

	case LogsMsg:
		// A slow load must not land in a log view opened after it.
		if msg.Seq != m.logSeq {
			return m, nil
		}
		if msg.Err != nil {
			m.err = msg.Err
			return m, nil
		}
		m.logView.SetContent(msg.Content)
		if msg.Top {
			m.logView.Viewport.GotoTop()
		}
		return m, nil

	case tea.KeyMsg:
		m.err = nil // Clear error on any key press
		return m.handleKey(msg)
	}

	// Update sub-components
	return m.updateSubComponents(msg)
}

func (m Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// Global quit
	if msg.String() == "ctrl+c" {
		return m, tea.Quit
	}

	// Confirm mode
	if m.killTargets != nil {
		return m.handleConfirmKey(msg)
	}

	// Filter mode
	if m.filtering {
		return m.handleFilterKey(msg)
	}

	// Letters that wait together, as after a stall, are one message for Bubble Tea.
	// Only the ones that move are taken apart: a terminal without bracketed paste
	// sends pasted text in the same way.
	if len(msg.Runes) > 1 && !msg.Paste && !msg.Alt && m.view != ViewCreate && strings.Trim(string(msg.Runes), "jk") == "" {
		var cmds []tea.Cmd
		for _, r := range msg.Runes {
			next, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
			m = next.(Model)
			cmds = append(cmds, cmd)
		}
		return m, tea.Batch(cmds...)
	}

	// View-specific
	switch m.view {
	case ViewDashboard:
		return m.handleDashboardKey(msg)
	case ViewLogs:
		return m.handleLogsKey(msg)
	case ViewDetail:
		return m.handleDetailKey(msg)
	case ViewCreate:
		return m.handleCreateKey(msg)
	case ViewHelp:
		return m.handleHelpKey(msg)
	case ViewOverview:
		return m.handleOverviewKey(msg)
	case ViewDoc:
		return m.handleDocKey(msg)
	}

	return m, nil
}

func (m Model) handleDashboardKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "q":
		return m, tea.Quit
	case "up", "k":
		if m.cursor > 0 {
			m.cursor--
			if m.cursor < m.scrollOffset {
				m.scrollOffset = m.cursor
			}
		}
	case "down", "j":
		sessions := m.filteredSessions()
		if m.cursor < len(sessions)-1 {
			m.cursor++
			visibleRows := m.visibleSessionRows()
			if m.cursor >= m.scrollOffset+visibleRows {
				m.scrollOffset = m.cursor - visibleRows + 1
			}
		}
	case "enter":
		if s, ok := m.selected(); ok {
			if !s.Managed {
				m.err = errors.New("terminal sessions cannot be attached (not a tmux session)")
				return m, nil
			}
			if !validSessionName.MatchString(s.Name) {
				m.err = fmt.Errorf("invalid session name: %s", s.Name)
				return m, nil
			}
			// Quit Bubble Tea; the Run loop attaches, then restarts the dashboard.
			m.attachTarget = s.Name
			return m, tea.Quit
		}
	case "n":
		m.view = ViewCreate
		defaultDir := m.cfg.DefaultDir
		if defaultDir == "" {
			if cwd, err := os.Getwd(); err == nil {
				defaultDir = cwd
			} else {
				defaultDir, _ = os.UserHomeDir()
			}
		}
		m.createForm = ui.NewCreateForm(defaultDir)
		return m, m.createForm.NameInput.Focus()
	case "K":
		if s, ok := m.selected(); ok {
			m.confirmKill(s)
		}
	case "ctrl+k":
		var idle []session.Session
		for _, s := range m.sessions {
			if s.Managed && s.Status == session.StatusIdle {
				idle = append(idle, s)
			}
		}
		if len(idle) == 0 {
			m.err = errors.New("no idle sessions to kill")
			return m, nil
		}
		m.killTargets, m.onlyIdle = idle, true
		m.confirmMsg = fmt.Sprintf("Kill %d idle session(s)? (y/n)", len(idle))
	case "l":
		if s, ok := m.selected(); ok {
			return m, m.openLogs(s)
		}
	case "d":
		if selected, ok := m.selected(); ok {
			m.item = ""
			if item, ok := m.currentItem(); ok {
				m.item = item.Key()
			}
			m.viewed = selected.Name
			m.view, m.detailField = ViewDetail, 0
		}
	case "g":
		if s, ok := m.selected(); ok {
			m.view = ViewLogs
			m.logView = ui.NewLogView(s.Name+" (git changes)", m.width, m.textHeight())
			m.logView.Git = true
			m.logSeq++
			seq := m.logSeq
			return m, func() tea.Msg {
				content, err := session.GitChanges(s.Path)
				if err != nil {
					// Shown in the view: "not a git repository" is an answer, not a failure.
					content = err.Error()
				}
				return LogsMsg{Content: content, Top: true, Seq: seq}
			}
		}
	case "/":
		m.filtering = true
		m.filterText.SetValue(m.filterQuery)
		return m, m.filterText.Focus()
	case "r":
		cmd := m.startRefresh(false)
		return m, cmd
	case "?":
		m.view, m.helpRow = ViewHelp, 0
	case "o":
		m.view = ViewOverview
		cmd := m.startSummaries()
		return m, cmd
	case "p":
		m.jump()
	case "b":
		m.jumpBack()
	case "f":
		if m.linked() {
			m.keepSelection(func() { m.taskFilter = m.taskFilter.Next() })
			m.clampCursor()
		}
	}
	return m, nil
}

// handleOverviewKey reuses the dashboard keys for moving, attaching,
// refreshing and quitting; esc or o goes back to the dashboard.
func (m Model) handleOverviewKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "o":
		m.view = ViewDashboard
	case "up", "k", "down", "j", "enter", "q":
		return m.handleDashboardKey(msg)
	case "r":
		refresh, summaries := m.startRefresh(false), m.startSummaries()
		return m, tea.Batch(refresh, summaries)
	}
	return m, nil
}

func (m Model) handleLogsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.view = ViewDashboard
		return m, nil
	case "q":
		return m, tea.Quit
	default:
		var cmd tea.Cmd
		m.logView.Viewport, cmd = m.logView.Viewport.Update(msg)
		return m, cmd
	}
}

func (m Model) handleDetailKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.keepSelection(func() { m.view = ViewDashboard })
		m.clampCursor()
	case "q":
		return m, tea.Quit
	case "l":
		if s, ok := m.selected(); ok {
			return m, m.openLogs(s)
		}
	case "K":
		if s, ok := m.selected(); ok {
			m.confirmKill(s)
		}
	case "up", "k":
		if !m.chooseItem(-1) {
			m.scrollDetail(-1)
		}
	case "down", "j":
		if !m.chooseItem(1) {
			m.scrollDetail(1)
		}
	case "pgup":
		m.scrollDetail(-m.detailFields())
	case "pgdown":
		m.scrollDetail(m.detailFields())
	case "p":
		m.jump()
	case "b":
		m.jumpBack()
	case "v":
		if item, ok := m.currentItem(); ok && item.HasDesign() {
			m.openDoc(item.DesignDoc())
		}
	case "a":
		if item, ok := m.currentItem(); ok && item.HasQuestions() {
			m.openDoc(item.QuestionsDoc())
		}
	case "w":
		if item, ok := m.currentItem(); ok && item.HasResult() {
			m.item = item.Key()
			m.openDoc(item.ReviewLoading())
			return m, m.loadReview(item)
		}
	}
	return m, nil
}

// contentHeight is how many lines a view has between the title and the footer.
func (m Model) contentHeight() int { return max(1, m.height-m.extraLines()) }

// detailFields is how many fields of the session the detail view shows at once.
func (m Model) detailFields() int {
	s, _ := m.selected()
	return ui.VisibleFields(len(m.handoff.Rows[s.Name].Items), m.contentHeight())
}

// firstField is detailField on the screen as it is now, which may show more fields.
func (m Model) firstField() int { return min(m.detailField, ui.DetailFields-m.detailFields()) }

func (m *Model) scrollDetail(step int) {
	m.detailField = max(0, m.firstField()+step)
	m.detailField = m.firstField()
}

func (m Model) handleDocKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.view = ViewDetail
		m.leaveEnded()
	case "q":
		return m, tea.Quit
	case "r":
		if m.doc.Doc.Name != ui.ReviewDocName {
			break
		}
		if item, ok := m.currentItem(); !ok {
			m.endReview()
		} else if item.HasResult() && m.stopReview == nil {
			return m, m.loadReview(item)
		}
	default:
		m.doc.Update(msg)
	}
	return m, nil
}

func (m Model) handleCreateKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.view = ViewDashboard
		return m, nil
	case "tab":
		m.createForm.FocusNext()
		return m, nil
	case "enter":
		if err := m.createForm.Validate(); err != nil {
			m.createForm.Err = err.Error()
			return m, nil
		}
		name, dir := m.createForm.Values()
		return m, m.createSession(name, dir)
	}

	// Update the focused input
	var cmd tea.Cmd
	if m.createForm.FocusIdx == 0 {
		m.createForm.NameInput, cmd = m.createForm.NameInput.Update(msg)
	} else {
		m.createForm.DirInput, cmd = m.createForm.DirInput.Update(msg)
	}
	return m, cmd
}

func (m Model) handleHelpKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "?", "q":
		m.view = ViewDashboard
	default:
		help := m.help()
		switch msg.String() {
		case "home":
			help.GotoTop()
		case "end":
			help.GotoBottom()
		default:
			help, _ = help.Update(msg)
		}
		m.helpRow = help.YOffset
	}
	return m, nil
}

// help is the text of the help in the rows between its title and the footer.
func (m Model) help() viewport.Model {
	text := m.helpText()
	help := viewport.New(m.width, max(1, min(lipgloss.Height(text), m.helpRows(m.footer()))))
	help.SetContent(text)
	help.SetYOffset(m.helpRow)
	return help
}

func (m Model) helpText() string { return ui.HelpText(m.width, m.handoffTitle(), m.helpKeys()) }

// helpRows is how many rows of the help fit: there are two titles and a rule above.
func (m Model) helpRows(footer string) int { return m.height - 3 - lipgloss.Height(footer) }

func (m Model) handleConfirmKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "y", "Y":
		targets := m.killTargets
		m.killTargets = nil
		if m.onlyIdle {
			return m, m.killIdle(targets)
		}
		return m, m.killSessions(targets)
	case "n", "N", "esc":
		m.killTargets = nil
	}
	return m, nil
}

func (m Model) handleFilterKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "enter":
		m.filterQuery = m.filterText.Value()
		m.filtering = false
		m.cursor = 0
		return m, nil
	case "esc":
		m.filterQuery = ""
		m.filtering = false
		m.cursor = 0
		return m, nil
	}

	var cmd tea.Cmd
	m.filterText, cmd = m.filterText.Update(msg)
	m.filterQuery = m.filterText.Value()
	m.clampCursor()
	return m, cmd
}

func (m Model) updateSubComponents(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m.view == ViewLogs {
		var cmd tea.Cmd
		m.logView.Viewport, cmd = m.logView.Viewport.Update(msg)
		return m, cmd
	}
	return m, nil
}

// View implements tea.Model.
func (m Model) View() string {
	if m.width == 0 {
		return "Loading..."
	}

	sessions := m.filteredSessions()
	var b strings.Builder

	// Title bar
	title := styles.Title.Render(" agent9s ")
	ver := lipgloss.NewStyle().Foreground(styles.ColorMuted).Render(Version)
	b.WriteString(title + " " + ver + m.listNotice(lipgloss.Width(title+" "+ver)) + "\n")

	if m.view == ViewDashboard && len(m.handoff.Notices) > 0 {
		b.WriteString(ui.HandoffNotice(m.handoff, m.width) + "\n")
	}

	// Main content
	contentHeight := m.contentHeight()
	switch m.view {
	case ViewDashboard:
		visibleRows := m.visibleSessionRows()
		// A question or an error takes a row, which may be the one of the cursor.
		scrollOffset := max(m.scrollOffset, m.cursor-visibleRows+1)
		content := ""
		if m.linked() {
			content = ui.RenderHandoffDashboard(sessions, m.handoff, m.taskFilter, m.cursor, m.width, scrollOffset, visibleRows)
		} else {
			content = ui.RenderDashboard(sessions, m.cursor, m.width, scrollOffset, visibleRows)
		}
		b.WriteString(content)
		lines := strings.Count(content, "\n")
		for i := lines; i < contentHeight; i++ {
			b.WriteString("\n")
		}
	case ViewLogs:
		b.WriteString(ui.RenderLogView(m.logView, m.width))
	case ViewDetail:
		if s, ok := m.selected(); ok {
			if row, linked := m.handoff.Rows[s.Name]; linked {
				b.WriteString(ui.RenderHandoffDetail(&s, row, m.itemIndex(row), m.width, contentHeight, m.firstField()))
			} else {
				b.WriteString(ui.RenderDetail(&s, m.width, contentHeight, m.firstField()))
			}
		}
	case ViewDoc:
		b.WriteString(m.doc.Render(m.width))
	case ViewCreate:
		b.WriteString(ui.RenderCreateForm(m.createForm, m.cfg.Agent, m.width))
	case ViewHelp:
		b.WriteString(ui.HelpTitle(m.width) + m.help().View() + "\n")
	case ViewOverview:
		content := ui.RenderOverview(sessions, m.summaries, m.cursor, m.width, contentHeight)
		b.WriteString(content)
		b.WriteString(strings.Repeat("\n", max(0, contentHeight-strings.Count(content, "\n"))))
	}

	return m.fit(b.String(), m.footer())
}

// fit joins the title line with what follows it and the footer to a screen that is
// never higher than the terminal: Bubble Tea would leave out the title then.
func (m Model) fit(text, footer string) string {
	lines, foot := strings.Split(text, "\n"), strings.Split(footer, "\n")
	if room := max(1, m.height-len(foot)); len(lines) > room {
		lines = lines[:room]
	}
	foot = foot[max(0, min(len(foot), len(lines)+len(foot)-m.height)):]
	return strings.Join(append(lines, foot...), "\n")
}

// footer is what every view has at the bottom. On a narrow terminal the key hints
// take more than one line.
func (m Model) footer() string {
	if m.view == ViewHelp {
		// The keys to scroll are only shown when there is more than fits without them.
		if short := m.footerFor("help"); lipgloss.Height(m.helpText()) <= m.helpRows(short) {
			return short
		}
		return m.footerFor("long help")
	}
	return m.footerFor(m.viewName())
}

// footerFor is the footer with the key hints for helpContext, unless a question or the
// filter is open.
func (m Model) footerFor(helpContext string) string {
	var b strings.Builder

	// Confirm overlay
	if m.killTargets != nil {
		b.WriteString(styles.Confirm.Render("  " + m.confirmMsg))
		b.WriteString("\n")
	}

	// Error
	if m.err != nil {
		b.WriteString(styles.Error.Render(fmt.Sprintf("  Error: %v", m.err)))
		b.WriteString("\n")
	}

	// Filter bar
	if m.filtering {
		b.WriteString(fmt.Sprintf("  / %s", m.filterText.View()))
		b.WriteString("\n")
	}

	// Status bar
	viewName, sessions := m.viewName(), m.filteredSessions()
	filter := m.filterLabel()
	if m.linked() {
		filter = ui.FitFilter(m.width, len(sessions), viewName, filter)
	}
	b.WriteString(ui.StatusBar(m.width, len(sessions), viewName, filter))
	b.WriteString("\n")
	switch {
	case m.view == ViewDoc, m.view == ViewLogs:
		helpContext = "logs" // the same keys
	case m.killTargets != nil:
		helpContext = "confirm"
	case m.filtering:
		helpContext = "filter"
	}
	if m.linked() {
		b.WriteString(ui.HandoffHelpBar(m.width, helpContext, m.handoffKeys(m.view)))
	} else {
		b.WriteString(ui.HelpBar(m.width, helpContext))
	}

	return b.String()
}

func (m Model) viewName() string {
	switch m.view {
	case ViewDashboard:
		return "dashboard"
	case ViewLogs:
		if m.logView.Git {
			return "git"
		}
		return "logs"
	case ViewDetail:
		return "detail"
	case ViewCreate:
		return "create"
	case ViewHelp:
		return "help"
	case ViewOverview:
		return "overview"
	case ViewDoc:
		return m.doc.Doc.Name
	default:
		return "dashboard"
	}
}

func (m Model) filteredSessions() []session.Session {
	return m.byTask(session.FilterSessions(m.sessions, m.filterQuery))
}

// selected returns the session under the cursor, if any.
func (m Model) selected() (session.Session, bool) {
	sessions := m.filteredSessions()
	if m.cursor < 0 || m.cursor >= len(sessions) {
		return session.Session{}, false
	}
	return sessions[m.cursor], true
}

// clampCursor keeps the cursor and scroll offset inside the filtered list.
// Call it whenever the session list or the filter changes.
func (m *Model) clampCursor() {
	n := len(m.filteredSessions())
	if m.cursor >= n {
		m.cursor = n - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
	if maxOffset := n - m.visibleSessionRows(); m.scrollOffset > maxOffset {
		m.scrollOffset = maxOffset
	}
	if m.scrollOffset > m.cursor {
		m.scrollOffset = m.cursor
	}
	if m.scrollOffset < 0 {
		m.scrollOffset = 0
	}
}

// confirmKill opens the kill prompt for one session. The session is stored now,
// so a list refresh before the answer cannot change which one is killed.
func (m *Model) confirmKill(s session.Session) {
	if !s.Managed {
		m.err = errors.New("terminal sessions cannot be killed from dashboard")
		return
	}
	m.killTargets, m.onlyIdle = []session.Session{s}, false
	m.confirmMsg = fmt.Sprintf("Kill session '%s'? (y/n)", s.Name)
}

// openLogs switches to the log view: pane capture for tmux sessions,
// conversation history for terminal sessions.
func (m *Model) openLogs(s session.Session) tea.Cmd {
	m.view = ViewLogs
	m.logView = ui.NewLogView(s.Name, m.width, m.textHeight())
	m.logSeq++
	seq := m.logSeq
	if s.Managed {
		return m.fetchLogs(s.Name, seq)
	}
	if s.Agent != "claude" {
		// Only Claude Code logs are read; they are found by directory alone.
		return func() tea.Msg {
			return LogsMsg{Content: "Conversation history is only available for claude sessions.", Seq: seq}
		}
	}
	return m.fetchConversation(s.Path, seq)
}

// visibleSessionRows returns how many session rows fit in the content area.
func (m Model) visibleSessionRows() int {
	rows := m.height - m.extraLines() - 3 // header and both scroll marks
	if !m.linked() {
		rows++ // a long list takes the empty line too
	}
	if rows < 1 {
		rows = 1
	}
	return rows
}

// Commands

// refreshTimeout ends a query that hangs. The next tick starts another one.
var refreshTimeout = 20 * time.Second

// startRefresh starts a query for the sessions unless one is running. After a
// change (now) that one is given up instead: it may not have seen the change.
func (m *Model) startRefresh(now bool) tea.Cmd {
	if m.stopRefresh != nil {
		if !now {
			return nil
		}
		m.stopRefresh()
	}
	ctx, cancel := context.WithTimeout(context.Background(), refreshTimeout)
	m.stopRefresh = cancel
	m.refreshSeq++
	manager, seq := m.manager, m.refreshSeq
	return func() tea.Msg {
		defer cancel()
		sessions, err := manager.List(ctx)
		return SessionsMsg{Sessions: sessions, Err: err, Seq: seq}
	}
}

// listNotice says what is wrong with the list: that ps did not answer, and how old
// it is when the queries take long or fail. used is how much of the title line is
// taken.
func (m Model) listNotice(used int) string {
	if m.listedAt.IsZero() {
		return ""
	}
	var texts []string
	if m.noProcesses {
		texts = append(texts, "no process data (ps failed): sessions may be missing", "no process data")
	}
	if age := time.Since(m.listedAt); age >= max(10*time.Second, 3*m.cfg.RefreshInterval) {
		old := fmt.Sprintf("list is %s old", age.Truncate(time.Second))
		for i := range texts {
			texts[i] += ", " + old
		}
		texts = append(texts, old)
	}
	for _, text := range texts { // the longest one that fits
		if used+2+len(text) <= m.width {
			return styles.Waiting.Render("  " + text)
		}
	}
	return ""
}

// killIdle kills the targets that are idle now. The others, and those whose status
// cannot be read, are named in the error.
func (m Model) killIdle(targets []session.Session) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), refreshTimeout)
		defer cancel()
		sessions, err := m.manager.List(ctx)
		// Without ps a session may be missing, but what tmux says about the others is good.
		noProcesses := errors.Is(err, session.ErrNoProcesses)
		if err != nil && !noProcesses {
			return KillMsg{Err: fmt.Errorf("%d left running, the sessions cannot be read: %w", len(targets), err)}
		}
		var idle []session.Session
		var running, gone, texts []string
		for _, t := range targets {
			i := slices.IndexFunc(sessions, func(s session.Session) bool {
				return s.ID == t.ID && s.Server == t.Server && s.StartedAt.Equal(t.StartedAt)
			})
			switch {
			case i < 0 && !noProcesses:
				gone = append(gone, t.Name)
			case i < 0 || sessions[i].NoStatus:
				running = append(running, t.Name+" (status unknown)")
			case sessions[i].Status != session.StatusIdle:
				running = append(running, fmt.Sprintf("%s (%s)", t.Name, sessions[i].Status))
			default:
				idle = append(idle, t)
			}
		}
		if len(running) > 0 {
			texts = append(texts, fmt.Sprintf("%d left running: %s", len(running), strings.Join(running, ", ")))
		}
		if len(gone) > 0 {
			texts = append(texts, "no longer in the list: "+strings.Join(gone, ", "))
		}
		if err := m.killSessions(idle)().(KillMsg).Err; err != nil {
			texts = append(texts, err.Error())
		}
		if len(texts) > 0 {
			return KillMsg{Err: errors.New(strings.Join(texts, "; "))}
		}
		return KillMsg{}
	}
}

func (m Model) killSessions(targets []session.Session) tea.Cmd {
	return func() tea.Msg {
		ctx := context.Background()
		var failed []string
		for _, s := range targets {
			if err := m.manager.Kill(ctx, s); err != nil {
				failed = append(failed, err.Error())
			}
		}
		if len(failed) > 0 {
			return KillMsg{Err: errors.New(strings.Join(failed, "; "))}
		}
		return KillMsg{}
	}
}

func (m Model) createSession(name, dir string) tea.Cmd {
	return func() tea.Msg {
		err := m.manager.Create(context.Background(), name, dir, m.cfg.Agent, "")
		return CreateMsg{Err: err}
	}
}

func (m Model) fetchLogs(name string, seq int) tea.Cmd {
	return func() tea.Msg {
		content, err := m.manager.GetLogs(context.Background(), name, m.cfg.LogHistory)
		return LogsMsg{Content: content, Err: err, Seq: seq}
	}
}

// startSummaries starts a summary load unless one is still running.
func (m *Model) startSummaries() tea.Cmd {
	if m.loadingSummaries {
		return nil
	}
	m.loadingSummaries = true
	return m.loadSummaries()
}

// loadSummaries reads the conversation summary of every session with a
// working directory.
func (m Model) loadSummaries() tea.Cmd {
	sessions := m.sessions
	return func() tea.Msg {
		out := SummariesMsg{}
		for _, s := range sessions {
			// Summaries come from Claude Code logs, looked up by directory only.
			if s.Path == "" || s.Agent != "claude" {
				continue
			}
			if sum, err := conversation.ReadSummary(s.Path); err == nil {
				out[s.Name] = sum
			}
		}
		return out
	}
}

func (m Model) fetchConversation(path string, seq int) tea.Cmd {
	return func() tea.Msg {
		content, err := m.manager.GetConversation(path, 50)
		return LogsMsg{Content: content, Err: err, Seq: seq}
	}
}

// cleanDA1 detects and removes DA1 residue (?6c) from a tmux pane.
// It polls every 100ms for up to 2 seconds, cleaning immediately when found.
func cleanDA1(target string) {
	for i := 0; i < 20; i++ {
		time.Sleep(100 * time.Millisecond)
		out, err := exec.Command("tmux", "capture-pane", "-t", target, "-p").Output()
		if err != nil {
			continue
		}
		content := string(out)
		if strings.Contains(content, "[?6c") {
			_ = exec.Command("tmux", "send-keys", "-t", target,
				"BSpace", "BSpace", "BSpace", "BSpace").Run()
			_ = exec.Command("tmux", "refresh-client").Run()
			return
		}
		if strings.Contains(content, "?6c") {
			_ = exec.Command("tmux", "send-keys", "-t", target,
				"BSpace", "BSpace", "BSpace").Run()
			_ = exec.Command("tmux", "refresh-client").Run()
			return
		}
	}
}

// DrainStdin reads and discards any pending data on stdin (e.g. DA1 response).
// It waits for it, so call it only before a screen or a question.
func DrainStdin() {
	fd := int(os.Stdin.Fd())
	_ = syscall.SetNonblock(fd, true)
	buf := make([]byte, 1024)
	os.Stdin.Read(buf)
	time.Sleep(50 * time.Millisecond)
	os.Stdin.Read(buf)
	_ = syscall.SetNonblock(fd, false)
}

// Run starts the TUI application.
func Run() error {
	for {
		// Drain any pending DA1 responses before starting TUI
		DrainStdin()

		m, err := New()
		if err != nil {
			return err
		}

		p := tea.NewProgram(m,
			tea.WithAltScreen(),
		)

		result, err := p.Run()
		if err != nil {
			return err
		}

		model := result.(Model)
		if model.stopRefresh != nil {
			model.stopRefresh()
		}
		if model.attachTarget == "" {
			return nil // Normal quit
		}

		// Bubble Tea has fully exited alt screen. Enable mouse scroll, attach,
		// and loop back to the dashboard once the user detaches.
		name := model.attachTarget
		if target, err := sessionTarget(name); err == nil {
			_ = exec.Command("tmux", "set-option", "-t", target, "mouse", "on").Run()
		}
		_ = attach(name)

		// Inside tmux the client has moved to the session; there is no detach to
		// return from, and exiting closes the popup.
		if insideTmux() {
			return nil
		}
	}
}

// insideTmux reports whether agent9s runs inside a tmux client.
func insideTmux() bool {
	return os.Getenv("TMUX") != ""
}

// sessionTarget is the "-t" value that reaches only the session called name.
func sessionTarget(name string) (string, error) {
	client, err := tmux.NewClient()
	if err != nil {
		return "", err
	}
	return client.Target(context.Background(), name)
}

// tmuxError is what a failed tmux command said, or err when it said nothing.
func tmuxError(out []byte, err error) error {
	if msg := strings.TrimSpace(string(out)); msg != "" {
		return fmt.Errorf("tmux: %s", msg)
	}
	return err
}

// attach hands the terminal to tmux until the user detaches.
func attach(name string) error {
	target, err := sessionTarget(name)
	if err != nil {
		return err
	}
	// attach and switch-client below would only report an exit status.
	if out, err := exec.Command("tmux", "has-session", "-t", target).CombinedOutput(); err != nil {
		if strings.Contains(string(out), "can't find session") {
			return fmt.Errorf("no session named %s", name)
		}
		return tmuxError(out, err)
	}

	// Show the session name in its dashboard color. Session options only, so
	// the global tmux config and other sessions are left alone.
	left := fmt.Sprintf("#[bg=colour%s,fg=black,bold] #S #[default] ", styles.SessionColor(name))
	_ = exec.Command("tmux",
		"set-option", "-t", target, "status-left", left, ";",
		"set-option", "-t", target, "status-left-length", "40").Run()

	// Inside tmux (e.g. the Ctrl+B g popup) attach-session would nest, so move
	// this client to the session instead.
	// ponytail: switch-client picks tmux's current client; pass -c if several
	// clients share one session and the wrong one moves.
	if insideTmux() {
		if out, err := exec.Command("tmux", "switch-client", "-t", target).CombinedOutput(); err != nil {
			return tmuxError(out, err)
		}
		return nil
	}

	// Drain stdin right before attach to consume any pending DA1 response.
	DrainStdin()
	// Background: detect and clean DA1 residue (?6c) from pane
	go cleanDA1(target)
	// TERM=tmux-256color prevents the DA1 query.
	cmd := exec.Command("tmux", "attach-session", "-t", target)
	cmd.Env = append(os.Environ(), "TERM=tmux-256color")
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// ExecAttach attaches to a tmux session (used by the CLI attach and new
// commands). Unlike the dashboard it leaves the session's mouse mode alone.
func ExecAttach(name string) error {
	if !validSessionName.MatchString(name) {
		return fmt.Errorf("invalid session name: %s", name)
	}
	return attach(name)
}

// StatusSummary returns the waiting and active session counts as tmux status
// bar text, or "" when there is nothing to report or tmux is unavailable.
func StatusSummary() string {
	dir := cacheDir()
	if dir == "" {
		return computeStatusSummary()
	}
	lock, err := os.OpenFile(filepath.Join(dir, "status.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return computeStatusSummary()
	}
	defer lock.Close() // also releases the flock
	if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX) != nil {
		return computeStatusSummary()
	}
	return cachedStatus(filepath.Join(dir, "status"), statusTTL, computeStatusSummary)
}

// statusTTL is how long one status run serves the others. Every attached tmux
// client runs `agent9s status` in the same tick; under the lock the
// first computes and the rest reuse its output instead of each scanning ps.
const statusTTL = 5 * time.Second

// cachedStatus returns file's content when it is younger than ttl, otherwise
// computes and stores a fresh value.
func cachedStatus(file string, ttl time.Duration, compute func() string) string {
	if info, err := os.Stat(file); err == nil && time.Since(info.ModTime()) < ttl {
		if b, err := os.ReadFile(file); err == nil {
			return string(b)
		}
	}
	s := compute()
	_ = os.WriteFile(file, []byte(s), 0o600)
	return s
}

func computeStatusSummary() string {
	client, err := tmux.NewClient()
	if err != nil {
		return ""
	}
	// The other status lines wait for this one, see StatusSummary.
	ctx, cancel := context.WithTimeout(context.Background(), refreshTimeout)
	defer cancel()
	sessions, err := session.NewManager(client).ListBrief(ctx)
	if err != nil && !errors.Is(err, session.ErrNoProcesses) {
		return ""
	}
	adjustStatusInterval(client, len(sessions))
	announceFromStatus(client, sessions)
	return formatStatusSummary(sessions)
}

// cacheDir is the per-user cache dir, never a shared temp dir another user
// could pre-link; "" when it cannot be made. It keeps the old name: a dashboard of an
// older version that still runs shares the lock and what was already notified.
func cacheDir() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	dir = filepath.Join(dir, brand.Old)
	if os.MkdirAll(dir, 0o700) != nil {
		return ""
	}
	return dir
}

// statusInterval is the tmux status-interval for n sessions. Every attached
// client re-runs `agent9s status` each interval and each run scans all
// processes, so the interval grows with the sessions to keep that load flat.
func statusInterval(n int) int {
	return min(5+2*n, 60)
}

// adjustStatusInterval sets status-interval for the session count, calling tmux
// only when the value changed since the last run.
func adjustStatusInterval(client *tmux.Client, n int) {
	want := strconv.Itoa(statusInterval(n))
	var file string
	if dir := cacheDir(); dir != "" {
		file = filepath.Join(dir, "status-interval")
	}
	if file != "" {
		if last, err := os.ReadFile(file); err == nil && string(last) == want {
			return
		}
	}
	if client.SetStatusInterval(context.Background(), statusInterval(n)) == nil && file != "" {
		_ = os.WriteFile(file, []byte(want), 0o600)
	}
}

// formatStatusSummary renders counts with tmux style codes. Waiting is a badge
// with its own background so it shows on any status bar color. The trailing
// separator keeps status-right tidy when the summary is empty.
func formatStatusSummary(sessions []session.Session) string {
	var waiting, active int
	for _, s := range sessions {
		switch s.Status {
		case session.StatusWaiting:
			waiting++
		case session.StatusActive:
			active++
		}
	}

	var parts []string
	if waiting > 0 {
		parts = append(parts, fmt.Sprintf("#[fg=black,bg=yellow,bold] ◎ %d waiting #[default]", waiting))
	}
	if active > 0 {
		parts = append(parts, fmt.Sprintf("● %d active", active))
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, " ") + " | "
}

// NewOptions is what the "new" command was asked to do.
type NewOptions struct {
	Name        string // "" means a name derived from DefaultName
	DefaultName string
	Path        string   // as typed, "" means the current directory
	Agent       string   // "" means the configured one
	Args        string   // agent arguments, put into the shell command as they are
	Rest        []string // the words after "--", each passed on as one argument
	DryRun      bool     // resolve only, change nothing
}

// SessionPlan is the session a NewOptions resolves to.
type SessionPlan struct {
	Name    string // without the prefix
	Agent   string
	Dir     string
	Command string // "" when the session exists
	Exists  bool   // attach to the running session instead of creating one
	Taken   bool   // another session has the name: an error, nothing to do
}

// sessionSource tells planSession about the running tmux sessions.
// *session.Manager is the real one.
type sessionSource interface {
	SessionPaths(context.Context) (map[string]string, error)
	SessionAgent(ctx context.Context, name string) (string, error)
}

// planSession decides which session opts means and whether it exists. agent is
// the configured one.
//
// Two directories can lead to one default name (app-codex: codex in app, or
// claude in app-codex). So when the user gave no name, only a session of the
// same directory is taken for theirs.
func planSession(opts NewOptions, agent string, src sessionSource) (SessionPlan, error) {
	ctx := context.Background()
	if opts.Agent != "" {
		agent = opts.Agent
	}
	plan := SessionPlan{Name: opts.Name, Agent: agent}
	var err error
	plan.Dir, plan.Command, err = session.Prepare(cmp.Or(opts.Path, "."), agent, opts.Args, opts.Rest...)
	if err != nil {
		return plan, err
	}
	paths, err := src.SessionPaths(ctx)
	if err != nil {
		// Without the list a name in use, or the other agent, goes unnoticed.
		return plan, fmt.Errorf("cannot list the existing sessions: %w", err)
	}

	// The first agent owns the plain default name, so that every agent can
	// have an unnamed session in one directory.
	suffixed := false
	if opts.Name == "" {
		plan.Name = opts.DefaultName
		if agent != tmux.AgentNames[0] {
			// Up to v0.24.0 every agent used the plain name: go on with such a
			// session unless the agent already has one under its own name.
			runsHere := func(name string) (bool, error) {
				name = session.SessionPrefix + name
				if !sameDir(paths[name], plan.Dir) {
					return false, nil
				}
				running, err := src.SessionAgent(ctx, name)
				return running == agent, err
			}
			own := opts.DefaultName + "-" + agent
			ownRuns, err := runsHere(own)
			if err != nil {
				return plan, err
			}
			legacy := false
			if !ownRuns {
				if legacy, err = runsHere(opts.DefaultName); err != nil {
					return plan, err
				}
			}
			if !legacy {
				plan.Name, suffixed = own, true
			}
		}
	}
	if err := tmux.ValidateSessionName(plan.SessionName()); err != nil {
		return plan, err
	}

	path, ok := paths[plan.SessionName()]
	if !ok {
		return plan, nil
	}
	elsewhere := opts.Name == "" && !sameDir(path, plan.Dir)
	// --cli must not attach to a session that runs the other agent, nor may a
	// suffixed name.
	agentMatters := opts.Agent != "" || suffixed
	other, err := src.SessionAgent(ctx, plan.SessionName())
	if err != nil {
		if agentMatters && !elsewhere {
			return plan, err
		}
		other = "an unknown CLI"
	}
	if elsewhere || agentMatters && other != agent {
		plan.Taken = true
		return plan, fmt.Errorf("%w: %s runs %s in %s; to start %s under a free name:\n  %s",
			session.ErrSessionExists, plan.SessionName(), other, path, agent, freeCommand(opts, plan, paths))
	}
	plan.Agent, plan.Dir, plan.Command, plan.Exists = other, path, "", true
	return plan, nil
}

// sameDir reports whether two paths lead to one existing directory.
func sameDir(a, b string) bool {
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(infoA, infoB)
}

// freeCommand is the command that does what opts asks for under a name no
// session has: k2-codex, then k2-codex-2 and so on.
func freeCommand(opts NewOptions, plan SessionPlan, paths map[string]string) string {
	base := strings.TrimSuffix(plan.Name, "-"+plan.Agent) + "-" + plan.Agent
	name := base
	for i := 2; ; i++ {
		if _, used := paths[session.SessionPrefix+name]; !used {
			break
		}
		name = fmt.Sprintf("%s-%d", base, i)
	}

	command := "agent9s new --name=" + name + " --cli " + plan.Agent
	if opts.Path != "" {
		command += " --path " + session.ShellQuote(opts.Path)
	}
	if opts.Args != "" {
		command += " --args " + session.ShellQuote(opts.Args)
	}
	if len(opts.Rest) > 0 {
		command += " --"
	}
	for _, word := range opts.Rest {
		command += " " + session.ShellQuote(word)
	}
	return command
}

// SessionName is the tmux session name.
func (p SessionPlan) SessionName() string { return session.SessionPrefix + p.Name }

// String describes the plan for "new --dry-run".
func (p SessionPlan) String() string {
	action, command := "create a new session", p.Command
	switch {
	case p.Exists:
		action, command = "attach to the existing session", "(already running)"
	case p.Taken:
		action = "conflict, the name is taken"
	}
	return fmt.Sprintf("Name:    %s\nPath:    %s\nCLI:     %s\nCommand: %s\nAction:  %s\n",
		p.SessionName(), p.Dir, p.Agent, command, action)
}

// CreateSession creates a new session from CLI (non-TUI), unless the returned
// plan says that it exists. On an error there is nothing to attach to. With
// opts.DryRun it only returns the plan.
func CreateSession(opts NewOptions) (SessionPlan, error) {
	client, err := tmux.NewClient()
	if err != nil {
		return SessionPlan{}, fmt.Errorf("tmux is required: %w", err)
	}
	mgr := session.NewManager(client)
	plan, err := planSession(opts, config.Load().Agent, mgr)
	if err != nil || plan.Exists {
		return plan, err
	}
	plan.Command = session.WithoutDaemon(plan.Command, plan.Agent, opts.Args, opts.Rest...)
	if opts.DryRun {
		return plan, nil
	}
	return plan, mgr.Create(context.Background(), plan.Name, plan.Dir, plan.Agent, opts.Args, opts.Rest...)
}
