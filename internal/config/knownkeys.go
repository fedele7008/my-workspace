package config

// KnownKey is one key of config.yaml.
type KnownKey struct {
	Path    []string
	Literal string
	Comment string
	Fill    bool
}

// KnownKeys lists every key of config.yaml. Not filled in yet.
var KnownKeys []KnownKey
