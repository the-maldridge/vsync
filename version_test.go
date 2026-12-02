package main

import (
	"strings"
	"testing"
)

func TestBuildInfoString(t *testing.T) {
	tests := []struct {
		name string
		in   buildInfo
		want string
	}{
		{
			name: "fully stamped",
			in:   buildInfo{version: "v1.2.3", commit: "0123456789abcdef0123", date: "2026-01-02T03:04:05Z", goVersion: "go1.26.2", platform: "linux/amd64"},
			want: "vsync v1.2.3 (commit 0123456789ab, 2026-01-02T03:04:05Z, go1.26.2 linux/amd64)",
		},
		{
			name: "nothing stamped",
			in:   buildInfo{goVersion: "go1.26.2", platform: "linux/amd64"},
			want: "vsync dev (commit unknown, go1.26.2 linux/amd64)",
		},
		{
			name: "dirty tree",
			in:   buildInfo{version: "v1", commit: "abc", modified: true, goVersion: "go1.26.2", platform: "linux/arm64"},
			want: "vsync v1 (commit abc-dirty, go1.26.2 linux/arm64)",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.in.String(); got != tt.want {
				t.Errorf("String() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestVersionStringUsesStampedValues(t *testing.T) {
	oldV, oldC, oldD := version, commit, date
	defer func() { version, commit, date = oldV, oldC, oldD }()
	version, commit, date = "v9.9.9", "feedfacefeedface", "2030-01-01T00:00:00Z"

	got := versionString()
	for _, want := range []string{"vsync v9.9.9", "commit feedfacefeed", "2030-01-01T00:00:00Z"} {
		if !strings.Contains(got, want) {
			t.Errorf("versionString() = %q, missing %q", got, want)
		}
	}
}
