package main

import (
	"slices"
	"testing"
)

func TestParse(t *testing.T) {
	o, err := parse([]string{"kill", ":3000", "-f", "--yes"})
	if err != nil {
		t.Fatal(err)
	}
	if !o.kill || !o.force || !o.yes || !o.hasPort || o.port != 3000 {
		t.Errorf("unexpected options: %+v", o)
	}

	o, err = parse([]string{"--json", "-u", "8080"})
	if err != nil {
		t.Fatal(err)
	}
	if !o.json || !o.udp || o.kill || o.port != 8080 {
		t.Errorf("unexpected options: %+v", o)
	}

	o, err = parse([]string{"--config", "/tmp/x.json", "config"})
	if err != nil || o.config != "/tmp/x.json" || !o.showConfig {
		t.Errorf("unexpected options: %+v (%v)", o, err)
	}
	if o, err := parse([]string{"update"}); err != nil || !o.update {
		t.Errorf("update not parsed: %+v (%v)", o, err)
	}
	if _, err := parse([]string{"--config"}); err == nil {
		t.Error("--config without a file was accepted")
	}

	for _, bad := range [][]string{{"kill"}, {"0"}, {"70000"}, {"3000", "3001"}, {"--nope"}, {"node"}} {
		if _, err := parse(bad); err == nil {
			t.Errorf("parse(%v) accepted bad input", bad)
		}
	}
}

func TestSudoArgs(t *testing.T) {
	got := sudoArgs("/home/me/go/bin/whoport", []string{"kill", "5432"}, "/home/me/.config/whoport/config.json")
	want := []string{"/home/me/go/bin/whoport", "kill", "5432", "--config", "/home/me/.config/whoport/config.json"}
	if !slices.Equal(got, want) {
		t.Errorf("sudoArgs = %v, want %v", got, want)
	}
	got = sudoArgs("/bin/whoport", []string{"--config", "/x.json"}, "/x.json")
	if !slices.Equal(got, []string{"/bin/whoport", "--config", "/x.json"}) {
		t.Errorf("config passed twice: %v", got)
	}
}
