// Package config models the core's config.yaml (D-04) and loads it. Plan 01-07
// refines error classification, unknown-key warnings and the schema policy
// behind the same signatures.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"my-workspace/internal/diag"
	"my-workspace/internal/yamlio"
)

// FileName is the core's config file inside the config dir.
const FileName = "config.yaml"

// Config is the whole config.yaml.
type Config struct {
	Schema int              `yaml:"schema"`
	Core   Core             `yaml:"core"`
	Addons map[string]Addon `yaml:"addons"`
}

// Core holds the core's own settings.
type Core struct {
	EntryName    string        `yaml:"entry_name"`
	AddonTimeout time.Duration `yaml:"addon_timeout"`
}

// Addon holds one add-on's settings: whether it is enabled and the user's
// names for its commands (command id -> function name).
type Addon struct {
	Enabled  bool              `yaml:"enabled"`
	Commands map[string]string `yaml:"commands"`
}

// Default is the built-in configuration used when config.yaml is missing or
// empty: schema 1, entry function mw, a 2 s add-on timeout and no add-ons.
func Default() Config {
	return Config{
		Schema: 1,
		Core:   Core{EntryName: "mw", AddonTimeout: 2 * time.Second},
	}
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
		return Default(), nil, err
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
