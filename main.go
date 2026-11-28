// Command whoport shows which process owns each listening port and stops it
// on request.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/mattn/go-isatty"

	"github.com/GutoPin/whoport/internal/config"
	"github.com/GutoPin/whoport/internal/scan"
	"github.com/GutoPin/whoport/internal/tui"
)

const version = "0.1.0"

const usage = `whoport shows who is listening on your ports.

Usage:
  whoport                 interactive view
  whoport <port>          who has this port
  whoport kill <port>     stop whoever has this port
  whoport config          show the config file path and the default settings
  whoport update          install the latest version from the main branch

Flags:
  --json        print machine-readable output
  --config FILE use this config file
  -u, --udp     include UDP sockets
  -f, --force   with kill: end the process immediately (SIGKILL)
  -y, --yes     with kill: do not ask for confirmation
  -v, --version
  -h, --help

Piping the output prints a plain table instead of the interactive view.
`

type options struct {
	json, udp, force, yes, kill bool
	showConfig, update          bool
	config                      string
	port                        uint32
	hasPort                     bool
}

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "whoport:", err)
		os.Exit(1)
	}
}

func parse(args []string) (options, error) {
	var o options
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch a {
		case "config":
			o.showConfig = true
		case "--config":
			if i+1 >= len(args) {
				return o, errors.New("--config needs a file")
			}
			i++
			o.config = args[i]
		case "--json":
			o.json = true
		case "-u", "--udp":
			o.udp = true
		case "-f", "--force":
			o.force = true
		case "-y", "--yes":
			o.yes = true
		case "kill":
			o.kill = true
		case "update":
			o.update = true
		default:
			n, err := strconv.ParseUint(strings.TrimPrefix(a, ":"), 10, 16)
			if err != nil || n == 0 {
				return o, fmt.Errorf("unknown argument %q (see whoport --help)", a)
			}
			if o.hasPort {
				return o, errors.New("give one port at a time")
			}
			o.port, o.hasPort = uint32(n), true
		}
	}
	if o.kill && !o.hasPort {
		return o, errors.New("kill needs a port, for example: whoport kill 3000")
	}
	return o, nil
}

func run(args []string, in *os.File, out *os.File) error {
	for _, a := range args {
		switch a {
		case "-h", "--help":
			fmt.Fprint(out, usage)
			return nil
		case "-v", "--version":
			fmt.Fprintln(out, "whoport", fullVersion())
			return nil
		}
	}
	o, err := parse(args)
	if err != nil {
		return err
	}
	if o.update {
		return update(out)
	}

	path := o.config
	if path == "" {
		path = config.Path()
	}
	if o.showConfig {
		fmt.Fprintf(out, "Config file: %s\n\nDefaults, as the file would be written:\n\n%s", path, config.Default().JSON())
		return nil
	}
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	o.udp = o.udp || cfg.UDP

	if !o.kill && !o.json && !o.hasPort && isTerminal(out) {
		final, err := tea.NewProgram(tui.New(cfg, o.udp), tea.WithAltScreen()).Run()
		if m, ok := final.(tui.Model); ok && m.Sudo && err == nil {
			return sudo(args, path)
		}
		return err
	}

	ls, err := scan.Scan(o.udp)
	if err != nil {
		return err
	}
	if o.hasPort {
		ls = scan.OnPort(ls, o.port)
	}

	switch {
	case o.kill:
		err := kill(o, ls, in, out)
		// sudo's own password prompt is the consent; whoport asks again once it can see the owner.
		if errors.Is(err, errHidden) && os.Geteuid() != 0 && isTerminal(in) {
			fmt.Fprintln(out, "Another user owns it; asking sudo to look.")
			return sudo(args, path)
		}
		return err
	case o.json:
		if ls == nil {
			ls = []scan.Listener{}
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(ls)
	case o.hasPort && len(ls) == 0:
		return fmt.Errorf("nothing is listening on :%d", o.port)
	}
	return table(out, ls)
}

// fullVersion adds the commit, since installs come straight from the main
// branch and the version number alone does not say which build this is.
func fullVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return version
	}
	for _, s := range info.Settings {
		if s.Key == "vcs.revision" && len(s.Value) >= 7 {
			return version + " (" + s.Value[:7] + ")"
		}
	}
	// go install records the module version, which names the commit.
	if v := info.Main.Version; v != "" && v != "(devel)" {
		return version + " (" + v + ")"
	}
	return version
}

