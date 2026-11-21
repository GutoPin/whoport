// Package tui is the interactive view: a live table of listeners with a
// detail pane, a filter and kill actions.
package tui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/GutoPin/whoport/internal/scan"
)

const refresh = 2 * time.Second

type (
	scanMsg struct {
		ls  []scan.Listener
		err error
	}
	tickMsg struct{}
	killMsg struct {
		l   scan.Listener
		err error
	}
)

type sortKey int

const (
	byPort sortKey = iota
	byName
	byNewest
	sortKeys
)

var sortNames = [sortKeys]string{"port", "name", "newest"}

type pending struct {
	l     scan.Listener
	force bool
}

// Model is the Bubble Tea model. Scan and Kill are fields so tests can
// replace them.
type Model struct {
	Scan func(udp bool) ([]scan.Listener, error)
	Kill func(pid int32, force bool) error
	Now  func() time.Time

	udp       bool
	all       []scan.Listener
	rows      []scan.Listener
	cursor    int
	width     int
	height    int
	filter    string
	filtering bool
	sortBy    sortKey
	confirm   *pending
	status    string
	err       error
}

func New(udp bool) Model {
	return Model{Scan: scan.Scan, Kill: scan.Kill, Now: time.Now, udp: udp}
}

func (m Model) Init() tea.Cmd { return tea.Batch(m.rescan, tick()) }

func (m Model) rescan() tea.Msg {
	ls, err := m.Scan(m.udp)
	return scanMsg{ls, err}
}

func tick() tea.Cmd {
	return tea.Tick(refresh, func(time.Time) tea.Msg { return tickMsg{} })
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case scanMsg:
		m.err = msg.err
		if msg.err == nil {
			m.all = msg.ls
			m.apply()
		}
	case tickMsg:
		return m, tea.Batch(m.rescan, tick())
	case killMsg:
		if msg.err != nil {
			m.status = fmt.Sprintf("could not stop %s (pid %d): %v", label(msg.l), msg.l.PID, msg.err)
		} else {
			m.status = fmt.Sprintf("stopped %s (pid %d) on :%d", label(msg.l), msg.l.PID, msg.l.Port)
		}
		return m, m.rescan
	case tea.KeyMsg:
		return m.key(msg)
	}
	return m, nil
}

func (m Model) key(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	if k.Type == tea.KeyCtrlC {
		return m, tea.Quit
	}

	if m.confirm != nil {
		c := *m.confirm
		m.confirm = nil
		if k.String() != "y" {
			m.status = "cancelled"
			return m, nil
		}
		kill := m.Kill
		return m, func() tea.Msg { return killMsg{c.l, kill(c.l.PID, c.force)} }
	}

	if m.filtering {
		switch k.Type {
		case tea.KeyEnter:
			m.filtering = false
		case tea.KeyEsc:
			m.filtering, m.filter = false, ""
		case tea.KeyBackspace:
			if r := []rune(m.filter); len(r) > 0 {
				m.filter = string(r[:len(r)-1])
			}
		case tea.KeyRunes, tea.KeySpace:
			m.filter += string(k.Runes)
		}
		m.apply()
		return m, nil
	}

	m.status = ""
	switch k.String() {
	case "q":
		return m, tea.Quit
	case "esc":
		m.filter = ""
		m.apply()
	case "up", "k":
		m.move(-1)
	case "down", "j":
		m.move(1)
	case "pgup":
		m.move(-m.tableHeight())
	case "pgdown":
		m.move(m.tableHeight())
	case "home", "g":
		m.cursor = 0
	case "end", "G":
		m.move(len(m.rows))
	case "/":
		m.filtering = true
	case "s":
		m.sortBy = (m.sortBy + 1) % sortKeys
		m.apply()
	case "r":
		return m, m.rescan
	case "x", "X":
		l, ok := m.selected()
		switch {
		case !ok:
		case l.PID == 0:
			m.status = "owner hidden: run whoport with sudo to stop this one"
		default:
			m.confirm = &pending{l, k.String() == "X"}
		}
	}
	return m, nil
}

