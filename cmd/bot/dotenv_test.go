package main

import (
	"os"
	"strings"
	"testing"
)

func TestDotenvFallback(t *testing.T) {
	t.Setenv("CERBER_EXISTING", "process")
	t.Setenv("CERBER_EMPTY", "")
	t.Setenv("CERBER_MISSING", "")
	if err := os.Unsetenv("CERBER_MISSING"); err != nil {
		t.Fatal(err)
	}
	if err := applyDotenv("\uFEFFCERBER_MISSING='from file'\r\nCERBER_EXISTING=ignored\r\nCERBER_EMPTY=ignored\r\n"); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("CERBER_MISSING") != "from file" || os.Getenv("CERBER_EXISTING") != "process" || os.Getenv("CERBER_EMPTY") != "" {
		t.Fatal("incorrect precedence")
	}
	if err := applyDotenv("BOT_TOKEN=\"private-value"); err == nil || strings.Contains(err.Error(), "private-value") {
		t.Fatal("expected sanitized parse error")
	}
}
