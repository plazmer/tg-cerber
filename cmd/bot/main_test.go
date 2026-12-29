package main

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

func TestRedactor(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{ReplaceAttr: redactor("bot-secret", "hook-secret", "")}))
	log.Error("failed", "error", errors.New("https://example/bot-secret/hook-secret"), "token", "callback-secret", "update_id", 42)
	if strings.Contains(buf.String(), "secret") || !strings.Contains(buf.String(), `"update_id":42`) {
		t.Fatal(buf.String())
	}
}
