package guard

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"golang.org/x/net/proxy"
)

func TestMTProtoUsesSOCKS(t *testing.T) {
	g, _ := unbound(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	defer l.Close()
	d, err := proxy.SOCKS5("tcp", l.Addr().String(), nil, nil)
	must(t, err)
	g.cfg.SOCKS = d.(proxy.ContextDialer)
	g.cfg.APIID = 1
	g.cfg.APIHash = "test"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, e := g.participants(ctx, "testgroup"); done <- e }()
	deadline, _ := ctx.Deadline()
	must(t, l.(*net.TCPListener).SetDeadline(deadline))
	conn, err := l.Accept()
	must(t, err)
	defer conn.Close()
	must(t, conn.SetDeadline(deadline))
	var greeting [3]byte
	_, err = io.ReadFull(conn, greeting[:])
	must(t, err)
	if greeting != [3]byte{5, 1, 0} {
		t.Fatalf("unexpected greeting %v", greeting)
	}
	cancel()
	conn.Close()
	select {
	case err = <-done:
		if err == nil {
			t.Fatal("unexpected success")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("MTProto did not stop")
	}
}
