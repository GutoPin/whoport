package scan

import (
	"net"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestScanFindsOwnListener(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := uint32(ln.Addr().(*net.TCPAddr).Port)

	ls, err := Scan(false)
	if err != nil {
		t.Fatal(err)
	}
	got := OnPort(ls, port)
	if len(got) != 1 {
		t.Fatalf("want 1 listener on %d, got %d", port, len(got))
	}
	l := got[0]
	if l.PID != int32(os.Getpid()) {
		t.Errorf("pid = %d, want %d", l.PID, os.Getpid())
	}
	if l.Proto != "tcp" || len(l.Addrs) != 1 || l.Addrs[0] != "127.0.0.1" {
		t.Errorf("unexpected socket: %s %v", l.Proto, l.Addrs)
	}
	if l.Name == "" || l.Dir == "" || l.Started.IsZero() {
		t.Errorf("process details missing: %+v", l)
	}
}

func TestScanSkipsConnectedSockets(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	clientPort := uint32(c.LocalAddr().(*net.TCPAddr).Port)

	ls, err := Scan(false)
	if err != nil {
		t.Fatal(err)
	}
	if got := OnPort(ls, clientPort); len(got) != 0 {
		t.Errorf("outgoing connection reported as a listener: %+v", got)
	}
}

func TestKill(t *testing.T) {
	for _, force := range []bool{false, true} {
		cmd := exec.Command("sleep", "60")
		if err := cmd.Start(); err != nil {
			t.Skip("sleep not available:", err)
		}
		if err := Kill(int32(cmd.Process.Pid), force); err != nil {
			t.Fatalf("force=%v: %v", force, err)
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case err := <-done:
			if err == nil {
				t.Errorf("force=%v: process exited cleanly, want a signal", force)
			}
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
			t.Fatalf("force=%v: process still running", force)
		}
	}
}

func TestMatches(t *testing.T) {
	l := Listener{Port: 3000, PID: 4242, Name: "node", Cmd: "next dev", Dir: "/home/me/shop", User: "me", Proto: "tcp"}
	for q, want := range map[string]bool{
		"":      true,
		"3000":  true,
		"NODE":  true,
		"shop":  true,
		" next": true,
		"4242":  true,
		"redis": false,
	} {
		if got := l.Matches(q); got != want {
			t.Errorf("Matches(%q) = %v, want %v", q, got, want)
		}
	}
}

func TestShort(t *testing.T) {
	for d, want := range map[time.Duration]string{
		-time.Second:                    "0s",
		42 * time.Second:                "42s",
		3*time.Minute + 5*time.Second:   "3m5s",
		3*time.Hour + 12*time.Minute:    "3h12m",
		50*time.Hour + 30*time.Minute:   "2d2h",
		59*time.Minute + 59*time.Second: "59m59s",
	} {
		if got := Short(d); got != want {
			t.Errorf("Short(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestShortDir(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip(err)
	}
	for dir, want := range map[string]string{
		home:              "~",
		home + "/dev/app": "~/dev/app",
		"/var/lib/thing":  "/var/lib/thing",
		home + "-other/x": home + "-other/x",
		"":                "",
	} {
		if got := (Listener{Dir: dir}).ShortDir(); got != want {
			t.Errorf("ShortDir(%q) = %q, want %q", dir, got, want)
		}
	}
}
