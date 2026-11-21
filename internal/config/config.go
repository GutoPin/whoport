// Package config loads the optional JSON file that changes how whoport looks
// and behaves.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
)

// Theme holds one colour per role, as "#rrggbb". Background may also be
// "terminal", which leaves the terminal's own background in place.
type Theme struct {
	Background string `json:"background"`
	Surface    string `json:"surface"`
	Raised     string `json:"raised"`
	Shadow     string `json:"shadow"`
	Text       string `json:"text"`
	Muted      string `json:"muted"`
	Faint      string `json:"faint"`
	Accent     string `json:"accent"`
	Success    string `json:"success"`
	Warning    string `json:"warning"`
	Danger     string `json:"danger"`
}

type Config struct {
	Theme Theme `json:"theme"`
	// RefreshSeconds is how often the interactive view rescans.
	RefreshSeconds int `json:"refresh_seconds"`
	// UDP includes UDP sockets without passing --udp.
	UDP bool `json:"udp"`
	// Sort is the initial order: "port", "name" or "newest".
	Sort string `json:"sort"`
}

// Terminal is the background value that keeps the terminal's own colour.
const Terminal = "terminal"

func Default() Config {
	return Config{
		Theme: Theme{
			Background: "#0b0e14",
			Surface:    "#131822",
			Raised:     "#1e2636",
			Shadow:     "#05070a",
			Text:       "#e6edf3",
			Muted:      "#7d8590",
			Faint:      "#3d444d",
			Accent:     "#5fd7c5",
			Success:    "#56d364",
			Warning:    "#e3b341",
			Danger:     "#ff7b72",
		},
		RefreshSeconds: 2,
		Sort:           "port",
	}
}

// Path is where the config file is looked for: $WHOPORT_CONFIG, then
// $XDG_CONFIG_HOME/whoport/config.json, then ~/.config/whoport/config.json.
func Path() string {
	if p := os.Getenv("WHOPORT_CONFIG"); p != "" {
		return p
	}
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "whoport", "config.json")
}

// Load reads path over the defaults. A missing file is not an error; a file
// with a typo is, because a setting that silently does nothing is worse.
func Load(path string) (Config, error) {
	cfg := Default()
	if path == "" {
		return cfg, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return Default(), fmt.Errorf("%s: %w", path, err)
	}
	if err := cfg.validate(); err != nil {
		return Default(), fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

var hex = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

func (c Config) validate() error {
	t := c.Theme
	colours := []struct{ key, value string }{
		{"surface", t.Surface}, {"raised", t.Raised}, {"shadow", t.Shadow}, {"text", t.Text},
		{"muted", t.Muted}, {"faint", t.Faint}, {"accent", t.Accent}, {"success", t.Success},
		{"warning", t.Warning}, {"danger", t.Danger},
	}
	if t.Background != Terminal {
		colours = append(colours, struct{ key, value string }{"background", t.Background})
	}
	for _, c := range colours {
		if !hex.MatchString(c.value) {
			return fmt.Errorf("theme.%s: %q is not a colour like #1a2b3c", c.key, c.value)
		}
	}
	if c.RefreshSeconds < 1 || c.RefreshSeconds > 3600 {
		return fmt.Errorf("refresh_seconds: %d is out of range (1 to 3600)", c.RefreshSeconds)
	}
	switch c.Sort {
	case "port", "name", "newest":
	default:
		return fmt.Errorf("sort: %q is not one of port, name, newest", c.Sort)
	}
	return nil
}

// JSON renders the config the way the file is written.
func (c Config) JSON() string {
	out, _ := json.MarshalIndent(c, "", "  ")
	return string(out) + "\n"
}
