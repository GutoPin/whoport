package main

import "testing"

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

	for _, bad := range [][]string{{"kill"}, {"0"}, {"70000"}, {"3000", "3001"}, {"--nope"}, {"node"}} {
		if _, err := parse(bad); err == nil {
			t.Errorf("parse(%v) accepted bad input", bad)
		}
	}
}
