package tui

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/GutoPin/whoport/internal/config"
	"github.com/GutoPin/whoport/internal/scan"
)

var now = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

func fixture() []scan.Listener {
	return []scan.Listener{
		{Port: 53, Proto: "tcp", Addrs: []string{"127.0.0.53"}},
		{Port: 3000, Proto: "tcp", Addrs: []string{"*"}, PID: 100, Name: "node", Cmd: "next dev", Dir: "/srv/shop", User: "me", Started: now.Add(-3 * time.Hour)},
		{Port: 5432, Proto: "tcp", Addrs: []string{"127.0.0.1"}, PID: 200, Name: "postgres", Cmd: "postgres -D /data", Dir: "/data", User: "pg", Started: now.Add(-48 * time.Hour)},
	}
}

type harness struct {
	t          *testing.T
	m          tea.Model
	killed     []int32
	containers []string
	force      []bool
	opened     []string
}

func start(t *testing.T, killErr error) *harness {
	h := &harness{t: t}
	m := New(config.Default(), false)
	m.Now = func() time.Time { return now }
	m.CanSudo = true
	m.Scan = func(bool) ([]scan.Listener, error) { return fixture(), nil }
	m.Kill = func(l scan.Listener, force bool) error {
		if l.Container != "" {
			h.containers = append(h.containers, l.Container)
		} else {
			h.killed = append(h.killed, l.PID)
		}
		h.force = append(h.force, force)
		return killErr
	}
	m.Open = func(url string) error {
		h.opened = append(h.opened, url)
		return nil
	}
	h.m = m
	h.send(tea.WindowSizeMsg{Width: 120, Height: 24})
	h.send(scanMsg{ls: fixture()})
	return h
}

// send delivers msg and runs any command it produces, feeding the result back
// the way the Bubble Tea runtime would.
func (h *harness) send(msg tea.Msg) {
	h.t.Helper()
	var cmd tea.Cmd
	h.m, cmd = h.m.Update(msg)
	if cmd == nil {
		return
	}
	switch out := cmd().(type) {
	case killMsg, openMsg:
		h.m, _ = h.m.Update(out)
	case tea.QuitMsg:
		h.t.Fatal("unexpected quit")
	}
}

func (h *harness) keys(s string) {
	h.t.Helper()
	for _, r := range s {
		h.send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
}

func (h *harness) view() string { return h.m.View() }

func (h *harness) wantView(parts ...string) {
	h.t.Helper()
	v := h.view()
	for _, p := range parts {
		if !strings.Contains(v, p) {
			h.t.Errorf("view is missing %q:\n%s", p, v)
		}
	}
}

func TestViewListsListeners(t *testing.T) {
	h := start(t, nil)
	h.wantView("whoport", "3 listening", "1 hidden", "sorted by port", "S sudo", "3000", "node", "/srv/shop", "next dev", "5432", "postgres", "2d0h", "needs sudo", "▌")
	for i, line := range strings.Split(h.view(), "\n") {
		// Every line is painted edge to edge, so the background has no holes.
		if w := len([]rune(stripANSI(line))); w != 120 {
			t.Errorf("line %d is %d cells wide, terminal is 120", i, w)
		}
	}
	if got := strings.Count(h.view(), "\n") + 1; got != 24 {
		t.Errorf("view is %d lines tall, terminal is 24", got)
	}
}

func TestFilter(t *testing.T) {
	h := start(t, nil)
	h.keys("/post")
	h.wantView("1 listening of 3", "/ post█", "postgres")
	if strings.Contains(h.view(), "next dev") {
		t.Error("filtered-out row is still shown")
	}
	h.send(tea.KeyMsg{Type: tea.KeyEsc})
	h.wantView("3 listening", "next dev")
}

func TestStopAsksFirst(t *testing.T) {
	h := start(t, nil)
	h.keys("jx")
	h.wantView("Stop node?", "pid 100 on port 3000", "/srv/shop", "y confirm")
	h.keys("n")
	if len(h.killed) != 0 {
		t.Fatalf("killed %v without confirmation", h.killed)
	}
	h.wantView("cancelled")

	h.keys("xy")
	if len(h.killed) != 1 || h.killed[0] != 100 || h.force[0] {
		t.Fatalf("killed=%v force=%v, want a graceful stop of pid 100", h.killed, h.force)
	}
	h.wantView("stopped node (pid 100) on :3000")
}

func TestForceKill(t *testing.T) {
	h := start(t, errors.New("operation not permitted"))
	h.keys("jjX")
	h.wantView("Force kill postgres?", "pid 200 on port 5432")
	h.keys("y")
	if len(h.killed) != 1 || h.killed[0] != 200 || !h.force[0] {
		t.Fatalf("killed=%v force=%v, want a forced kill of pid 200", h.killed, h.force)
	}
	h.wantView("could not stop postgres (pid 200): operation not permitted")
}

func TestHiddenOwnerCannotBeStopped(t *testing.T) {
	h := start(t, nil)
	h.keys("x")
	h.wantView("press S to reopen whoport with sudo")
	h.keys("y")
	if len(h.killed) != 0 {
		t.Fatalf("killed %v, the owner was unknown", h.killed)
	}
}

func TestSudoClosesTheViewToReopenIt(t *testing.T) {
	h := start(t, nil)
	m, cmd := h.m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'S'}})
	if _, quit := cmd().(tea.QuitMsg); !quit || !m.(Model).Sudo {
		t.Fatal("S did not close the view for sudo")
	}

	root := start(t, nil)
	root.m = func() Model { m := root.m.(Model); m.CanSudo = false; return m }()
	if strings.Contains(root.view(), "S sudo") {
		t.Error("offers sudo while already root")
	}
	root.keys("S")
	root.wantView("already running as root")
}

