// Package tui is the interactive view: a live table of listeners with a
// detail pane, a filter and kill actions.
package tui

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/GutoPin/whoport/internal/config"
	"github.com/GutoPin/whoport/internal/scan"
)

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
	openMsg struct {
		url string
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

type tone int

const (
	plain tone = iota
	good
	bad
)

// Model is the Bubble Tea model. Scan, Kill and Open are fields so tests can
// replace them.
type Model struct {
	Scan func(udp bool) ([]scan.Listener, error)
	Kill func(l scan.Listener, force bool) error
	Open func(url string) error
	Now  func() time.Time
	// CanSudo is true when not already root, so S can reopen the view as root.
	CanSudo bool
	// Sudo is set when the view closed because S was pressed; the caller
	// then runs whoport again under sudo.
	Sudo bool

	look      look
	refresh   time.Duration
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
	statusIs  tone
	err       error
}

// New builds the view from a config. udp turns UDP sockets on for this run
// even when the config leaves them off.
func New(cfg config.Config, udp bool) Model {
	m := Model{
		Scan:    scan.Scan,
		Kill:    scan.Stop,
		Open:    openURL,
		Now:     time.Now,
		CanSudo: os.Geteuid() != 0,
		look:    newLook(cfg.Theme),
		refresh: time.Duration(cfg.RefreshSeconds) * time.Second,
		udp:     udp || cfg.UDP,
	}
	for i, name := range sortNames {
		if name == cfg.Sort {
			m.sortBy = sortKey(i)
		}
	}
	return m
}

func (m Model) Init() tea.Cmd { return tea.Batch(m.rescan, m.tick()) }

func (m Model) rescan() tea.Msg {
	ls, err := m.Scan(m.udp)
	return scanMsg{ls, err}
}

func (m Model) tick() tea.Cmd {
	return tea.Tick(m.refresh, func(time.Time) tea.Msg { return tickMsg{} })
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
		return m, tea.Batch(m.rescan, m.tick())
	case killMsg:
		if msg.err != nil {
			m.status = fmt.Sprintf("could not stop %s: %v", owner(msg.l), msg.err)
			m.statusIs = bad
		} else {
			m.status = fmt.Sprintf("stopped %s on :%d", owner(msg.l), msg.l.Port)
			m.statusIs = good
		}
		return m, m.rescan
	case openMsg:
		if msg.err != nil {
			m.status, m.statusIs = "could not open a browser: "+msg.err.Error(), bad
		} else {
			m.status, m.statusIs = "opened "+msg.url, good
		}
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
			m.status, m.statusIs = "cancelled", plain
			return m, nil
		}
		kill := m.Kill
		return m, func() tea.Msg { return killMsg{c.l, kill(c.l, c.force)} }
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
	case "S":
		if !m.CanSudo {
			m.status, m.statusIs = "already running as root", plain
			return m, nil
		}
		m.Sudo = true
		return m, tea.Quit
	case "x", "X":
		l, ok := m.selected()
		switch {
		case !ok:
		case hidden(l):
			m.status, m.statusIs = "owner hidden: press S to reopen whoport with sudo", bad
		default:
			m.confirm = &pending{l, k.String() == "X"}
		}
	case "o":
		l, ok := m.selected()
		switch {
		case !ok:
		case l.Proto != "tcp":
			m.status, m.statusIs = "only TCP ports open in a browser", bad
		default:
			url, open := l.URL(), m.Open
			return m, func() tea.Msg { return openMsg{url, open(url)} }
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

// look is the theme turned into colours lipgloss can draw.
type look struct {
	bg, surface, raised, shadow            lipgloss.TerminalColor
	text, muted, faint                     lipgloss.TerminalColor
	accent, success, warning, danger, dark lipgloss.TerminalColor
	// floats is false when the terminal's own background is kept: a shadow
	// needs a known colour underneath to read as one.
	floats bool
}

func newLook(t config.Theme) look {
	c := func(hex string) lipgloss.TerminalColor { return lipgloss.Color(hex) }
	l := look{
		bg: c(t.Background), surface: c(t.Surface), raised: c(t.Raised), shadow: c(t.Shadow),
		text: c(t.Text), muted: c(t.Muted), faint: c(t.Faint),
		accent: c(t.Accent), success: c(t.Success), warning: c(t.Warning), danger: c(t.Danger),
		dark: c(t.Shadow), floats: true,
	}
	if t.Background == config.Terminal {
		l.bg, l.floats = lipgloss.NoColor{}, false
	}
	return l
}

// paint colours one run of text. Every run carries its own background: a
// run that left it out would show the terminal's colour through the gap.
func paint(fg, bg lipgloss.TerminalColor, s string) string {
	return lipgloss.NewStyle().Foreground(fg).Background(bg).Render(s)
}

func strong(fg, bg lipgloss.TerminalColor, s string) string {
	return lipgloss.NewStyle().Foreground(fg).Background(bg).Bold(true).Render(s)
}

const (
	margin      = 2
	detailLines = 5
	// blank, header, blank, column titles, blank, [details], blank, footer
	chromeLines = 7
)

func (m Model) tableHeight() int {
	h := m.height - detailLines - chromeLines
	if h < 1 {
		return 1
	}
	return h
}

func (m Model) inner() int {
	if w := m.width - 2*margin; w > 0 {
		return w
	}
	return 0
}

// fill pads a styled line to the terminal width with the page background.
func (m Model) fill(s string) string {
	if gap := m.width - lipgloss.Width(s); gap > 0 {
		return s + paint(m.look.text, m.look.bg, strings.Repeat(" ", gap))
	}
	return s
}

// panel wraps a styled line of exactly inner() cells in the page margins.
func (m Model) panel(s string) string {
	side := paint(m.look.text, m.look.bg, strings.Repeat(" ", margin))
	return m.fill(side + s)
}

func (m Model) View() string {
	if m.width == 0 {
		return ""
	}
	lk := m.look
	lines := make([]string, 0, m.height)
	lines = append(lines, m.fill(""), m.header(), m.fill(""))

	c := m.columns()
	titles := [7]string{"PORT", "PROTO", "PID", "NAME", "UP", "PROJECT", "COMMAND"}
	lines = append(lines, m.panel(m.row(c, titles, [7]lipgloss.TerminalColor{lk.muted, lk.muted, lk.muted, lk.muted, lk.muted, lk.muted, lk.muted}, lk.surface, false, false)))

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
			lines = append(lines, m.panel(paint(lk.text, lk.surface, strings.Repeat(" ", m.inner()))))
			continue
		}
		l := m.rows[i]
		cells := [7]string{fmt.Sprint(l.Port), l.Proto, fmt.Sprint(l.PID), l.Name, l.Uptime(now), cutLeft(l.ShortDir(), c.dir), l.Cmd}
		colours := [7]lipgloss.TerminalColor{lk.accent, lk.muted, lk.muted, lk.text, lk.muted, lk.text, lk.muted}
		switch {
		case l.Container != "":
			cells[2], cells[5] = "-", "docker"
			colours[5] = lk.muted
		case hidden(l):
			cells[2], cells[3] = "-", "needs sudo"
			if s := l.Service(); s != "" {
				cells[6] = "probably " + s
			}
			colours = [7]lipgloss.TerminalColor{lk.muted, lk.faint, lk.faint, lk.muted, lk.faint, lk.faint, lk.faint}
		}
		bg := lk.surface
		if i == m.cursor {
			bg = lk.raised
		}
		lines = append(lines, m.panel(m.row(c, cells, colours, bg, i == m.cursor, true)))
	}

	lines = append(lines, m.fill(""))
	for _, d := range m.details(now) {
		lines = append(lines, m.panel(d))
	}
	lines = append(lines, m.fill(""), m.footer())

	if m.confirm != nil {
		lines = m.overlay(lines, m.dialog())
	}
	return strings.Join(lines, "\n")
}

