// Package scan finds listening sockets and the processes that own them.
package scan

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/shirou/gopsutil/v4/net"
	"github.com/shirou/gopsutil/v4/process"
)

// Socket types as reported by the kernel; the same values on every platform we target.
const (
	sockStream = 1
	sockDgram  = 2
)

// Listener is one process listening on one port. PID is 0 when the owner is
// not visible to the current user.
type Listener struct {
	Port    uint32    `json:"port"`
	Proto   string    `json:"proto"`
	Addrs   []string  `json:"addrs"`
	PID     int32     `json:"pid"`
	Name    string    `json:"name,omitempty"`
	Cmd     string    `json:"cmd,omitempty"`
	User    string    `json:"user,omitempty"`
	Dir     string    `json:"dir,omitempty"`
	Started time.Time `json:"started,omitzero"`
	// Container is set when the port is published by a Docker container; Name
	// then holds the container name and Cmd its image.
	Container string `json:"container,omitempty"`
}

// Scan returns every TCP listener, plus bound UDP sockets when udp is set,
// sorted by port.
func Scan(udp bool) ([]Listener, error) {
	kind := "tcp"
	if udp {
		kind = "inet"
	}
	conns, err := net.Connections(kind)
	if err != nil {
		return nil, err
	}

	type key struct {
		proto string
		port  uint32
		pid   int32
	}
	byKey := map[key]*Listener{}
	for _, c := range conns {
		proto := "tcp"
		switch c.Type {
		case sockStream:
			if c.Status != "LISTEN" {
				continue
			}
		case sockDgram:
			if !udp || c.Laddr.Port == 0 || c.Raddr.Port != 0 {
				continue
			}
			proto = "udp"
		default:
			continue
		}
		k := key{proto, c.Laddr.Port, c.Pid}
		l := byKey[k]
		if l == nil {
			l = &Listener{Port: c.Laddr.Port, Proto: proto, PID: c.Pid}
			byKey[k] = l
		}
		if addr := bindAddr(c.Laddr.IP); !contains(l.Addrs, addr) {
			l.Addrs = append(l.Addrs, addr)
		}
	}

	out := make([]Listener, 0, len(byKey))
	for _, l := range byKey {
		sort.Strings(l.Addrs)
		describe(l)
		out = append(out, *l)
	}
	if mayBeDocker(out) {
		tagContainers(out, published(dockerPS()))
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Port != b.Port {
			return a.Port < b.Port
		}
		if a.Proto != b.Proto {
			return a.Proto < b.Proto
		}
		return a.PID < b.PID
	})
	return out, nil
}

// describe fills in what the OS lets us read about the owning process.
// Each field is best effort: another user's process hides most of them.
func describe(l *Listener) {
	if l.PID == 0 {
		return
	}
	p, err := process.NewProcess(l.PID)
	if err != nil {
		return
	}
	l.Name, _ = p.Name()
	l.Cmd, _ = p.Cmdline()
	l.User, _ = p.Username()
	l.Dir, _ = p.Cwd()
	if ms, err := p.CreateTime(); err == nil {
		l.Started = time.UnixMilli(ms)
	}
}

// Stop ends whoever holds the port: the container through Docker, since
// killing its proxy would only cut the port, or else the process.
func Stop(l Listener, force bool) error {
	if l.Container != "" {
		verb := "stop"
		if force {
			verb = "kill"
		}
		out, err := exec.Command("docker", verb, l.Container).CombinedOutput()
		if err != nil && len(out) > 0 {
			return fmt.Errorf("%s", strings.TrimSpace(string(out)))
		}
		return err
	}
	return Kill(l.PID, force)
}

// Kill asks the process to exit, or ends it immediately when force is set.
func Kill(pid int32, force bool) error {
	p, err := process.NewProcess(pid)
	if err != nil {
		return err
	}
	if force {
		return p.Kill()
	}
	return p.Terminate()
}

// OnPort keeps the listeners bound to port.
func OnPort(ls []Listener, port uint32) []Listener {
	var out []Listener
	for _, l := range ls {
		if l.Port == port {
			out = append(out, l)
		}
	}
	return out
}

// Matches reports whether query appears in any field a person would search by.
func (l Listener) Matches(query string) bool {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return true
	}
	for _, f := range []string{strconv.Itoa(int(l.Port)), strconv.Itoa(int(l.PID)), l.Name, l.Cmd, l.Dir, l.User, l.Proto} {
		if strings.Contains(strings.ToLower(f), q) {
			return true
		}
	}
	return false
}

// Uptime is how long the owning process has been running, or "" if unknown.
// The OS does not record when a socket was opened, so process age is the
// closest honest answer to "since when".
func (l Listener) Uptime(now time.Time) string {
	if l.Started.IsZero() {
		return ""
	}
	return Short(now.Sub(l.Started))
}

