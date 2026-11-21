// Package config models the core's config.yaml (D-04) and loads it. Plan 01-07
// refines error classification, unknown-key warnings and the schema policy
// behind the same signatures.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"my-workspace/internal/diag"
	"my-workspace/internal/yamlio"
)

// FileName is the core's config file inside the config dir.
const FileName = "config.yaml"

// Config is the whole config.yaml.
type Config struct {
	Schema int              `yaml:"schema" json:"schema"`
	Core   Core             `yaml:"core" json:"core"`
	Addons map[string]Addon `yaml:"addons" json:"addons"`
}

// Core holds the core's own settings.
type Core struct {
	EntryName    string        `yaml:"entry_name" json:"entry_name"`
	AddonTimeout time.Duration `yaml:"addon_timeout" json:"addon_timeout"`
}

// Addon holds one add-on's settings: whether it is enabled and the user's
// names for its commands (command id -> function name).
type Addon struct {
	Enabled  bool              `yaml:"enabled" json:"enabled"`
	Commands map[string]string `yaml:"commands" json:"commands"`
}

// Default is the built-in configuration used when config.yaml is missing or
// empty: schema 1, entry function mw, a 2 s add-on timeout and no add-ons.
func Default() Config {
	return Config{
		Schema: 1,
		Core:   Core{EntryName: "mw", AddonTimeout: 2 * time.Second},
	}
}

// BrokenError means config.yaml exists but is unusable: it does not parse (and
// after Plan 01-07 Task 2, has a type error, a duplicate key or a newer schema).
// Init replays the last good snapshot for it and run takes its config from the
// same snapshot (D-13, CONF-05). Other failures, such as an unreadable file,
// are plain errors.
type BrokenError struct {
	File string
	Line int
	Msg  string
}

// Error formats as "config.yaml line N: msg", or "config.yaml: msg" when the
// line is unknown.
func (e *BrokenError) Error() string {
	if e.Line > 0 {
		return fmt.Sprintf("%s line %d: %s", e.File, e.Line, e.Msg)
	}
	return fmt.Sprintf("%s: %s", e.File, e.Msg)
}

var yamlLine = regexp.MustCompile(`line (\d+)`)

// newBroken classifies a YAML library error. The line number comes from the
// "yaml: line N: ..." text and the "yaml: " prefix is dropped.
func newBroken(err error) *BrokenError {
	msg := strings.TrimPrefix(err.Error(), "yaml: ")
	b := &BrokenError{File: FileName, Msg: msg}
	if m := yamlLine.FindStringSubmatch(msg); m != nil {
		b.Line, _ = strconv.Atoi(m[1])
		b.Msg = strings.TrimSpace(strings.Replace(msg, m[0]+":", "", 1))
	}
	return b
}

// Load reads config.yaml from dir. A missing or 0-byte file yields Default()
// with no warning, and Load never creates or writes anything (D-09). Any other
// read or decode failure is returned as an error.
func Load(dir string) (Config, []diag.Warning, error) {
	data, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Default(), nil, nil
		}
		return Default(), nil, fmt.Errorf("read %s: %w", FileName, err)
	}
	if len(data) == 0 {
		return Default(), nil, nil
	}
	var cfg Config
	if err := yamlio.Unmarshal(data, &cfg); err != nil {
		return Default(), nil, newBroken(err)
	}
	def := Default()
	if cfg.Core.EntryName == "" {
		cfg.Core.EntryName = def.Core.EntryName
	}
	if cfg.Core.AddonTimeout == 0 {
		cfg.Core.AddonTimeout = def.Core.AddonTimeout
	}
	return cfg, nil, nil
}

// StarterYAML is the commented starter config.yaml written by `config init`.
// RED stub: the real text arrives with the implementation.
const StarterYAML = ""