func (m Model) header() string {
	lk := m.look
	s := paint(lk.text, lk.bg, strings.Repeat(" ", margin)) +
		strong(lk.dark, lk.accent, " whoport ") +
		strong(lk.text, lk.bg, fmt.Sprintf("  %d", len(m.rows))) +
		paint(lk.text, lk.bg, " listening")
	if len(m.rows) != len(m.all) {
		s += paint(lk.muted, lk.bg, fmt.Sprintf(" of %d", len(m.all)))
	}
	if n := m.hidden(); n > 0 {
		s += paint(lk.warning, lk.bg, fmt.Sprintf("  %d hidden", n))
	}
	s += paint(lk.muted, lk.bg, "  sorted by "+sortNames[m.sortBy])
	if m.filter != "" && !m.filtering {
		s += paint(lk.muted, lk.bg, "  filter ") + strong(lk.accent, lk.bg, m.filter)
	}
	return m.fill(ansi.Truncate(s, m.width, ""))
}

// row renders one table line of exactly inner() cells.
func (m Model) row(c columns, cells [7]string, colours [7]lipgloss.TerminalColor, bg lipgloss.TerminalColor, selected, emphasise bool) string {
	lk := m.look
	bar := paint(lk.accent, bg, " ")
	if selected {
		bar = paint(lk.accent, bg, "▌")
	}
	var b strings.Builder
	b.WriteString(bar + paint(lk.text, bg, " "))
	used := 2
	for i, w := range c.widths() {
		if w == 0 || used+w > m.inner() {
			continue
		}
		text := fmt.Sprintf("%-*s", w, cut(cells[i], w))
		switch {
		case emphasise && i == 0:
			b.WriteString(strong(colours[i], bg, text))
		case emphasise && i == 3 && selected:
			b.WriteString(strong(colours[i], bg, text))
		default:
			b.WriteString(paint(colours[i], bg, text))
		}
		used += w
		if used < m.inner() {
			b.WriteString(paint(lk.text, bg, " "))
			used++
		}
	}
	if gap := m.inner() - used; gap > 0 {
		b.WriteString(paint(lk.text, bg, strings.Repeat(" ", gap)))
	}
	return b.String()
}

