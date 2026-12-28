package main

import (
	"context"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"gopher/utils"
)

// mockTarget records what the mock SOCKS5 server received.
type mockTarget struct {
	mu   sync.Mutex
	host string
	port int
}

func (m *mockTarget) get() (string, int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.host, m.port
}

// mockSocks5 accepts no-auth, records the CONNECT target, replies with the given REP byte and echoes bytes.
func mockSocks5(t *testing.T, rep byte) (addr string, got *mockTarget) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	got = &mockTarget{}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				g := make([]byte, 3)
				if _, err := io.ReadFull(c, g); err != nil || g[0] != 5 {
					return
				}
				_, _ = c.Write([]byte{5, 0})
				h := make([]byte, 4)
				if _, err := io.ReadFull(c, h); err != nil || h[3] != 3 {
					return
				}
				l := make([]byte, 1)
				if _, err := io.ReadFull(c, l); err != nil {
					return
				}
				host := make([]byte, l[0])
				if _, err := io.ReadFull(c, host); err != nil {
					return
				}
				p := make([]byte, 2)
				if _, err := io.ReadFull(c, p); err != nil {
					return
				}
				got.mu.Lock()
				got.host, got.port = string(host), int(p[0])<<8|int(p[1])
				got.mu.Unlock()
				_, _ = c.Write([]byte{5, rep, 0, 1, 0, 0, 0, 0, 0, 0})
				_, _ = io.Copy(c, c) // echo
			}(c)
		}
	}()
	return ln.Addr().String(), got
}

func TestSocks5Dial_DomainAtyp(t *testing.T) {
	proxy, got := mockSocks5(t, 0)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := socks5Dial(ctx, proxy, "abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrstuvwx.onion:4444")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	if host, port := got.get(); host != "abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrstuvwx.onion" || port != 4444 {
		t.Fatalf("target = %q:%d", host, port)
	}
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != "ping" {
		t.Fatalf("echo = %q err=%v", buf, err)
	}
}

func TestSocks5Dial_Errors(t *testing.T) {
	proxy, _ := mockSocks5(t, 5) // rep=5 connection refused
	ctx := context.Background()
	if _, err := socks5Dial(ctx, proxy, "abc.onion:80"); err == nil {
		t.Fatal("expected failure on rep=5")
	}
	if _, err := socks5Dial(ctx, "127.0.0.1:1", "abc.onion:80"); err == nil {
		t.Fatal("expected failure when proxy is down")
	}
	for _, bad := range []string{"noport", "host:0", "host:70000", ""} {
		if _, err := socks5Dial(ctx, proxy, bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func TestViaSocks(t *testing.T) {
	profile = utils.Profile{}
	if !viaSocks("abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrstuvwx.onion:4444") {
		t.Fatal("onion addresses must always go through SOCKS5")
	}
	if viaSocks("10.0.0.1:4444") || viaSocks("c2.example.com:443") {
		t.Fatal("clearnet addresses dial directly unless tor_enabled")
	}
	profile.TorEnabled = true
	if !viaSocks("10.0.0.1:4444") {
		t.Fatal("tor_enabled must route everything through SOCKS5")
	}
	profile = utils.Profile{}
}
