package config

import (
	"testing"
	"time"
)

func TestTransportModes(t *testing.T) {
	clearProxy(t)
	for k, v := range map[string]string{"BOT_TOKEN": "test", "GROUP_CONTEXT_TIMEOUT": "", "OWNER_ID": "123", "WEBHOOK_SECRET": "", "API_ID": "", "WEBHOOK_URL": "", "POLLING_TIMEOUT": ""} {
		t.Setenv(k, v)
	}
	c, e := Load()
	if e != nil || c.Mode != "polling" || c.PollTimeout != 30 || c.GroupTimeout != 30*time.Minute {
		t.Fatal(e, c.Mode)
	}
	t.Setenv("WEBHOOK_URL", "https://example.org/webhook/")
	if _, e = Load(); e == nil {
		t.Fatal("missing secret")
	}
	t.Setenv("WEBHOOK_SECRET", "secret")
	c, e = Load()
	if e != nil || c.Mode != "webhook" || c.WebhookPath != "/webhook/" || c.WebhookURL != "https://example.org/webhook/" {
		t.Fatal(e, c.Mode)
	}
	t.Setenv("WEBHOOK_URL", "http://example.org")
	if _, e = Load(); e == nil {
		t.Fatal("insecure webhook")
	}
	t.Setenv("WEBHOOK_URL", "  ")
	c, e = Load()
	if e != nil || c.Mode != "polling" {
		t.Fatal(e, c.Mode)
	}
	t.Setenv("GROUP_CONTEXT_TIMEOUT", "0m")
	if _, e = Load(); e == nil {
		t.Fatal("zero context timeout")
	}
	t.Setenv("GROUP_CONTEXT_TIMEOUT", "45s")
	if c, e = Load(); e != nil || c.GroupTimeout != 45*time.Second {
		t.Fatal(e, c.GroupTimeout)
	}
	t.Setenv("POLLING_TIMEOUT", "0")
	if _, e = Load(); e == nil {
		t.Fatal("invalid timeout")
	}
}

func clearProxy(t *testing.T) {
	for _, k := range []string{"SOCKS5_PROXY", "ALL_PROXY", "HTTPS_PROXY", "HTTP_PROXY", "socks5_proxy", "all_proxy", "https_proxy", "http_proxy"} {
		t.Setenv(k, "")
	}
}
func TestProxyConfig(t *testing.T) {
	clearProxy(t)
	if d, e := proxyFromEnv(); e != nil || d != nil {
		t.Fatal("expected direct mode")
	}
	t.Setenv("https_proxy", "socks5h://localhost:1080")
	if d, e := proxyFromEnv(); e != nil || d == nil {
		t.Fatal(e)
	}
	t.Setenv("ALL_PROXY", "http://localhost:8080")
	if _, e := proxyFromEnv(); e == nil {
		t.Fatal("HTTP accepted")
	}
	for _, raw := range []string{"socks5://:1080", "socks5://host:0", "socks5://host:99999", "socks5://user@host:1080", "socks5://host:1080/path"} {
		t.Setenv("SOCKS5_PROXY", raw)
		if _, e := proxyFromEnv(); e == nil {
			t.Fatal(raw)
		}
	}
	t.Setenv("SOCKS5_PROXY", "socks5://user:pass@[::1]:1080")
	if d, e := proxyFromEnv(); e != nil || d == nil {
		t.Fatal(e)
	}
}