func (m *Model) move(by int) {
	m.cursor += by
	if m.cursor > len(m.rows)-1 {
		m.cursor = len(m.rows) - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
}

func (m Model) selected() (scan.Listener, bool) {
	if m.cursor < 0 || m.cursor >= len(m.rows) {
		return scan.Listener{}, false
	}
	return m.rows[m.cursor], true
}

// apply rebuilds the visible rows from the last scan, keeping the cursor on
// the same listener when it is still there.
func (m *Model) apply() {
	prev, had := m.selected()

	rows := make([]scan.Listener, 0, len(m.all))
	for _, l := range m.all {
		if l.Matches(m.filter) {
			rows = append(rows, l)
		}
	}
	switch m.sortBy {
	case byName:
		sort.SliceStable(rows, func(i, j int) bool {
			return strings.ToLower(rows[i].Name) < strings.ToLower(rows[j].Name)
		})
	case byNewest:
		sort.SliceStable(rows, func(i, j int) bool { return rows[i].Started.After(rows[j].Started) })
	}
	m.rows = rows

	if had {
		for i, l := range rows {
			if l.Port == prev.Port && l.PID == prev.PID && l.Proto == prev.Proto {
				m.cursor = i
				return
			}
		}
	}
	m.move(0)
}

var (
	bold     = lipgloss.NewStyle().Bold(true)
	faint    = lipgloss.NewStyle().Faint(true)
	inverse  = lipgloss.NewStyle().Reverse(true)
	warning  = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
	failure  = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
	portCell = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("6"))
)

const (
	detailLines = 5
	chromeLines = 4 // title, column header, blank line before details, footer
)

func (m Model) tableHeight() int {
	h := m.height - detailLines - chromeLines
	if h < 1 {
		return 1
	}
	return h
}

func (m Model) View() string {
	if m.width == 0 {
		return ""
	}
	var b strings.Builder

	title := fmt.Sprintf("whoport  %d listening", len(m.rows))
	if len(m.rows) != len(m.all) {
		title += fmt.Sprintf(" of %d", len(m.all))
	}
	title += "  sorted by " + sortNames[m.sortBy]
	if m.filtering || m.filter != "" {
		title += "  filter: " + m.filter
		if m.filtering {
			title += "_"
		}
	}
	b.WriteString(bold.Render(cut(title, m.width)) + "\n")

	c := m.columns()
	b.WriteString(faint.Render(c.row("PORT", "PROTO", "PID", "NAME", "UP", "PROJECT", "COMMAND")) + "\n")

	n := m.tableHeight()
	start := m.cursor - n/2
	if start > len(m.rows)-n {
		start = len(m.rows) - n
	}
	if start < 0 {
		start = 0
	}
	now := m.Now()
	for i := start; i < start+n; i++ {
		if i >= len(m.rows) {
			b.WriteString("\n")
			continue
		}
		l := m.rows[i]
		pid, name := fmt.Sprint(l.PID), l.Name
		if l.PID == 0 {
			pid, name = "-", "(needs sudo)"
		}
		line := c.row(fmt.Sprint(l.Port), l.Proto, pid, name, l.Uptime(now), cutLeft(l.ShortDir(), c.dir), l.Cmd)
		switch {
		case i == m.cursor:
			line = inverse.Render(line)
		case l.PID == 0:
			line = faint.Render(line)
		default:
			line = portCell.Render(line[:c.port]) + line[c.port:]
		}
		b.WriteString(line + "\n")
	}

	b.WriteString("\n" + m.details(now) + "\n")
	b.WriteString(m.footer())
	return b.String()
}

