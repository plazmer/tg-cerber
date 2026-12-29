package main

import (
	"log/slog"
	"testing"
)

func TestLogLevel(t *testing.T) {
	for _, tc := range []struct {
		value string
		debug bool
		want  slog.Level
	}{
		{"", true, slog.LevelDebug}, {" ", false, slog.LevelInfo}, {"debug", false, slog.LevelDebug}, {" INFO ", true, slog.LevelInfo}, {"Warn", false, slog.LevelWarn}, {"ERROR", true, slog.LevelError},
	} {
		got, err := logLevel(tc.value, tc.debug)
		if err != nil || got != tc.want {
			t.Errorf("%q debug=%v: got %v, %v", tc.value, tc.debug, got, err)
		}
	}
	if _, err := logLevel("trace", true); err == nil {
		t.Fatal("invalid level accepted")
	}
}
