package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestMissingFileGivesDefaults(t *testing.T) {
	cfg, err := Load(filepath.Join(t.TempDir(), "nope.json"))
	if err != nil || cfg != Default() {
		t.Fatalf("cfg=%+v err=%v", cfg, err)
	}
}

func TestFileOverridesOnlyWhatItNames(t *testing.T) {
	cfg, err := Load(write(t, `{"theme": {"accent": "#ff00aa", "background": "terminal"}, "refresh_seconds": 5}`))
	if err != nil {
		t.Fatal(err)
	}
	want := Default()
	want.Theme.Accent, want.Theme.Background, want.RefreshSeconds = "#ff00aa", Terminal, 5
	if cfg != want {
		t.Errorf("got %+v", cfg)
	}
}

func TestMistakesAreReportedWithTheFile(t *testing.T) {
	for body, want := range map[string]string{
		`{"theme": {"acent": "#ffffff"}}`:    "acent",
		`{"theme": {"accent": "teal"}}`:      "theme.accent",
		`{"theme": {"surface": "terminal"}}`: "theme.surface",
		`{"refresh_seconds": 0}`:             "refresh_seconds",
		`{"sort": "pid"}`:                    "sort",
		`{"theme": `:                         "config.json",
	} {
		path := write(t, body)
		cfg, err := Load(path)
		if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), path) {
			t.Errorf("%s: err = %v, want it to mention %q and the path", body, err, want)
		}
		if cfg != Default() {
			t.Errorf("%s: a rejected file must leave the defaults in place", body)
		}
	}
}

func TestDefaultsRoundTrip(t *testing.T) {
	cfg, err := Load(write(t, Default().JSON()))
	if err != nil || cfg != Default() {
		t.Fatalf("cfg=%+v err=%v", cfg, err)
	}
}

func TestPath(t *testing.T) {
	t.Setenv("WHOPORT_CONFIG", "")
	t.Setenv("XDG_CONFIG_HOME", "/x")
	if got := Path(); got != "/x/whoport/config.json" {
		t.Errorf("Path() = %q", got)
	}
	t.Setenv("WHOPORT_CONFIG", "/tmp/mine.json")
	if got := Path(); got != "/tmp/mine.json" {
		t.Errorf("Path() = %q", got)
	}
}