// details describes the selected listener in exactly detailLines lines.
func (m Model) details(now time.Time) []string {
	lk := m.look
	w := m.inner()
	blank := paint(lk.text, lk.surface, strings.Repeat(" ", w))
	out := make([]string, detailLines)
	for i := range out {
		out[i] = blank
	}
	// line lays out styled runs on the surface, padded to the panel width.
	line := func(runs ...string) string {
		s := ansi.Truncate(paint(lk.text, lk.surface, "  ")+strings.Join(runs, ""), w, "")
		if gap := w - lipgloss.Width(s); gap > 0 {
			s += paint(lk.text, lk.surface, strings.Repeat(" ", gap))
		}
		return s
	}
	field := func(name, value string) string {
		return line(paint(lk.muted, lk.surface, fmt.Sprintf("%-11s", name)), paint(lk.text, lk.surface, cut(value, w-15)))
	}

	l, ok := m.selected()
	switch {
	case m.err != nil:
		out[0] = line(paint(lk.danger, lk.surface, "scan failed: "+m.err.Error()))
	case !ok && m.filter != "":
		out[0] = line(paint(lk.muted, lk.surface, "nothing matches the filter"))
	case !ok:
		out[0] = line(paint(lk.muted, lk.surface, "nothing is listening"))
	case l.Container != "":
		out[0] = line(strong(lk.accent, lk.surface, fmt.Sprintf(":%d", l.Port)), strong(lk.text, lk.surface, "  "+l.Container), paint(lk.muted, lk.surface, "  docker container"))
		out[1] = field("listening", l.Proto+" "+strings.Join(l.Addrs, ", "))
		out[2] = field("image", l.Cmd)
		out[3] = field("stop", "x runs docker stop, X runs docker kill")
	case hidden(l):
		out[0] = line(strong(lk.accent, lk.surface, fmt.Sprintf(":%d", l.Port)), paint(lk.muted, lk.surface, "  "+l.Proto+" on "+strings.Join(l.Addrs, ", ")))
		out[1] = line(paint(lk.warning, lk.surface, "Owned by another user. Press "), strong(lk.accent, lk.surface, "S"), paint(lk.warning, lk.surface, " to reopen whoport with sudo and see who it is."))
		if s := l.Service(); s != "" {
			out[2] = line(paint(lk.muted, lk.surface, fmt.Sprintf("Port %d is usually %s.", l.Port, s)))
		}
	default:
		started := "unknown"
		if !l.Started.IsZero() {
			started = fmt.Sprintf("%s (%s ago)", l.Started.Format("2006-01-02 15:04:05"), l.Uptime(now))
		}
		who := fmt.Sprintf("  pid %d", l.PID)
		if l.User != "" {
			who += "  user " + l.User
		}
		out[0] = line(strong(lk.accent, lk.surface, fmt.Sprintf(":%d", l.Port)), strong(lk.text, lk.surface, "  "+label(l)), paint(lk.muted, lk.surface, who))
		out[1] = field("listening", l.Proto+" "+strings.Join(l.Addrs, ", "))
		out[2] = field("started", started)
		out[3] = field("directory", l.Dir)
		out[4] = field("command", l.Cmd)
	}
	return out
}

func (m Model) footer() string {
	lk := m.look
	pad := paint(lk.text, lk.bg, strings.Repeat(" ", margin))
	keys := func(pairs ...string) string {
		s := pad
		for i := 0; i+1 < len(pairs); i += 2 {
			s += strong(lk.accent, lk.bg, pairs[i]) + paint(lk.muted, lk.bg, " "+pairs[i+1]+"   ")
		}
		return s
	}
	var s string
	switch {
	case m.filtering:
		s = pad + strong(lk.accent, lk.bg, "/ ") + paint(lk.text, lk.bg, m.filter) + paint(lk.accent, lk.bg, "█") +
			paint(lk.muted, lk.bg, "   ") + strings.TrimPrefix(keys("enter", "keep", "esc", "clear"), pad)
	case m.status != "":
		colour := lk.muted
		switch m.statusIs {
		case good:
			colour = lk.success
		case bad:
			colour = lk.danger
		}
		s = pad + paint(colour, lk.bg, m.status)
	default:
		pairs := []string{"↑↓", "move", "/", "filter", "s", "sort", "x", "stop", "X", "force kill", "o", "open", "r", "refresh"}
		if m.CanSudo && m.hidden() > 0 {
			pairs = append(pairs, "S", "sudo")
		}
		s = keys(append(pairs, "q", "quit")...)
	}
	return m.fill(ansi.Truncate(s, m.width, ""))
}

