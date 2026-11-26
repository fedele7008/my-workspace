package rbtaddon

import (
	"context"
	"regexp"
	"time"
)

// RED scaffold: the names exist so the tests compile; the behaviour follows.

type rbtCaps struct{ APIToken bool }

var apiTokenWord = regexp.MustCompile(`(?m)(^|[\s,\[])--api-token([\s=,\]]|$)`)

var capsProbeTimeout = 5 * time.Second

var capsProbe = probeRbtCaps

var capsNow = time.Now

const capsFile = "rbt-caps.json"

const capsTTL = 24 * time.Hour

type capsEntry struct {
	Path     string    `json:"path"`
	Size     int64     `json:"size"`
	MTime    time.Time `json:"mtime"`
	Checked  time.Time `json:"checked"`
	APIToken bool      `json:"api_token"`
}

type capsCache struct {
	Schema  int         `json:"schema"`
	Entries []capsEntry `json:"entries"`
}

func probeRbtCaps(ctx context.Context, rbtPath string) (rbtCaps, error) { return rbtCaps{}, nil }

func cachedRbtCaps(rbtPath, cacheDir string) (rbtCaps, error) { return rbtCaps{}, nil }

func installedRbtAcceptsAPIToken() bool { return false }

var rbtAcceptsAPIToken = installedRbtAcceptsAPIToken

func userPassedAPIToken(words []string) bool { return false }
