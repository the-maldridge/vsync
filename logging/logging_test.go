package logging

import (
	"log/slog"
	"testing"
)

func TestParseLevel(t *testing.T) {
	tests := []struct {
		level   string
		want    slog.Level
		wantErr bool
	}{
		{level: "debug", want: slog.LevelDebug},
		{level: "info", want: slog.LevelInfo},
		{level: "", want: slog.LevelInfo},
		{level: "warn", want: slog.LevelWarn},
		{level: "warning", want: slog.LevelWarn},
		{level: "error", want: slog.LevelError},
		{level: "INFO", want: slog.LevelInfo},
		{level: "  Debug  ", want: slog.LevelDebug},
		{level: "verbose", want: slog.LevelInfo, wantErr: true},
		{level: "trace", want: slog.LevelInfo, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.level, func(t *testing.T) {
			got, err := parseLevel(tt.level)
			if (err != nil) != tt.wantErr {
				t.Fatalf("parseLevel(%q) error = %v, wantErr = %v", tt.level, err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("parseLevel(%q) = %v, want %v", tt.level, got, tt.want)
			}
		})
	}
}

func TestNew(t *testing.T) {
	if _, err := New("info", "text"); err != nil {
		t.Fatalf("New(info, text): %v", err)
	}
	if _, err := New("debug", "json"); err != nil {
		t.Fatalf("New(debug, json): %v", err)
	}
	if _, err := New("error", "JSON"); err != nil {
		t.Fatalf("New(error, JSON): %v", err)
	}
	if _, err := New("", "text"); err != nil {
		t.Fatalf("New(, text): %v", err)
	}
}

func TestNewInvalidLevel(t *testing.T) {
	for _, level := range []string{"bogus", "13", "informat"} {
		_, err := New(level, "text")
		if err == nil {
			t.Errorf("New(%q): want error, got nil", level)
		}
	}
}

func TestNewInvalidFormat(t *testing.T) {
	for _, format := range []string{"yaml", "xml", "jsonl"} {
		if _, err := New("info", format); err == nil {
			t.Errorf("New(info, %q): want error, got nil", format)
		}
	}
}