// ShortDir is the working directory with the home directory collapsed to ~.
func (l Listener) ShortDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" || l.Dir == "" {
		return l.Dir
	}
	if rel, err := filepath.Rel(home, l.Dir); err == nil && !strings.HasPrefix(rel, "..") {
		if rel == "." {
			return "~"
		}
		return "~" + string(filepath.Separator) + rel
	}
	return l.Dir
}

// Short renders a duration with its two largest units, like "3h12m".
func Short(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	s := int(d.Seconds())
	switch {
	case s < 60:
		return strconv.Itoa(s) + "s"
	case s < 3600:
		return strconv.Itoa(s/60) + "m" + strconv.Itoa(s%60) + "s"
	case s < 86400:
		return strconv.Itoa(s/3600) + "h" + strconv.Itoa(s%3600/60) + "m"
	default:
		return strconv.Itoa(s/86400) + "d" + strconv.Itoa(s%86400/3600) + "h"
	}
}

func bindAddr(ip string) string {
	switch ip {
	case "", "0.0.0.0", "::", "*":
		return "*"
	}
	return ip
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// Docker publishes ports through docker-proxy, which runs as root, so without
// sudo those ports have no visible owner. `docker ps` still names them.
func mayBeDocker(ls []Listener) bool {
	for _, l := range ls {
		if l.PID == 0 || strings.Contains(l.Name, "docker") {
			return true
		}
	}
	return false
}

func dockerPS() string {
	if _, err := exec.LookPath("docker"); err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", "ps", "--format", "{{.Names}}\t{{.Image}}\t{{.Ports}}").Output()
	if err != nil {
		return ""
	}
	return string(out)
}

type hostPort struct {
	proto string
	port  uint32
}

type container struct{ name, image string }

// published reads `docker ps` lines of name, image and ports, where ports
// look like "0.0.0.0:8000-8001->8000-8001/tcp, [::]:5432->5432/tcp, 33060/tcp".
// Ports without "->" are exposed inside Docker only and are skipped.
func published(ps string) map[hostPort]container {
	out := map[hostPort]container{}
	for _, line := range strings.Split(ps, "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 3 {
			continue
		}
		for _, p := range strings.Split(f[2], ", ") {
			host, _, ok := strings.Cut(p, "->")
			slash := strings.LastIndex(p, "/")
			if !ok || slash < 0 {
				continue
			}
			proto := p[slash+1:]
			ports := host[strings.LastIndex(host, ":")+1:]
			lo, hi, isRange := strings.Cut(ports, "-")
			if !isRange {
				hi = lo
			}
			a, errA := strconv.ParseUint(lo, 10, 16)
			b, errB := strconv.ParseUint(hi, 10, 16)
			if errA != nil || errB != nil {
				continue
			}
			for n := a; n <= b; n++ {
				out[hostPort{proto, uint32(n)}] = container{f[0], f[1]}
			}
		}
	}
	return out
}

func tagContainers(ls []Listener, byPort map[hostPort]container) {
	for i := range ls {
		l := &ls[i]
		c, ok := byPort[hostPort{l.Proto, l.Port}]
		if ok && (l.PID == 0 || strings.Contains(l.Name, "docker")) {
			l.Container, l.Name, l.Cmd, l.Dir = c.name, c.name, c.image, ""
		}
	}
}

// services names what usually listens on a port, for owners we cannot see.
var services = map[uint32]string{
	22: "ssh", 25: "smtp", 53: "dns", 80: "http", 111: "rpcbind", 443: "https",
	631: "cups", 1883: "mqtt", 2375: "docker", 3306: "mysql", 3389: "rdp",
	5353: "mdns", 5432: "postgres", 5672: "rabbitmq", 6379: "redis",
	9200: "elasticsearch", 11211: "memcached", 27017: "mongodb",
}

// Service is what usually listens on this port, or "" when nothing is typical.
func (l Listener) Service() string { return services[l.Port] }

// URL is where a browser reaches this port from this machine.
func (l Listener) URL() string {
	host := "localhost"
	if len(l.Addrs) > 0 && !contains(l.Addrs, "*") && !contains(l.Addrs, "127.0.0.1") && !contains(l.Addrs, "::1") {
		host = l.Addrs[0]
		// A loopback address answers from this machine whatever the network.
		for _, a := range l.Addrs {
			if strings.HasPrefix(a, "127.") {
				host = a
				break
			}
		}
		if strings.Contains(host, ":") {
			host = "[" + host + "]"
		}
	}
	scheme := "http"
	if l.Port == 443 || l.Port == 8443 {
		scheme = "https"
	}
	return fmt.Sprintf("%s://%s:%d", scheme, host, l.Port)
}
