package telegram

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"tg_block/internal/config"
)

func TestSOCKS5(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	for k, v := range map[string]string{"BOT_TOKEN": "test", "OWNER_ID": "42", "WEBHOOK_URL": "", "POLLING_TIMEOUT": "", "API_ID": "", "SOCKS5_PROXY": "socks5://user:p%40ss@" + l.Addr().String(), "NO_PROXY": "*"} {
		t.Setenv(k, v)
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c := NewClientWithProxy("test", nil, cfg.SOCKS)
	c.baseURL = "http://bot.invalid"
	c.maxAttempts = 1
	go func() {
		conn, e := l.Accept()
		if e != nil {
			return
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(4 * time.Second))
		for _, pair := range [][2]string{
			{"\x05\x02\x00\x02", "\x05\x02"},
			{"\x01\x04user\x04p@ss", "\x01\x00"},
			{"\x05\x01\x00\x03\x0bbot.invalid\x00\x50", "\x05\x00\x00\x01\x00\x00\x00\x00\x00\x00"},
		} {
			b := make([]byte, len(pair[0]))
			if _, e = io.ReadFull(conn, b); e != nil || string(b) != pair[0] {
				return
			}
			io.WriteString(conn, pair[1])
		}
		req, e := http.ReadRequest(bufio.NewReader(conn))
		if e != nil || req.URL.Path != "/getMe" {
			return
		}
		io.Copy(io.Discard, req.Body)
		fmt.Fprint(conn, "HTTP/1.1 200 OK\r\nConnection: close\r\n\r\n"+`{"ok":true,"result":{"id":42}}`)
	}()
	me, err := c.GetMe(ctx)
	if err != nil || me.ID != 42 {
		t.Fatal(err)
	}
	l.Close()
	direct := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("direct fallback") }))
	defer direct.Close()
	c.baseURL = direct.URL
	if _, err = c.GetMe(ctx); err == nil {
		t.Fatal("proxy failure ignored")
	}
}