// update reinstalls from the main branch. This module is fetched from GitHub
// itself and skips the checksum database: the proxy can serve a stale main for
// a while after a push, and the database can fail to see a fresh commit and
// cache that failure. Dependencies still go through both.
func update(out io.Writer) error {
	fmt.Fprintln(out, "whoport", fullVersion())
	cmd := exec.Command("go", "install", "github.com/GutoPin/whoport@main")
	cmd.Env = append(os.Environ(), "GOPRIVATE=github.com/GutoPin/whoport")
	cmd.Stdout, cmd.Stderr = out, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("go install failed (%v); updating needs Go 1.24 or newer and git", err)
	}
	fmt.Fprintln(out, "updated to the latest main")
	return nil
}

var errHidden = errors.New("belongs to another user, run again with sudo")

// sudo runs this same command again as root and exits with its status.
func sudo(args []string, configPath string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command("sudo", sudoArgs(self, args, configPath)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err = cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		os.Exit(exit.ExitCode())
	}
	return err
}

// sudoArgs names the binary by its full path, because sudo's secure_path
// rarely includes ~/go/bin, and passes the config file on, because sudo swaps
// HOME for root's.
func sudoArgs(self string, args []string, configPath string) []string {
	out := append([]string{self}, args...)
	if configPath != "" && !slices.Contains(args, "--config") {
		out = append(out, "--config", configPath)
	}
	return out
}

func kill(o options, ls []scan.Listener, in *os.File, out io.Writer) error {
	if len(ls) == 0 {
		return fmt.Errorf("nothing is listening on :%d", o.port)
	}
	if err := table(out, ls); err != nil {
		return err
	}

	// A process can hold the port over TCP and UDP at once; stop it once.
	var targets []scan.Listener
	seen := map[string]bool{}
	for _, l := range ls {
		if l.PID == 0 && l.Container == "" {
			return fmt.Errorf(":%d %w", o.port, errHidden)
		}
		if id := fmt.Sprint(l.PID, l.Container); !seen[id] {
			seen[id] = true
			targets = append(targets, l)
		}
	}

	if !o.yes {
		if !isTerminal(in) {
			return errors.New("refusing to kill without confirmation, pass --yes")
		}
		verb := "Stop"
		if o.force {
			verb = "Force kill"
		}
		fmt.Fprintf(out, "%s %s? [y/N] ", verb, plural(len(targets), "process", "processes"))
		answer, _ := bufio.NewReader(in).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
			return errors.New("cancelled")
		}
	}

	var failed []string
	for _, l := range targets {
		who := fmt.Sprintf("%s (pid %d)", name(l), l.PID)
		if l.Container != "" {
			who = "container " + l.Container
		}
		if err := scan.Stop(l, o.force); err != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", who, err))
			continue
		}
		fmt.Fprintf(out, "stopped %s\n", who)
	}
	if len(failed) > 0 {
		return errors.New(strings.Join(failed, "; "))
	}
	return nil
}

func table(out io.Writer, ls []scan.Listener) error {
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "PORT\tPROTO\tADDRESS\tPID\tNAME\tUSER\tUP\tDIRECTORY\tCOMMAND")
	now := time.Now()
	for _, l := range ls {
		pid := strconv.Itoa(int(l.PID))
		if l.PID == 0 {
			pid = "-"
		}
		cmd := l.Cmd
		if l.PID == 0 && l.Container == "" && l.Service() != "" {
			cmd = "probably " + l.Service()
		}
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			l.Port, l.Proto, strings.Join(l.Addrs, ","), pid, name(l), dash(l.User), dash(l.Uptime(now)), dash(l.ShortDir()), dash(cmd))
	}
	return w.Flush()
}

func name(l scan.Listener) string {
	switch {
	case l.PID == 0 && l.Container == "":
		return "(needs sudo)"
	case l.Name == "":
		return "-"
	}
	return l.Name
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

func isTerminal(f *os.File) bool { return isatty.IsTerminal(f.Fd()) }