// dialog is the confirmation box shown before stopping a process.
func (m Model) dialog() []string {
	lk := m.look
	l := m.confirm.l
	w := 46
	if w > m.width-4 {
		w = m.width - 4
	}
	if w < 12 {
		return nil
	}
	line := func(runs ...string) string {
		s := ansi.Truncate(paint(lk.text, lk.raised, "   ")+strings.Join(runs, ""), w, "")
		if gap := w - lipgloss.Width(s); gap > 0 {
			s += paint(lk.text, lk.raised, strings.Repeat(" ", gap))
		}
		return s
	}
	verb, colour := "Stop", lk.warning
	if m.confirm.force {
		verb, colour = "Force kill", lk.danger
	}
	return []string{
		line(),
		line(strong(colour, lk.raised, verb+" "), strong(lk.text, lk.raised, label(l)+"?")),
		line(paint(lk.muted, lk.raised, where(l))),
		line(paint(lk.muted, lk.raised, cutLeft(l.ShortDir(), w-6))),
		line(),
		line(strong(lk.accent, lk.raised, "y"), paint(lk.muted, lk.raised, " confirm    "), strong(lk.accent, lk.raised, "any other key"), paint(lk.muted, lk.raised, " cancel")),
		line(),
	}
}

// overlay draws box centred over the view, with a shadow down its right and
// bottom edges when the theme has a background to cast it on.
func (m Model) overlay(view, box []string) []string {
	if len(box) == 0 || len(box)+1 > len(view) {
		return view
	}
	lk := m.look
	w := lipgloss.Width(box[0])
	x := (m.width - w) / 2
	y := (len(view) - len(box)) / 2
	place := func(row, at int, s string) {
		if row < 0 || row >= len(view) {
			return
		}
		base := view[row]
		view[row] = ansi.Truncate(base, at, "") + s + ansi.TruncateLeft(base, at+lipgloss.Width(s), "")
	}
	for i, line := range box {
		if lk.floats && i > 0 {
			line += paint(lk.text, lk.shadow, "  ")
		}
		place(y+i, x, line)
	}
	if lk.floats {
		place(y+len(box), x+2, paint(lk.text, lk.shadow, strings.Repeat(" ", w)))
	}
	return view
}

// hidden counts the listeners whose owner only root can see.
func (m Model) hidden() int {
	n := 0
	for _, l := range m.all {
		if hidden(l) {
			n++
		}
	}
	return n
}

// hidden reports a listener whose owner only root can see.
func hidden(l scan.Listener) bool { return l.PID == 0 && l.Container == "" }

// owner names who holds the port, for status lines.
func owner(l scan.Listener) string {
	if l.Container != "" {
		return "container " + l.Container
	}
	return fmt.Sprintf("%s (pid %d)", label(l), l.PID)
}

// openURL hands url to the desktop's browser. Under WSL that is Windows'.
func openURL(url string) error {
	var cmd *exec.Cmd
	switch {
	case runtime.GOOS == "darwin":
		cmd = exec.Command("open", url)
	case os.Getenv("WSL_DISTRO_NAME") != "":
		cmd = exec.Command("explorer.exe", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	// Not waited on: explorer.exe exits with 1 even when it opened the page.
	return cmd.Start()
}

func where(l scan.Listener) string {
	if l.Container != "" {
		return fmt.Sprintf("docker container on port %d", l.Port)
	}
	return fmt.Sprintf("pid %d on port %d", l.PID, l.Port)
}

func label(l scan.Listener) string {
	if l.Name == "" {
		return "process"
	}
	return l.Name
}

// columns holds the width of each table column for the current terminal.
type columns struct{ port, proto, pid, name, up, dir, cmd int }

func (c columns) widths() [7]int {
	return [7]int{c.port, c.proto, c.pid, c.name, c.up, c.dir, c.cmd}
}

func (m Model) columns() columns {
	c := columns{port: 6, proto: 5, pid: 7, name: 16, up: 7}
	// Two cells go to the selection bar, six to the gaps between columns.
	rest := m.inner() - 2 - (c.port + c.proto + c.pid + c.name + c.up) - 6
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