func (m Model) details(now time.Time) string {
	lines := make([]string, detailLines)
	l, ok := m.selected()
	switch {
	case m.err != nil:
		lines[0] = failure.Render(cut("scan failed: "+m.err.Error(), m.width))
	case !ok && m.filter != "":
		lines[0] = faint.Render("nothing matches the filter")
	case !ok:
		lines[0] = faint.Render("nothing is listening")
	case l.PID == 0:
		lines[0] = bold.Render(cut(fmt.Sprintf(":%d  %s on %s", l.Port, l.Proto, strings.Join(l.Addrs, ", ")), m.width))
		lines[1] = warning.Render(cut("Owned by another user. Run whoport with sudo to see and stop it.", m.width))
	default:
		started := "unknown"
		if !l.Started.IsZero() {
			started = fmt.Sprintf("%s (%s ago)", l.Started.Format("2006-01-02 15:04:05"), l.Uptime(now))
		}
		head := fmt.Sprintf(":%d  %s  pid %d", l.Port, label(l), l.PID)
		if l.User != "" {
			head += "  user " + l.User
		}
		lines[0] = bold.Render(cut(head, m.width))
		lines[1] = cut("listening on  "+l.Proto+" "+strings.Join(l.Addrs, ", "), m.width)
		lines[2] = cut("process start "+started, m.width)
		lines[3] = cut("directory     "+l.Dir, m.width)
		lines[4] = cut("command       "+l.Cmd, m.width)
	}
	return strings.Join(lines, "\n")
}

func (m Model) footer() string {
	switch {
	case m.confirm != nil:
		verb := "Stop"
		if m.confirm.force {
			verb = "Force kill"
		}
		l := m.confirm.l
		return warning.Render(cut(fmt.Sprintf("%s %s (pid %d) on :%d? y to confirm, any other key cancels", verb, label(l), l.PID, l.Port), m.width))
	case m.filtering:
		return faint.Render(cut("type to filter  enter keep  esc clear", m.width))
	case m.status != "":
		return cut(m.status, m.width)
	}
	return faint.Render(cut("↑↓ move  / filter  s sort  x stop  X force kill  r refresh  q quit", m.width))
}

func label(l scan.Listener) string {
	if l.Name == "" {
		return "process"
	}
	return l.Name
}

// columns holds the width of each table column for the current terminal.
type columns struct{ port, proto, pid, name, up, dir, cmd int }

func (m Model) columns() columns {
	c := columns{port: 6, proto: 5, pid: 7, name: 16, up: 7}
	rest := m.width - (c.port + c.proto + c.pid + c.name + c.up) - 6
	if rest < 24 {
		// Narrow terminal: the project folder matters more than the command line.
		if rest > 0 {
			c.dir = rest + 1
		}
		return c
	}
	c.dir = rest * 2 / 5
	c.cmd = rest - c.dir
	return c
}

func (c columns) row(port, proto, pid, name, up, dir, cmd string) string {
	cells := []struct {
		w int
		s string
	}{{c.port, port}, {c.proto, proto}, {c.pid, pid}, {c.name, name}, {c.up, up}, {c.dir, dir}, {c.cmd, cmd}}
	var b strings.Builder
	for i, cell := range cells {
		if cell.w == 0 {
			continue
		}
		if i > 0 {
			b.WriteByte(' ')
		}
		fmt.Fprintf(&b, "%-*s", cell.w, cut(cell.s, cell.w))
	}
	return b.String()
}

// cut shortens s to w cells, marking the cut with an ellipsis.
// shortcut: counts runes, not display width, so wide CJK text can overflow a
// column; switch to go-runewidth if that shows up in practice.
func cut(s string, w int) string {
	r := []rune(s)
	if w <= 0 || len(r) <= w {
		return s
	}
	if w == 1 {
		return "…"
	}
	return string(r[:w-1]) + "…"
}

// cutLeft keeps the end of s, which is the part of a path that identifies it.
func cutLeft(s string, w int) string {
	r := []rune(s)
	if w <= 0 || len(r) <= w {
		return s
	}
	if w == 1 {
		return "…"
	}
	return "…" + string(r[len(r)-w+1:])
}
