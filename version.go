package main

import (
	"fmt"
	"runtime"
	"runtime/debug"
)

// Build information, set at build time with -ldflags, for example:
//
//	-X main.version=v1.2.3 -X main.commit=0123456789ab -X main.date=2026-01-02T03:04:05Z
//
// The Makefile does this. When a value is not set, versionString falls
// back to the VCS information Go embeds automatically when building
// inside a git checkout.
var (
	version string
	commit  string
	date    string // commit time, not wall-clock build time, so builds are reproducible
)

type buildInfo struct {
	version, commit, date string
	modified              bool
	goVersion, platform   string
}

// versionString describes this binary for the -V flag.
func versionString() string {
	bi := buildInfo{
		version:   version,
		commit:    commit,
		date:      date,
		goVersion: runtime.Version(),
		platform:  runtime.GOOS + "/" + runtime.GOARCH,
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			switch s.Key {
			case "vcs.revision":
				if bi.commit == "" {
					bi.commit = s.Value
				}
			case "vcs.time":
				if bi.date == "" {
					bi.date = s.Value
				}
			case "vcs.modified":
				bi.modified = s.Value == "true"
			}
		}
	}
	return bi.String()
}

func (b buildInfo) String() string {
	v := b.version
	if v == "" {
		v = "dev"
	}
	commit := b.commit
	if len(commit) > 12 {
		commit = commit[:12]
	}
	if commit == "" {
		commit = "unknown"
	}
	if b.modified {
		commit += "-dirty"
	}
	s := fmt.Sprintf("vsync %s (commit %s", v, commit)
	if b.date != "" {
		s += ", " + b.date
	}
	return s + fmt.Sprintf(", %s %s)", b.goVersion, b.platform)
}