func TestCursorFollowsListenerAcrossRefresh(t *testing.T) {
	h := start(t, nil)
	h.keys("jj")
	h.send(scanMsg{ls: append([]scan.Listener{{Port: 22, Proto: "tcp", PID: 7, Name: "sshd"}}, fixture()...)})
	h.wantView(":5432  postgres  pid 200  user pg")

	h.send(scanMsg{ls: fixture()[:1]})
	h.wantView("1 listening", "Owned by another user")
}

func TestSortByNewest(t *testing.T) {
	h := start(t, nil)
	h.keys("ss")
	v := h.view()
	if !strings.Contains(v, "sorted by newest") || strings.Index(v, "next dev") > strings.Index(v, "postgres -D") {
		t.Errorf("newest process should come first:\n%s", v)
	}
}

func TestNarrowTerminal(t *testing.T) {
	h := start(t, nil)
	h.send(tea.WindowSizeMsg{Width: 60, Height: 16})
	h.wantView("3000", "node", "rv/shop")
	for i, line := range strings.Split(h.view(), "\n") {
		if w := len([]rune(stripANSI(line))); w != 60 {
			t.Errorf("line %d is %d cells wide, terminal is 60", i, w)
		}
	}
}

func TestConfigSetsSortAndUDP(t *testing.T) {
	cfg := config.Default()
	cfg.Sort, cfg.UDP, cfg.RefreshSeconds = "newest", true, 7
	m := New(cfg, false)
	if m.sortBy != byNewest || !m.udp || m.refresh != 7*time.Second {
		t.Errorf("sortBy=%v udp=%v refresh=%v", m.sortBy, m.udp, m.refresh)
	}
}

func TestDialogFloatsOverTheTable(t *testing.T) {
	h := start(t, nil)
	h.keys("jx")
	lines := strings.Split(h.view(), "\n")
	if len(lines) != 24 {
		t.Fatalf("view is %d lines tall", len(lines))
	}
	for i, line := range lines {
		if w := len([]rune(stripANSI(line))); w != 120 {
			t.Errorf("line %d is %d cells wide with the dialog open", i, w)
		}
	}
	// The rows above and below the dialog are still there.
	h.wantView("PORT", "↑↓ move")
}

func TestCut(t *testing.T) {
	if got := cut("abcdef", 4); got != "abc…" {
		t.Errorf("cut = %q", got)
	}
	if got := cutLeft("/home/me/dev/shop", 9); got != "…dev/shop" {
		t.Errorf("cutLeft = %q", got)
	}
	if got := cut("ñandú", 5); got != "ñandú" {
		t.Errorf("cut changed a string that fits: %q", got)
	}
}

func stripANSI(s string) string {
	var b strings.Builder
	esc := false
	for _, r := range s {
		switch {
		case r == 0x1b:
			esc = true
		case esc:
			if r == 'm' {
				esc = false
			}
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func TestDockerAndGuessedOwners(t *testing.T) {
	h := start(t, nil)
	h.send(scanMsg{ls: []scan.Listener{
		{Port: 3306, Proto: "tcp", Addrs: []string{"127.0.0.1"}},
		{Port: 5432, Proto: "tcp", Addrs: []string{"*"}, Container: "shop-db", Name: "shop-db", Cmd: "postgres:17"},
	}})
	h.wantView("1 hidden", "probably mysql", "Port 3306 is usually mysql.")

	h.keys("j")
	h.wantView("shop-db", "docker", "postgres:17", "docker container", "x runs docker stop")
	h.keys("xy")
	if len(h.containers) != 1 || h.containers[0] != "shop-db" || len(h.killed) != 0 {
		t.Fatalf("containers=%v killed=%v, want docker to stop shop-db", h.containers, h.killed)
	}
	h.wantView("stopped container shop-db on :5432")
}

func TestOpenInBrowser(t *testing.T) {
	h := start(t, nil)
	h.keys("jo")
	if len(h.opened) != 1 || h.opened[0] != "http://localhost:3000" {
		t.Fatalf("opened %v, want http://localhost:3000", h.opened)
	}
	h.wantView("opened http://localhost:3000")

	h.send(scanMsg{ls: []scan.Listener{{Port: 53, Proto: "udp", PID: 9, Name: "dnsmasq"}}})
	h.keys("o")
	h.wantView("only TCP ports open in a browser")
}
